package hooks

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/MaximShalankin/godpack/internal/automation"
	tconfig "github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/interp"
	"github.com/MaximShalankin/godpack/internal/paths"
)

// HandleOutputHook — точка входа: parse → handleOutputEvent; deny
// pipeline'а выходит отсюда stderr + exit 2 (вызов
// блокируется, причина уходит агенту).
func HandleOutputHook() error {
	config, hd, ok := parseOutputHookInput()
	if !ok {
		return nil
	}
	if err := handleOutputEvent(config, hd); err != nil {
		if d, isDeny := err.(*gateDenyError); isDeny {
			fmt.Fprintln(os.Stderr, d.v.Reason)
			os.Exit(2)
		}
		return err
	}
	return nil
}

// handleOutputEvent — сессия → pre-tool pipeline (контрактные гейты) →
// event-log → Telegram-ветка (PostToolUse-редактирование или
// PreToolUse-отправка). Вынесено из HandleOutputHook ради тестируемости:
// deny возвращается gateDenyError'ом, а не os.Exit.
func handleOutputEvent(config *tconfig.Config, hd *HookData) error {
	logDebug("hook-output: event=%s tool=%s transcript=%s", hd.HookEventName, hd.ToolName, hd.TranscriptPath)

	//: spawn-marker — только enqueue в outbox, без создания.
	if hd.HookEventName == "PostToolUse" && handleInstanceSpawnMarker(config, hd) {
		return nil
	}

	// Find session by matching cwd with saved path (deterministic lookup)
	sessionName, topicID, found := resolveSession(config, hd.Cwd)
	//: учёт токенов не зависит от Telegram/темы — очередь
	// пополняется и для сессии без topic_id, и для ненайденного cwd.
	if hd.HookEventName == "PostToolUse" {
		enqueueUsageCheck(sessionName, hd.Cwd, hd.TranscriptPath, hd.HookEventName, 0)
	}
	if !found || sessionName == "" {
		return handleUnresolvedCwd(config, hd)
	}

	//: pre-tool pipeline — ВСЕ контрактные гейты до
	// emitAgentEvent и recordOutputEvents и вне ветки топика: enforcement
	// не зависит от Telegram, deny не оставляет фантомный tool_started
	// (структурно). Порядок: tool policy → instance-zone →
	// inbox → tickets → vault.
	var notices []gateVerdict
	switch hd.HookEventName {
	case "PreToolUse":
		deny, ns := runPreToolPipeline(config, hd, sessionName)
		if deny != nil {
			return &gateDenyError{*deny}
		}
		notices = ns
	case "PostToolUse":
		notices = runPostToolPipeline(config, hd, sessionName)
	}

	pinEvent := "tool_start"
	if hd.HookEventName == "PostToolUse" {
		pinEvent = "tool_end"
	}
	emitAgentEvent(config, hd, sessionName, pinEvent, nil)

	if topicID == 0 || config.GroupID == 0 {
		return nil
	}

	//: tool activity means Claude is mid-work — keep the busy
	// marker fresh through long tool-heavy runs (marker TTL is crash-safety,
	// not a work-duration bound).
	automation.TouchBusyIfExists(sessionName)

	//: tool/assistant-события пишем независимо от Telegram
	// (web UI должен работать и при disabled боте).
	transcriptPath, toolOutputCache, stop := recordOutputEvents(config, hd, sessionName)
	if stop {
		return nil
	}

	//: Notify-часть гейтов — только здесь, в Telegram-ветке
	// с топиком; warn без топика в группу с threadID 0 не уходит.
	deliverGateNotices(config, sessionName, topicID, notices)

	// transcriptPath уже вычислен выше (: общий для event log и
	// Telegram-ветки).
	if transcriptPath == "" {
		return nil
	}
	_, statErr := os.Stat(transcriptPath)
	fmt.Fprintf(os.Stderr, "hook-output: transcript=%s exists=%v\n", transcriptPath, statErr == nil)

	cacheFile := toolCacheFile(sessionName)
	msgIDFile := toolMsgIDFile(sessionName)
	lastSent, _ := os.ReadFile(cacheFile)

	if hd.HookEventName == "PostToolUse" {
		handlePostToolUse(config, hd, sessionName, topicID, transcriptPath, cacheFile, msgIDFile, lastSent, toolOutputCache)
		return nil
	}
	if hd.HookEventName == "PreToolUse" && hd.ToolName != "" {
		handlePreToolUseMessage(config, hd, sessionName, topicID, cacheFile, msgIDFile, lastSent)
	}
	return nil
}

// handleUnresolvedCwd — cwd-граница: сессия
// по cwd не резолвится (симлинк/смена path/docker-mount) — enforcement при
// этом не отключается: если cwd лежит внутри path зарегистрированной
// сессии, pipeline применяется к её проекту (policy-only: без
// Telegram-адресации и маршрутизации событий; notice'ы без топика молча
// пропадают, их след — в аудите). PreToolUse — pre-tool pipeline (deny
// возможен); PostToolUse — post-часть (inbox-переходы/напоминание о
// квитанции + vault-реиндекс, deny нет — запись уже сделана). Вне всех
// проектов — прежнее поведение (без политики) + аудит-строка resolve=miss
// (пишется для обоих событий: Post может промахнуться независимо от Pre —
// например, сбой pane между вызовами).
func handleUnresolvedCwd(config *tconfig.Config, hd *HookData) error {
	project, ok := policyProjectForCwd(config, hd.Cwd)
	if !ok {
		auditResolveMiss(hd)
		return nil
	}
	switch hd.HookEventName {
	case "PreToolUse":
		logDebug("pretool: resolve=fallback session=%s cwd=%s (policy-only)", project, hd.Cwd)
		if deny, _ := runPreToolPipeline(config, hd, project); deny != nil {
			return &gateDenyError{*deny}
		}
	case "PostToolUse":
		logDebug("posttool: resolve=fallback session=%s cwd=%s (policy-only)", project, hd.Cwd)
		for _, n := range runPostToolPipeline(config, hd, project) {
			//: топика нет — notice не доставляется; след
			// фиксируем в аудите (docs/harness.md §6).
			n.Audit = true
			auditGateVerdict(project, hd, n)
		}
	}
	return nil
}

// toolCacheFile / toolMsgIDFile — cache/msgID 🔧-сообщений в per-session
// run-dir (D3): host-side интерпретатор и контейнерный хук
// работают с одним смонтированным каталогом (gp-home/.godpack-run);
// os.TempDir контейнера host'у недоступен.
func toolCacheFile(session string) string {
	return paths.RunFileFor(session, "godpack-cache-"+session)
}

func toolMsgIDFile(session string) string {
	return paths.RunFileFor(session, "godpack-msgid-"+session)
}

// parseOutputHookInput — конфиг + stdin + разбор JSON, включая сырой
// tool_input для отображения параметров инструмента.
func parseOutputHookInput() (*tconfig.Config, *HookData, bool) {
	config, err := loadConfig()
	if err != nil {
		return nil, nil, false
	}

	rawData, _ := io.ReadAll(os.Stdin)
	if len(rawData) == 0 {
		return nil, nil, false
	}

	var hd HookData
	if err := json.Unmarshal(rawData, &hd); err != nil {
		return nil, nil, false
	}

	// Extract tool input for display directly from raw JSON
	// Parse only once to avoid double unmarshaling
	var rawJSON map[string]interface{}
	if err := json.Unmarshal(rawData, &rawJSON); err == nil {
		if ti, ok := rawJSON["tool_input"].(map[string]interface{}); ok && len(ti) > 0 {
			// Store the input map directly (no need for "data" wrapper)
			if hd.ToolInput.Raw == nil {
				hd.ToolInput.Raw = make(map[string]interface{})
			}
			for k, v := range ti {
				hd.ToolInput.Raw[k] = v
			}
		}
	}
	return config, &hd, true
}

// recordOutputEvents — event-log ветка: tool-события и
// промежуточный assistant-текст пишутся независимо от Telegram. Возвращает
// transcriptPath, кэш tool-output и stop=true, если Telegram выключен
// (enabled=false) — дальше идти некому.
func recordOutputEvents(config *tconfig.Config, hd *HookData, sessionName string) (transcriptPath, toolOutputCache string, stop bool) {
	// transcriptPath нужен и для tool output, и для промежуточного assistant text.
	transcriptPath = hd.TranscriptPath
	if transcriptPath == "" {
		transcriptPath = FindTranscriptPath(hd.Cwd)
	}
	if hd.HookEventName == "PostToolUse" && transcriptPath != "" {
		toolOutputCache = getLastToolResult(transcriptPath)
	}
	RecordToolEvent(sessionName, hd, toolOutputCache)
	if !config.Enabled {
		// Telegram-ветка ниже не выполнится; промежуточный assistant-текст
		// фиксируем здесь. В enabled-режиме это сделает
		// sendAssistantTextIfNeeded (без второго чтения транскрипта).
		if hd.HookEventName == "PostToolUse" {
			RecordAssistantTextEvent(sessionName, transcriptPath)
		}
		return transcriptPath, toolOutputCache, true
	}
	return transcriptPath, toolOutputCache, false
}

// handlePostToolUse — редактирование отправленного PreToolUse-сообщения
// результатом инструмента + промежуточный assistant-текст + файлы
// telegram_out/ (/016/030).
func handlePostToolUse(config *tconfig.Config, hd *HookData, sessionName string, topicID int64, transcriptPath, cacheFile, msgIDFile string, lastSent []byte, toolOutputCache string) {
	// === /: signal AskUserQuestion completion ===
	// F2: write done-marker so hook-permission wait loop can bail out early and
	// stop force-feeding remaining answers into the next prompt as free text.
	// Gate on both tool name AND active answering marker to avoid spurious writes.
	if hd.ToolName == "AskUserQuestion" {
		answeringMarker := paths.RunFileFor(sessionName, "godpack-answering-"+sessionName)
		if _, err := os.Stat(answeringMarker); err == nil {
			if err := writeAskUserDoneMarker(sessionName); err != nil {
				fmt.Fprintf(os.Stderr, "hook-output: failed to write askuser done-marker: %v\n", err)
			} else {
				logDebug("hook-output: wrote askuser done-marker for session %s (PostToolUse AskUserQuestion)", sessionName)
				//: карточки единого контракта закрываем сразу —
				// кнопки/текстовые fallback'и больше не актуальны.
				closeAskQuestions(sessionName)
			}
		}
	}
	if msgIDData, err := os.ReadFile(msgIDFile); err == nil {
		if msgID, err := strconv.ParseInt(string(msgIDData), 10, 64); err == nil && msgID > 0 {
			// Get tool output instead of assistant message
			toolOutput := toolOutputCache
			fmt.Fprintf(os.Stderr, "hook-output: PostToolUse toolOutput_len=%d\n", len(toolOutput))
			if toolOutput != "" {
				// Truncate tool output to keep it concise
				const maxToolOutput = 500
				if len(toolOutput) > maxToolOutput {
					toolOutput = toolOutput[:maxToolOutput] + "..."
				}
				msgToEdit := fmt.Sprintf("🔧 %s\n\n%s", hd.ToolName, toolOutput)
				//: the worker prepended the 💭 note — telegram.EditMessage
				// replaces the whole text, so re-prepend it here.
				if noteData, err := os.ReadFile(interp.NoteFile(sessionName, msgID)); err == nil {
					if note := strings.TrimSpace(string(noteData)); note != "" {
						msgToEdit = fmt.Sprintf("💭 %s\n\n%s", note, msgToEdit)
					}
				}
				// Only edit if message changed (normalize for comparison)
				if strings.TrimSpace(string(lastSent)) != strings.TrimSpace(msgToEdit) {
					os.WriteFile(cacheFile, []byte(msgToEdit), 0600)
					EditMessage(config, config.GroupID, msgID, topicID, msgToEdit)
					fmt.Fprintf(os.Stderr, "hook-output: edited message %d\n", msgID)
				}
			}
			// Send intermediate assistant text if available (fixes)
			sendAssistantTextIfNeeded(config, sessionName, topicID, transcriptPath)
			// Scan telegram_out/ and send any files (instant delivery after tool use)
			sendTelegramOutFiles(config, hd.Cwd, config.GroupID, topicID)
			return
		}
	}
	// Also try to send text when msgID missing (edge case)
	sendAssistantTextIfNeeded(config, sessionName, topicID, transcriptPath)
	// Scan telegram_out/ and send any files (instant delivery after tool use)
	sendTelegramOutFiles(config, hd.Cwd, config.GroupID, topicID)
	fmt.Fprintf(os.Stderr, "hook-output: PostToolUse but no msgID to edit\n")
}

// debugLogAskUserQuestions — диагностика AskUserQuestion в PreToolUse
// (вопросы из полей Questions/Raw; отправка — TODO).
func debugLogAskUserQuestions(hd *HookData) {
	fmt.Fprintf(os.Stderr, "hook-output: AskUserQuestion, Questions=%d, Raw keys=%v\n", len(hd.ToolInput.Questions), getMapKeys(hd.ToolInput.Raw))

	// Extract questions from either Questions field or Raw map
	var allQuestions []map[string]interface{}

	// Try Questions field first
	for _, q := range hd.ToolInput.Questions {
		qMap := map[string]interface{}{
			"question": q.Question,
			"header":   q.Header,
		}
		var opts []interface{}
		for _, opt := range q.Options {
			opts = append(opts, map[string]interface{}{
				"label":       opt.Label,
				"description": opt.Description,
			})
		}
		qMap["options"] = opts
		allQuestions = append(allQuestions, qMap)
	}

	// If Questions field empty, try Raw map
	if len(allQuestions) == 0 && len(hd.ToolInput.Raw) > 0 {
		if qs, ok := hd.ToolInput.Raw["questions"].([]interface{}); ok {
			for _, q := range qs {
				if qMap, ok := q.(map[string]interface{}); ok {
					allQuestions = append(allQuestions, qMap)
				}
			}
		}
	}

	if len(allQuestions) > 0 {
		fmt.Fprintf(os.Stderr, "hook-output: Found %d questions in AskUserQuestion\n", len(allQuestions))
		// TODO: Send to Telegram and wait for answers
		// For now just log that we found them
	}
}

// FormatToolInputInfo — параметры инструмента для 🔧-сообщения (сырые
// key-value из tool_input, длинные значения укорочены).
func FormatToolInputInfo(hd *HookData) string {
	if len(hd.ToolInput.Raw) == 0 {
		return ""
	}
	var parts []string
	for k, v := range hd.ToolInput.Raw {
		if strVal := fmt.Sprintf("%v", v); strVal != "" {
			// Truncate long values
			if len(strVal) > 100 {
				strVal = strVal[:97] + "..."
			}
			parts = append(parts, fmt.Sprintf("%s: %s", k, strVal))
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return "\n" + strings.Join(parts, "\n")
}

// handlePreToolUseMessage — 🔧-сообщение перед вызовом инструмента: дедуп
// против последнего отправленного, интерпретация через воркер listener'а
// (: хук не ждёт модель) или прямая отправка.
func handlePreToolUseMessage(config *tconfig.Config, hd *HookData, sessionName string, topicID int64, cacheFile, msgIDFile string, lastSent []byte) {
	// Debug for AskUserQuestion
	if hd.ToolName == "AskUserQuestion" {
		debugLogAskUserQuestions(hd)
	}

	inputInfo := FormatToolInputInfo(hd)
	finalMsg := fmt.Sprintf("🔧 %s%s", hd.ToolName, inputInfo)
	// Check duplicate against the last SENT message (worker maintains cacheFile)
	if strings.TrimSpace(string(lastSent)) == strings.TrimSpace(finalMsg) {
		fmt.Fprintf(os.Stderr, "hook-output: PreToolUse duplicate, skipping\n")
		return
	}
	//: interpretation via listener worker; the hook never waits
	// for the model. On queue failure — direct send without the note.
	if interp.TriggerEnabled(config, "pretooluse") {
		prompt := fmt.Sprintf("Инструмент: %s%s", hd.ToolName, inputInfo)
		if interp.Enqueue(sessionName, config.GroupID, topicID, "pretool", prompt, finalMsg) == nil {
			logDebug("interp: queued pretool session=%s tool=%s", sessionName, hd.ToolName)
			return
		}
		logDebug("interp: queue unavailable, direct send fallback session=%s", sessionName)
	}
	os.WriteFile(cacheFile, []byte(finalMsg), 0600)
	if msgID, err := SendMessageGetID(config, config.GroupID, topicID, finalMsg); err == nil && msgID > 0 {
		os.WriteFile(msgIDFile, []byte(strconv.FormatInt(msgID, 10)), 0600)
		fmt.Fprintf(os.Stderr, "hook-output: PreToolUse sent msgID=%d\n", msgID)
	}
}
