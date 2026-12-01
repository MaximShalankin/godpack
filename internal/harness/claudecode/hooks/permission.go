package hooks

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/MaximShalankin/godpack/internal/automation"
	tconfig "github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/eventlog"
	"github.com/MaximShalankin/godpack/internal/paths"
	"github.com/MaximShalankin/godpack/internal/permissions"
	"github.com/MaximShalankin/godpack/internal/sessions"
	"github.com/MaximShalankin/godpack/internal/telegram"
	"github.com/MaximShalankin/godpack/internal/textutil"
)

// HandlePermissionHook — точка входа PermissionRequest: stdin → конфиг →
// сессия → ветка AskUserQuestion / generic-уведомление.
func HandlePermissionHook() error {
	// Recover from any panic - hooks must never crash
	defer func() {
		recover()
	}()

	rawData := readHookStdin()
	if len(rawData) == 0 {
		return nil
	}

	// Parse JSON - ignore errors
	var hd HookData
	if err := json.Unmarshal(rawData, &hd); err != nil {
		return nil
	}

	// Load config - ignore errors
	config, err := loadConfig()
	if err != nil || config == nil {
		return nil
	}

	// Find session by matching cwd with saved path (deterministic lookup)
	sessionName, topicID, found := resolveSession(config, hd.Cwd)
	if !found || sessionName == "" {
		fmt.Fprintf(os.Stderr, "hook-permission: no session found for cwd=%s sessions=%d\n", hd.Cwd, len(config.Sessions))
		return nil
	}
	if hd.ToolName == "AskUserQuestion" {
		emitAgentEvent(config, &hd, sessionName, "question",
			map[string]any{"kind": "ask_user", "questions": len(hd.ToolInput.Questions)})
	} else {
		emitAgentEvent(config, &hd, sessionName, "permission",
			map[string]any{"kind": "permission"})
	}
	emitQuestionPending(config, sessionName, &hd)
	//: гейт адреса — «резолвится хотя бы в один транспорт»,
	// не GroupID == 0; неразрешённый адрес → skip + аудит, без паники.
	if !askAddressGate(config, sessionName, topicID) {
		return nil
	}

	// Debug: log session name
	logDebug("hook-permission: found session=%s topic=%d cwd=%s", sessionName, topicID, hd.Cwd)

	//: a permission request means Claude is mid-work — keep the
	// busy marker fresh while the user thinks over the Telegram buttons.
	automation.TouchBusyIfExists(sessionName)

	// Handle AskUserQuestion - send questions and wait for Telegram responses
	logDebug("hook-permission: tool=%s questions=%d", hd.ToolName, len(hd.ToolInput.Questions))
	if hd.ToolName == "AskUserQuestion" && len(hd.ToolInput.Questions) > 0 {
		handleAskUserQuestion(config, &hd, sessionName, topicID)
		return nil
	}

	//: gated-сессия — карточка в Telegram + постоянный
	// pending-store, решение НЕ принимаем: хук выходит, Claude Code
	// показывает свой диалог в панели и ждёт там. Ответ из TG/web
	// применяет listener (клавиши в панель).
	if mode, _ := permissions.FromConfig(config).Autonomy(sessionName, sessionName); mode == permissions.AutonomyGated {
		handleGatedPermission(config, &hd, sessionName, topicID)
		return nil
	}

	// full: как раньше — уведомление, решение не нужно.
	go func() {
		defer func() { recover() }()
		if hd.ToolName != "" {
			msg := fmt.Sprintf("🔐 Permission requested: %s", hd.ToolName)
			NotifyAsync(config, config.GroupID, topicID, msg, "")
			NotifySessionMM(config, sessionName, msg)
		}
	}()

	return nil
}

// SendPermissionCard — шов: карточка разрешения в Telegram (тесты
// подменяют;: main ставит контейнерную ветку через мост).
var SendPermissionCard = telegram.SendMessageWithKeyboard

// pendingStoreDir — ~/.godpack/permissions/pending.
func pendingStoreDir() string {
	return filepath.Join(paths.Home(), ".godpack", "permissions", "pending")
}

// handleGatedPermission создаёт pending-запрос и отправляет карточку с
// кнопками. Решение не возвращает: диалог остаётся в панели, ответ
// приходит позже через Telegram/web (listener) или прямо в панели.
func handleGatedPermission(config *tconfig.Config, hd *HookData, sessionName string, topicID int64) {
	store := permissions.NewPendingStore(pendingStoreDir())
	p, err := store.Create(permissions.Pending{
		Session: sessionName, Project: sessionName, Cwd: hd.Cwd,
		Tool: hd.ToolName, Summary: permissionSummary(hd),
	})
	if err != nil {
		logDebug("hook-permission: gated pending: %v", err)
		return
	}
	if !addressReachable(config, sessionName) || topicID == 0 {
		return
	}
	text := fmt.Sprintf("🔐 Разрешение: %s\n%s · %s", hd.ToolName, sessionName,
		p.CreatedAt.Local().Format("15:04"))
	if p.Summary != "" {
		text += "\n" + p.Summary
	}
	buttons := [][]telegram.InlineKeyboardButton{{
		{Text: "✅ Разрешить", CallbackData: "perm:allow:" + p.ID},
		{Text: "⛔ Запретить", CallbackData: "perm:deny:" + p.ID},
	}}
	msgID, err := SendPermissionCard(config, config.GroupID, topicID, text, buttons)
	if err != nil {
		logDebug("hook-permission: gated card: %v", err)
		return
	}
	//: зеркало карточки разрешения в MM — текстом, без
	// кнопок (кнопок в MM нет, §3); решение — TG/web/панель.
	NotifySessionMM(config, sessionName, text+"\n_(кнопки — в Telegram или web)_")
	p.MessageID = msgID
	p.TopicID = topicID
	if err := store.Update(p); err != nil {
		logDebug("hook-permission: gated update: %v", err)
	}
	logDebug("hook-permission: gated pending %s created for %s (%s)", p.ID, sessionName, hd.ToolName)
}

// permissionSummary — короткая выжимка tool_input для карточки (не секрет:
// владелец и так видит диалог в панели).
func permissionSummary(hd *HookData) string {
	if hd.ToolInput.Raw == nil && len(hd.ToolInput.Questions) == 0 {
		return "" // PermissionRequest часто не несёт tool_input
	}
	raw, err := json.Marshal(hd.ToolInput)
	if err != nil {
		return ""
	}
	return textutil.TextPreview(string(raw), 300)
}

// readHookStdin читает stdin с таймаутом 2с — хук не должен висеть, если
// родительский процесс умер (возвращает nil).
func readHookStdin() []byte {
	stdinData := make(chan []byte, 1)
	go func() {
		defer func() { recover() }()
		data, _ := io.ReadAll(os.Stdin)
		stdinData <- data
	}()
	select {
	case rawData := <-stdinData:
		return rawData
	case <-time.After(2 * time.Second):
		return nil // Timeout, exit silently
	}
}

// allowPermissionResponse печатает allow-решение: Claude продолжает в tmux.
func allowPermissionResponse() {
	response := map[string]interface{}{
		"hookSpecificOutput": map[string]interface{}{
			"hookEventName": "PermissionRequest",
			"decision": map[string]interface{}{
				"behavior": "allow",
			},
		},
	}
	if jsonData, err := json.Marshal(response); err == nil {
		fmt.Println(string(jsonData))
	}
}

// handleAskUserQuestion — полный цикл AskUserQuestion (/010/016):
// состояние → pending-файл → события web UI → отправка → ретраи → wait-loop.
func handleAskUserQuestion(config *tconfig.Config, hd *HookData, sessionName string, topicID int64) {
	totalQuestions := len(hd.ToolInput.Questions)
	answersDir, markerFile := prepareAskUserState(sessionName)
	writeAskUserPending(hd, sessionName)
	emitAskUserEvents(hd, sessionName, totalQuestions)
	sendAskUserQuestions(config, sessionName, topicID, hd.ToolInput.Questions, hd.Cwd)
	retryFailedQuestions(config, hd, sessionName, topicID)
	if waitForAskUserAnswers(config, hd, sessionName, topicID, answersDir, markerFile) {
		allowPermissionResponse()
	}
}

// prepareAskUserState — answers-dir + answering-marker ДО отправки вопросов
// (чинит гонку) + чистка stale-состояний от умершего хука.
func prepareAskUserState(sessionName string) (answersDir, markerFile string) {
	// === Prepare answers directory BEFORE sending questions (fixes race condition) ===
	// Clean up stale answering marker from a previous dead hook process
	markerFile = paths.RunFileFor(sessionName, "godpack-answering-"+sessionName)
	if _, err := os.Stat(markerFile); err == nil {
		if IsAnsweringMarkerStale(markerFile) {
			logDebug("hook-permission: cleaning up stale answering marker before sending questions")
			os.Remove(markerFile)
			os.Remove(paths.RunFileFor(sessionName, "godpack-answer-order-"+sessionName+".txt"))
			os.Remove(askUserDoneMarkerPath(sessionName)) //: stale done-marker from crashed hook
			telegram.DeletePendingFile(sessionName)
			for i := 0; i < 10; i++ {
				telegram.DeleteMultiSelectStateFile(sessionName, i)
			}
		}
	}
	answersDir = paths.RunFileFor(sessionName, "godpack-answers-"+sessionName)
	os.RemoveAll(answersDir) // Clean up old answers directory
	os.MkdirAll(answersDir, 0700)
	//: открытые ask-вопросы прошлого диалога сессии — stale,
	// закрываем (новые создаст sendAskUserQuestions).
	closeAskQuestions(sessionName)
	// Create answering marker early to prevent hook-prompt echo
	os.WriteFile(markerFile, []byte(strconv.FormatInt(time.Now().Unix(), 10)), 0600)
	// / F3: defensive remove of any stale done-marker from a prior session
	os.Remove(askUserDoneMarkerPath(sessionName))
	return answersDir, markerFile
}

// writeAskUserPending — pending-файл вопросов ДО отправки:
// web UI и ретраи читают статус отсюда.
func writeAskUserPending(hd *HookData, sessionName string) {
	// Convert questions to telegram.QuestionData type
	var questionsForPending []telegram.QuestionData
	for _, q := range hd.ToolInput.Questions {
		qd := telegram.QuestionData{
			Question:    q.Question,
			Header:      q.Header,
			MultiSelect: q.MultiSelect,
		}
		for _, opt := range q.Options {
			qd.Options = append(qd.Options, struct {
				Label       string `json:"label"`
				Description string `json:"description"`
			}{Label: opt.Label, Description: opt.Description})
		}
		questionsForPending = append(questionsForPending, qd)
	}
	if err := telegram.CreatePendingFile(sessionName, questionsForPending); err != nil {
		logDebug("hook-permission: failed to create pending file: %v", err)
	} else {
		logDebug("hook-permission: created pending file for %d questions", len(hd.ToolInput.Questions))
	}
}

// emitAskUserEvents — question-события для web UI: вопрос
// виден, даже если Telegram-отправка не удалась; ответы из web пишутся в те
// же answer-файлы, которые ждёт этот hook.
func emitAskUserEvents(hd *HookData, sessionName string, totalQuestions int) {
	for qIdx, q := range hd.ToolInput.Questions {
		if q.Question == "" {
			continue
		}
		opts := make([]map[string]string, 0, len(q.Options))
		for _, opt := range q.Options {
			opts = append(opts, map[string]string{
				"label":       opt.Label,
				"description": opt.Description,
			})
		}
		appendSessionEvent(sessionName, eventlog.Event{
			Source: eventlog.SourceHook,
			Type:   eventlog.TypeQuestion,
			Role:   eventlog.RoleSystem,
			Text:   q.Question,
			Meta: map[string]any{
				"index":        qIdx,
				"total":        totalQuestions,
				"header":       q.Header,
				"multi_select": q.MultiSelect,
				"options":      opts,
			},
		})
	}
}

// MultiselectButtons — чекбоксы MultiSelect + Submit (Part 3);
// сохраняет состояние выбора в файл.
func MultiselectButtons(sessionName string, qIdx int, opts []HookOption) (buttons [][]telegram.InlineKeyboardButton) {
	// Collect option labels
	var optionLabels []string
	for _, opt := range opts {
		optionLabels = append(optionLabels, opt.Label)
	}

	// Save state to memory
	state := &telegram.MultiSelectState{
		Session:       sessionName,
		QuestionIndex: qIdx,
		Selected:      []int{},
		OptionLabels:  optionLabels,
	}
	telegram.SaveMultiSelectStateToFile(state)
	logDebug("hook-permission: saved MultiSelect state to FILE for q%d with %d options: %v", qIdx, len(optionLabels), optionLabels)

	// Generate buttons with new format: ms:session:qIdx:optIdx
	for i, opt := range opts {
		if opt.Label == "" {
			continue
		}
		callbackData := fmt.Sprintf("ms:%s:%d:%d", sessionName, qIdx, i)
		if len(callbackData) > 64 {
			callbackData = callbackData[:64]
		}
		buttons = append(buttons, []telegram.InlineKeyboardButton{
			{Text: "☐ " + opt.Label, CallbackData: callbackData},
		})
	}
	// Submit button: ms:session:qIdx:-1
	submitData := fmt.Sprintf("ms:%s:%d:-1", sessionName, qIdx)
	buttons = append(buttons, []telegram.InlineKeyboardButton{
		{Text: "✓ Submit", CallbackData: submitData},
	})
	return buttons
}

// SingleSelectButtons — обычный вопрос: одна кнопка на опцию.
// Callback: session:questionIndex:totalQuestions:optionIndex (лимит TG — 64 байта).
func SingleSelectButtons(sessionName string, qIdx, totalQuestions int, opts []HookOption) (buttons [][]telegram.InlineKeyboardButton) {
	for i, opt := range opts {
		if opt.Label == "" {
			continue
		}
		callbackData := fmt.Sprintf("%s:%d:%d:%d", sessionName, qIdx, totalQuestions, i)
		if len(callbackData) > 64 {
			callbackData = callbackData[:64]
		}
		buttons = append(buttons, []telegram.InlineKeyboardButton{
			{Text: opt.Label, CallbackData: callbackData},
		})
	}
	return buttons
}

// WithSkipButton добавляет ⏭ Skip в конец клавиатуры.
func WithSkipButton(buttons [][]telegram.InlineKeyboardButton, sessionName string) [][]telegram.InlineKeyboardButton {
	skipData := fmt.Sprintf("skip:%s", sessionName)
	return append(buttons, []telegram.InlineKeyboardButton{
		{Text: "⏭ Skip", CallbackData: skipData},
	})
}

// sendAskUserQuestions — отправка вопросов карточками единого контракта
// : объект-вопрос в internal/answers (opaque id), кнопки —
// одной сборкой (askButtons/answers.Card), callback «ans:<id>:<choice>».
// Старые позиционные кнопки остаются валидными (graceful stale).
func sendAskUserQuestions(config *tconfig.Config, sessionName string, topicID int64, questions []HookQuestion, cwd string) {
	totalQuestions := len(questions)
	for qIdx, q := range questions {
		if q.Question == "" {
			continue
		}
		sendAskCard(config, sessionName, cwd, topicID, askPayload(q, qIdx, totalQuestions))
	}
	setAskMessageRefs(config, sessionName)
}

// retryFailedQuestions — повторная отправка вопросов со статусом failed
// , затем финальный статус.
func retryFailedQuestions(config *tconfig.Config, hd *HookData, sessionName string, topicID int64) {
	totalQuestions := len(hd.ToolInput.Questions)
	// ===: Check if all questions were sent, retry failed ones ===
	pending, _ := telegram.LoadPendingFile(sessionName)
	if pending == nil {
		return
	}
	sentCount := telegram.CountSentQuestions(pending)
	failedCount := telegram.CountFailedQuestions(pending)
	logDebug("hook-permission: Status: %d/%d questions sent, %d failed", sentCount, totalQuestions, failedCount)

	// If not all sent, retry failed questions one more time
	if sentCount < totalQuestions {
		for _, qStatus := range pending.Questions {
			if qStatus.Status != "failed" {
				continue
			}
			//: ретрай по объекту-вопросу из стора (одна сборка)
			if obj, ok := answersStore().OpenAskByIndex(sessionName, qStatus.Index); ok {
				logDebug("hook-permission: RETRY Q%d (previous status: failed)", qStatus.Index)
				sendAskCardByID(config, sessionName, topicID, obj)
			}
		}
		setAskMessageRefs(config, sessionName)
	}

	// Log final status
	pending, _ = telegram.LoadPendingFile(sessionName)
	if pending != nil {
		sentCount = telegram.CountSentQuestions(pending)
		failedCount = telegram.CountFailedQuestions(pending)
		logDebug("hook-permission: Final Status: %d/%d sent, %d failed, waiting for answers", sentCount, totalQuestions, failedCount)
	}
}

// discardAskUserState — полная зачистка состояния AskUser-диалога:
// answers-dir, order, marker, done-marker, pending, multiselect-память
// (F4a/F4b/F5, ветка «все ответы отправлены»).
func discardAskUserState(sessionName, answersDir, orderFile, markerFile string, totalQuestions int) {
	os.RemoveAll(answersDir)
	os.Remove(orderFile)
	os.Remove(markerFile)
	os.Remove(askUserDoneMarkerPath(sessionName))
	telegram.DeletePendingFile(sessionName)
	for i := 0; i < totalQuestions; i++ {
		telegram.DeleteMultiSelectStateMem(sessionName, i)
	}
	//: карточки нового контракта гасим в сторе (повторные
	// нажатия → «вопрос закрыт», cross-channel close не тянет).
	closeAskQuestions(sessionName)
}

// sendOrderedAnswer — доставка одного ответа в tmux в порядке q0→q1→…
// (Part 2: tmux не знает, к какому вопросу ввод). Возвращает
// новое sentCount и bailed=true, если сработал done-marker (
// F4b/F5) и цикл должен выйти.
func sendOrderedAnswer(tmuxName, sessionName, answersDir, orderFile, markerFile string, totalQuestions, sentCount int) (int, bool) {
	// Read current expected question index
	orderData, _ := os.ReadFile(orderFile)
	currentOrder, _ := strconv.Atoi(strings.TrimSpace(string(orderData)))
	if currentOrder < 0 {
		currentOrder = 0
	}

	// Check if answer for current expected question exists
	answerFile := filepath.Join(answersDir, fmt.Sprintf("q%d", currentOrder))
	if _, err := os.Stat(answerFile); err != nil {
		return sentCount, false
	}
	// Answer exists for current question - send it to tmux!
	answerData, _ := os.ReadFile(answerFile)
	answer := string(answerData)

	// Format answer: if it looks like a single number, convert to 1-based
	// If it starts with '[' it's already formatted (MultiSelect)
	var formattedAnswer string
	if strings.HasPrefix(answer, "[") {
		formattedAnswer = answer // MultiSelect already formatted
	} else if idx, err := strconv.Atoi(answer); err == nil {
		formattedAnswer = fmt.Sprintf("%d", idx+1) // 1-based
	} else {
		formattedAnswer = answer // Use as-is
	}

	logDebug("hook-permission: sending q%d=%s to tmux (order %d/%d)", currentOrder, formattedAnswer, currentOrder+1, totalQuestions)
	// === / F4b: intra-send done-marker check ===
	// Closes the same-iteration race: PostToolUse may have fired since F4a.
	// Residual window between this stat and the send syscall is sub-ms and accepted.
	if AskUserDoneMarkerExists(sessionName) {
		logDebug("hook-permission: done-marker detected (intra-send), discarding q%d", currentOrder)
		discardAskUserState(sessionName, answersDir, orderFile, markerFile, totalQuestions)
		return sentCount, true
	}
	// Keystrokes, not paste: the selection dialog needs real Tab/Enter
	// key events and digit shortcuts (Phase 1). В контейнере
	// клавиши отправляет host-listener по файловому мосту (P2.2).
	if err := tmuxSendKeysForHook(tmuxName, formattedAnswer); err != nil {
		logDebug("hook-permission: FAILED to send answer to tmux: %v", err)
		return sentCount, false
	}
	logDebug("hook-permission: sent q%d=%s to tmux successfully", currentOrder, formattedAnswer)
	// === / F5: post-send done-marker check ===
	// Send already happened (syscall returned); do NOT increment sentCount —
	// this answer likely leaked. Bail out to avoid sending the NEXT one.
	if AskUserDoneMarkerExists(sessionName) {
		logDebug("hook-permission: done-marker detected (post-send), exiting without incrementing sentCount")
		discardAskUserState(sessionName, answersDir, orderFile, markerFile, totalQuestions)
		return sentCount, true
	}
	// Delete the answer file to mark it as sent
	os.Remove(answerFile)
	// Increment order
	sentCount++
	// Wait for Claude Code to process the answer before sending the next one
	// Without this delay, subsequent answers arrive before the interactive prompt is ready
	// and get interpreted as regular text input instead of AskUserQuestion selections
	if sentCount < totalQuestions {
		logDebug("hook-permission: waiting 3s for Claude to process answer before sending next")
		time.Sleep(3 * time.Second)
	}
	os.WriteFile(orderFile, []byte(strconv.Itoa(currentOrder+1)), 0600)
	return sentCount, false
}

// ResolveTmuxSessionName — фактическое имя tmux-сессии: короткое имя, затем
// полный путь, дефолт — короткое.
func ResolveTmuxSessionName(sessionName, cwd string) string {
	short, full := tmuxNames(sessionName, cwd)
	if tmuxExistsForHook(short) {
		return short
	}
	if tmuxExistsForHook(full) {
		return full
	}
	return short // Default to short name
}

// tmuxNames — имена tmux-сессий (dots → underscores, как в sessions.Name):
// tmux трактует точку как разделитель window/pane, поэтому имя с точкой
// иначе не находится.
func tmuxNames(sessionName, cwd string) (short, full string) {
	return sessions.Name(sessionName), sessions.Name(cwd)
}

// initAskUserWait — подготовка wait-loop: имя tmux-сессии, уведомление
// топика о ожидании, order-файл (Part 2 /).
func initAskUserWait(config *tconfig.Config, hd *HookData, sessionName string, topicID int64, markerFile string) (skipFile, tmuxName, orderFile string) {
	skipFile = paths.RunFileFor(sessionName, "godpack-skip-"+sessionName)
	tmuxName = ResolveTmuxSessionName(sessionName, hd.Cwd)
	logDebug("hook-permission: smart waiting started (tmux=%s, marker=%s)", tmuxName, markerFile)

	//: Notify user in Telegram that we're waiting for answers.
	//: fire-and-forget через очередь listener'а.
	NotifyAsync(config, config.GroupID, topicID,
		"⏳ AskUserQuestion: ожидаю ответа в Telegram...", "")
	NotifySessionMM(config, sessionName, "⏳ AskUserQuestion: ожидаю ответа.")

	// === Part 2: Track current question order ===
	// We need to send answers in order (q0 -> q1 -> q2) because tmux
	// just accepts input without knowing which question it's for
	orderFile = paths.RunFileFor(sessionName, "godpack-answer-order-"+sessionName+".txt")
	os.WriteFile(orderFile, []byte("0"), 0600) // Start with question 0
	return skipFile, tmuxName, orderFile
}

// waitForAskUserAnswers — wait-loop доставки ответов (полл 500мс; skip;
// проверка tmux-сессии каждые 10с; таймаут 3мин —). Пути, уже
// ответившие allow (skip / tmux закрыт / таймаут), возвращают false;
// нормальное завершение — true (allow печатает вызывающий).
func waitForAskUserAnswers(config *tconfig.Config, hd *HookData, sessionName string, topicID int64, answersDir, markerFile string) bool {
	totalQuestions := len(hd.ToolInput.Questions)
	// Smart waiting logic - answers dir and marker already created before sending questions
	skipFile, tmuxName, orderFile := initAskUserWait(config, hd, sessionName, topicID, markerFile)

	// Check interval: every 500ms for answer, every 10s for tmux session
	checkCount := 0
	sentCount := 0 // Track how many answers we've sent to tmux
	waitStart := time.Now()
	const answerWaitTimeout = 180 * time.Second //: 3 minute timeout

	for {
		time.Sleep(500 * time.Millisecond)
		checkCount++

		// === / F4a: pre-send done-marker check ===
		// If AskUserQuestion already completed in Claude Code, bail out before any send this iteration.
		if AskUserDoneMarkerExists(sessionName) {
			logDebug("hook-permission: done-marker detected (pre-send), discarding remaining %d/%d answers", sentCount, totalQuestions)
			discardAskUserState(sessionName, answersDir, orderFile, markerFile, totalQuestions)
			break
		}

		var bailed bool
		sentCount, bailed = sendOrderedAnswer(tmuxName, sessionName, answersDir, orderFile, markerFile, totalQuestions, sentCount)
		if bailed {
			break
		}

		// Check if ALL answers were sent to tmux
		if sentCount >= totalQuestions {
			logDebug("hook-permission: all %d answers sent to tmux, waiting 5s for processing", totalQuestions)
			time.Sleep(5 * time.Second)
			discardAskUserState(sessionName, answersDir, orderFile, markerFile, totalQuestions)
			logDebug("hook-permission: deleted pending file for session %s", sessionName)
			break
		} else if sentCount > 0 {
			logDebug("hook-permission: still waiting, sentCount=%d/%d (no send this iteration)", sentCount, totalQuestions)
		}

		// Check if user clicked Skip
		if _, err := os.Stat(skipFile); err == nil {
			logDebug("hook-permission: user skipped the question")
			os.Remove(skipFile)
			os.Remove(orderFile)
			os.Remove(markerFile)
			os.Remove(askUserDoneMarkerPath(sessionName))
			telegram.DeletePendingFile(sessionName)
			// Return allow without answer - Claude will see "declined to answer".
			//: allow рендерит нативный диалог AskUserQuestion в панели —
			// оставленный открытым, он подтверждает первый вариант от любого
			// Enter. Skip = явный отказ: отвечаем allow, ждём рендера диалога
			// и гасим его Esc (агент видит «отказ отвечать», а не вариант №1).
			allowPermissionResponse()
			time.Sleep(1500 * time.Millisecond)
			if err := tmuxSendKeysForHook(tmuxName, "Escape"); err != nil {
				logDebug("hook-permission: skip: escape dialog: %v", err)
			}
			return false
		}

		// Every 10 seconds (20 checks), check if tmux session still exists
		if checkCount%20 == 0 {
			if !tmuxExistsForHook(tmuxName) {
				logDebug("hook-permission: tmux session closed, aborting wait")
				os.Remove(orderFile)
				os.Remove(markerFile)
				os.Remove(askUserDoneMarkerPath(sessionName))
				telegram.DeletePendingFile(sessionName)
				// Session closed - return allow
				allowPermissionResponse()
				return false
			}
			logDebug("hook-permission: still waiting (tmux active, %ds elapsed)", checkCount/2)
		}

		//: Timeout check - auto-allow if waiting too long
		if time.Since(waitStart) > answerWaitTimeout {
			askUserTimeoutBranch(config, sessionName, topicID, answersDir, orderFile, markerFile, totalQuestions, waitStart)
			return false
		}
	}

	logDebug("hook-permission: wait complete, returning allow")
	return true
}

// askUserTimeoutBranch — таймаут ожидания ответа: полная
// зачистка состояния (включая multiselect-файлы) + уведомление топика.
// allow печатает здесь же — вызывающий после этого просто выходит.
func askUserTimeoutBranch(config *tconfig.Config, sessionName string, topicID int64, answersDir, orderFile, markerFile string, totalQuestions int, waitStart time.Time) {
	logDebug("hook-permission: TIMEOUT after %v, auto-allowing", time.Since(waitStart))
	emitDedicatedPin(config, sessionName, "in.session.question", map[string]any{
		"kind": "ask_user", "status": "timeout", "questions": totalQuestions,
	})
	// Clean up all state files
	discardAskUserState(sessionName, answersDir, orderFile, markerFile, totalQuestions)
	for i := 0; i < totalQuestions; i++ {
		telegram.DeleteMultiSelectStateFile(sessionName, i)
	}
	// Notify via Telegram (: через очередь listener'а)
	NotifyAsync(config, config.GroupID, topicID,
		"⏰ AskUserQuestion: timeout waiting for answer, allowed in tmux", "")
	NotifySessionMM(config, sessionName, "⏰ AskUserQuestion: timeout, allowed in tmux")
	// Auto-allow so tmux becomes interactive again
	allowPermissionResponse()
}
