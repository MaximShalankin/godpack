package main

// telegram_updates.go: обработка одного апдейта
// Telegram, выделенная из listen() (commands.go). listen остаётся тонким
// poll-циклом + диспетчеризацией; вся логика веток (колбэки, фото,
// документы, текст, one-shot Claude) живёт здесь. Поведение перенесено 1:1
// из commands.go, без функциональных изменений.

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/MaximShalankin/godpack/internal/addons"
	"github.com/MaximShalankin/godpack/internal/eventlog"
	"github.com/MaximShalankin/godpack/internal/pins"
	"github.com/MaximShalankin/godpack/internal/recipes"
)

// maybeRefreshConfig — единая точка обновления снапшота конфига перед
// операциями, зависящими от реестра сессий (: refresh по
// флагу web-настроек/actions или по mtime ручных правок).
// maybeRefreshConfig — снапшот для роутинга апдейтов.
// : источник правды — configStore, а не локальная переменная
// цикла: раньше переменная обновлялась только если перечитывание
// случилось ровно в этом апдейте, а mtime/флаг потребляли другие
// потребители (пути доставки) → цикл мог вечно держать протухший
// конфиг («No session linked» для свежей CLI-сессии). Теперь: refresh
// по флагу/mtime + всегда снапшот store; store пуст (не-listener
// контекст) — прежняя переменная.
func maybeRefreshConfig(cfg *Config) *Config {
	fresh := refreshConfigStore()
	if c := configStore.Snapshot(); c != nil {
		if fresh != nil {
			// 8б: подхватить opencode-сессии, созданные вне
			// listener'а (CLI godpack start … opencode) — мосты идемпотентны.
			startOCBridges(c)
		}
		return c
	}
	return cfg
}

// handleUpdate диспетчеризирует один апдейт. Возвращает снапшот конфига,
// который цикл listen должен принять (nil — оставить прежний).
// : тонкий TG-адаптер — апдейт нормализуется в
// transport.Message, policy-гейт исполняет единый dispatcher
// (internal/transport; семантика, поведение бит-в-бит),
// здесь остаются только TG-эффекты и route.
func handleUpdate(config *Config, update TelegramUpdateItem) *Config {
	if update.CallbackQuery != nil {
		cb := update.CallbackQuery
		m := tgCallbackToTransport(cb)
		dec := transportDispatcher.Dispatch(m, config.ResolvePrincipal)
		if dec.Self {
			return nil
		}
		var chatID int64
		if cb.Message != nil {
			chatID = cb.Message.Chat.ID
		}
		if !dec.Deliver {
			applyDecisionTG(config, dec, m, chatID, 0, cb.From.ID)
			return nil
		}
		emitIncomingPin(m, chatID, 0)
		handleCallbackQuery(config, update.CallbackQuery)
		return nil
	}
	msg := &update.Message
	m := tgMessageToTransport(msg)
	dec := transportDispatcher.Dispatch(m, config.ResolvePrincipal)
	if dec.Self {
		return nil
	}
	if !dec.Deliver {
		applyDecisionTG(config, dec, m, msg.Chat.ID, msg.MessageThreadID, msg.From.ID)
		return nil
	}
	emitIncomingPin(m, msg.Chat.ID, msg.MessageThreadID)
	return handleTelegramMessage(config, msg)
}

// startBackgroundWorkers поднимает фоновые подсистемы listener'а
// (выделено из listen, Р2.2; порядок старта сохранён).
func startBackgroundWorkers(config *Config) {
	// Start background transcript error watcher (forwards new API errors to topics)
	startErrorWatcher()

	// Start status feed writer (F3: ~/.godpack-status.json для консоли и города)
	startStatusFeedWriter()

	//: pending-разрешения — детект ответа в панели/исчезновения сессии.
	startPermissionWatcher()

	//: retention event log (web UI). Не трогает фиду/консоль.
	startEventLogMaintenance(config)
	//: локальный web UI (127.0.0.1, только при ui.enabled=true).
	startWebUI(config)

	// Start LLM hook-interpretation worker
	if config.Interpreter.Enabled {
		fmt.Printf("Interpreter: enabled (model=%s)\n", effectiveInterpreterConfig(config).Model)
	}
	startInterpWorker()

	///Ф3: watchdog прогонов + снапшот-пин in.run.state.
	startRunsWatchdog()
	startRunsStateKeeper()

	//: учёт токенов по API-вызовам (usage-JSONL + отчёт).
	startUsageWorker()

	//: мост tmux для container-hook'ов (в контейнере tmux
	// нет; запросы exists/send_keys исполняет listener).
	startContainerTmuxBridge()
	startContainerPinsBridge()
	startTicketsWatch()

	// фаза 0: телеметрия потребления контейнеров → eventlog
	// (container.stats_interval_sec; <0 — выкл; без контейнеров — no-op).
	startContainerStatsWorker(config)

	//: deny-хиты egress-прокси (access.log → in.egress.denied).
	// Только при container.egress=proxy; при off — no-op.
	startEgressWatch(config)
	//: reconciler egress-политики (уровни сессий → squid.conf).
	// Начальная конвергенция + ticker ≤60с; при off — no-op.
	startEgressReconcile(config)

	// порция 8б: SSE-мосты opencode-сессий (ответы → event log
	// и Telegram). Мосты переживают рестарт listener'а через adopt порта.
	startOCBridges(config)

	// Start automation scheduler worker
	startAutomationWorker()

	//: поллинг inbox зарегистрированных проектов (off|lazy|force|queue)
	startInboxWatcher()

	//: outbox экземпляров (hook/CLI/web → requested → create)
	startInstanceWorker()

	//: очередь исходящих Telegram-сообщений (hooks → listener)
	startTGOutboxWorker()

	//: входящий Mattermost-адаптер (transports.mattermost.
	// enabled; выкл — тихий no-op на каждом тике).
	startMattermostWorker()

	//: воркеры аддонов с Go-стороной. С встроенных
	// воркерных аддонов нет (esllimits — внешний Go-воркер, заготовка
	// godpack-addon-esllimits); реестр остаётся инфраструктурой.
	// Каждый воркер сам проверяет addons.<id>.enabled на цикле.
	addons.StartWorkers(context.Background(), addons.WorkerDeps{
		Config:   currentConfig,
		Bus:      pinsBus,
		DebugLog: logDebug,
	})

	//: надзор за локальными API-шлюзами и eager-старт.
	go proxyMgr.Supervise(context.Background())
	go proxyMgr.StartEager(context.Background())

	//: срабатывания fallback шлюза — в eventlog (сессия gateway).
	startProxyFallbackWatcher()
}

// handleCallbackQuery — нажатия кнопок (AskUserQuestion, автоматизации,
// skip, multiselect). Авторизация: только владелец из config.ChatID.
func handleCallbackQuery(config *Config, cb *CallbackQuery) {
	//: колбэки тоже маршрутизируются по свежему store (раньше
	// работали на протухшей переменной цикла — та же дыра, что в
	// handleTextMessage, только без симптома «No session linked»).
	config = maybeRefreshConfig(config)
	// DEBUG: Log ALL callbacks BEFORE auth check (to diagnose filtering)
	fmt.Printf("[callback] DEBUG: from_id=%d config_chat_id=%d data=%q\n", cb.From.ID, config.ChatID, cb.Data)

	// Only accept from authorized user
	if cb.From.ID != config.ChatID {
		fmt.Printf("[callback] REJECTED: from_id=%d != config_chat_id=%d\n", cb.From.ID, config.ChatID)
		//: молчаливый отказ колбэка → аудит с субъектом.
		var chatID int64
		if cb.Message != nil {
			chatID = cb.Message.Chat.ID
		}
		auditIncomingDeny("callback", chatID, cb.From.ID)
		answerCallbackQuery(config, cb.ID) // Acknowledge to prevent button stuck in loading
		return
	}
	//: в чате наблюдателя кнопок быть не должно; если появились
	// (старая карточка) — гасим без действия, с аудитом.
	if config.ObserverChatID != 0 && cb.Message != nil && cb.Message.Chat.ID == config.ObserverChatID {
		auditObserverTelegram(cb.Message.Chat.ID, cb.From.ID)
		answerCallbackQuery(config, cb.ID)
		return
	}

	answerCallbackQuery(config, cb.ID)

	//: кнопки единого контракта решений «ans:<id>:<choice>»
	// (ask-вопросы; permission остаётся на «perm:» — свой legacy-формат).
	if strings.HasPrefix(cb.Data, "ans:") {
		handleAnswerCallback(config, cb)
		return
	}

	//: карточки разрешений (perm:allow|deny:<id>).
	if strings.HasPrefix(cb.Data, "perm:") {
		handlePermissionCallback(config, cb)
		return
	}

	//: automation card buttons. MUST come before the generic
	// AskUserQuestion parseCallbackData — "sch:run:0" would
	// misparse as session "sch".
	if strings.HasPrefix(cb.Data, "sch:") {
		handleScheduleCallback(config, cb)
		return
	}

	// Check for Skip button: callback data format "skip:sessionName"
	if strings.HasPrefix(cb.Data, "skip:") {
		handleSkipCallback(config, cb)
		return
	}

	//: решение human-гейта прогона, формат
	// gate:<run-id>:<gate-id>:<pass|fail>.
	if strings.HasPrefix(cb.Data, "gate:") {
		handleRunGateCallback(config, cb)
		return
	}
	//: snooze прогона и ручное возобновление.
	if strings.HasPrefix(cb.Data, "park:") {
		handleRunParkCallback(config, cb)
		return
	}
	if strings.HasPrefix(cb.Data, "runresume:") {
		handleRunResumeCallback(config, cb)
		return
	}

	// Check for new MultiSelect callback format: ms:session:qIdx:optIdx
	if strings.HasPrefix(cb.Data, "ms:") {
		sessionName, qIdx, optIdx, ok := parseMultiSelectCallback(cb.Data)
		if ok {
			handleMultiSelectToggle(config, sessionName, qIdx, optIdx, cb)
		}
		return
	}

	// AskUserQuestion answer: session:questionIndex:optionIndex (3 parts)
	// or session:questionIndex:totalQuestions:optionIndex (4 parts)
	handleAskAnswerCallback(config, cb)
}

// handleRunGateCallback — решение human-гейта прогона кнопкой
// : gate:<run-id>:<gate-id>:<pass|fail>. Пишет результат
// в gate-results, эмитит пин и подталкивает агента в сессии.
func handleRunGateCallback(config *Config, cb *CallbackQuery) {
	parts := strings.Split(strings.TrimPrefix(cb.Data, "gate:"), ":")
	// формат: gate:<run>:<gate>:<pass|fail> (Ф2, все пункты) или
	// gate:<run>:<gate>:<N|all>:<pass|fail> (С3, per-пункт).
	var runID, gateID, item, verdict string
	switch len(parts) {
	case 3:
		runID, gateID, verdict = parts[0], parts[1], parts[2]
	case 4:
		runID, gateID, item, verdict = parts[0], parts[1], parts[2], parts[3]
	default:
		logDebug("[callback] gate: bad format %q", cb.Data)
		return
	}
	if verdict != recipes.GatePass && verdict != recipes.GateFail {
		logDebug("[callback] gate: bad verdict %q", cb.Data)
		return
	}
	runs, err := recipes.ListRuns("")
	if err != nil {
		return
	}
	var m recipes.Meta
	found := false
	for _, r := range runs {
		if r.RunID == runID {
			m, found = r, true
			break
		}
	}
	if !found {
		if cb.Message != nil {
			editMessageRemoveKeyboard(config, cb.Message.Chat.ID, cb.Message.MessageID, "⏹ Прогон не найден")
		}
		return
	}
	results, _ := recipes.ReadGateResults(m.Recipe, m.RunID)
	hs := recipes.HumanGate(results, gateID)
	// принимаем вердикты, пока гейт в pending без бинарной резолюции;
	// per-пунктные записи Last не закрывают окно (С3)
	if !hs.HasPending || hs.PlainRes != "" {
		if cb.Message != nil {
			editMessageRemoveKeyboard(config, cb.Message.Chat.ID, cb.Message.MessageID, "⏹ Гейт уже решён")
		}
		return
	}
	var pendingItems []string
	var stageOfPending string
	for i := range results {
		if results[i].Gate == gateID && results[i].Status == recipes.GatePending {
			pendingItems = results[i].Items
			stageOfPending = results[i].Stage
		}
	}
	if item != "" && len(pendingItems) > 0 && item != "all" {
		if n, err := strconv.Atoi(item); err != nil || n < 1 || n > len(pendingItems) {
			logDebug("[callback] gate: bad item %q", cb.Data)
			return
		}
	}
	if item == "all" && len(pendingItems) == 0 {
		item = ""
	}
	gr := recipes.GateResult{Gate: gateID, Stage: stageOfPending, Status: verdict, By: "tg", Item: item}
	if err := recipes.AppendGateResult(m.Recipe, m.RunID, gr, time.Now()); err != nil {
		logDebug("[callback] gate %s: %v", gateID, err)
		return
	}
	emitPin(pins.Event{
		Pin: "in.run.event", Session: m.SID, Source: "telegram",
		Payload: map[string]any{
			"run": m.RunID, "recipe": m.Recipe, "kind": "gate",
			"gate": gateID, "status": verdict, "stage": gr.Stage, "item": item,
		},
	})
	//: полное решение снимает парковку; частичное (itemized)
	// оставляет прогон припаркованным до последнего пункта.
	freshResults, _ := recipes.ReadGateResults(m.Recipe, m.RunID)
	resolved := humanGateResolved(freshResults, gateID)
	if resolved {
		m = unparkRun(m, "gate "+verdict+" (tg)", time.Now())
	}
	// Подталкивание агента: ответ пришёл асинхронно, сессия могла уйти
	// дальше — inject вернёт её к протоколу (best-effort). Если сессии уже
	// нет, а решение полное — resume поднимет её.
	if m.SID != "" {
		subj := "гейт"
		if item != "" {
			subj = "пункт " + item
			if len(pendingItems) > 0 {
				done := recipes.ItemVerdicts(results, gateID)
				subj = fmt.Sprintf("пункт %s (%d/%d решено)", item, len(done), len(pendingItems))
			}
		}
		word := "принято"
		if verdict == recipes.GateFail {
			word = "отклонено"
		}
		if tmuxSessionExists(sessionName(m.SID)) {
			_ = injectSession(m.SID, fmt.Sprintf(
				"[%s гейта %s прогона %s: %s владельцем — продолжай по протоколу сценария; при отклонении доработай и снова закрой стадию `stage done %s`]",
				subj, gateID, m.RunID, word, gr.Stage))
		} else if resolved {
			if rerr := resumeRun(m, "gate "+verdict+" answered in telegram"); rerr != nil {
				logDebug("[callback] gate %s resume: %v", gateID, rerr)
			}
		}
	}
	if cb.Message != nil {
		mark := "✅ Принято"
		if verdict == recipes.GateFail {
			mark = "❌ Отклонено"
		}
		// С3: per-пунктный вердикт НЕ снимает клавиатуру —
		// остальные кнопки должны оставаться нажимаемыми; прогресс
		// дописывается в текст. Снятие — только когда всё решено.
		if item != "" && len(pendingItems) > 0 {
			fresh, _ := recipes.ReadGateResults(m.Recipe, m.RunID)
			done := recipes.ItemVerdicts(fresh, gateID)
			if len(done) < len(pendingItems) {
				// перевешиваем клавиатуру только с НЕрешёнными пунктами
				remaining := make([][2]string, 0, len(pendingItems))
				for n, label := range pendingItems {
					if _, voted := done[strconv.Itoa(n+1)]; voted {
						continue
					}
					remaining = append(remaining, [2]string{strconv.Itoa(n + 1), label})
				}
				editMessageKeepKeyboard(config, cb.Message.Chat.ID, cb.Message.MessageID,
					cb.Message.Text+fmt.Sprintf("\n\n— %s пункт %s (решено %d/%d)", mark, item, len(done), len(pendingItems)),
					gateItemButtons(m.RunID, gateID, remaining))
				fmt.Printf("[callback] Run gate %s/%s: item %s %s (%d/%d)\n", m.RunID, gateID, item, verdict, len(done), len(pendingItems))
				return
			}
			editMessageRemoveKeyboard(config, cb.Message.Chat.ID, cb.Message.MessageID,
				cb.Message.Text+fmt.Sprintf("\n\n— все пункты решены (%d/%d)", len(done), len(pendingItems)))
		} else {
			editMessageRemoveKeyboard(config, cb.Message.Chat.ID, cb.Message.MessageID,
				cb.Message.Text+"\n\n"+mark+" (гейт "+gateID+")")
		}
	}
	fmt.Printf("[callback] Run gate %s/%s: %s\n", m.RunID, gateID, verdict)
}

// handleSkipCallback — кнопка «skip»: маркер-файл для прерванного вопроса.
func handleSkipCallback(config *Config, cb *CallbackQuery) {
	sessionName := strings.TrimPrefix(cb.Data, "skip:")
	if _, err := answerSession(config, AnswerRequest{
		Session: sessionName, Skip: true, QuestionIndex: -1, OptionIndex: -1,
		Source: eventlog.SourceTelegram,
	}); err != nil {
		logDebug("[callback] skip %s: %v", sessionName, err)
		return
	}
	fmt.Printf("[callback] Skip requested for session %s\n", sessionName)

	// Edit message to show skip and remove buttons
	if cb.Message != nil {
		editMessageRemoveKeyboard(config, cb.Message.Chat.ID, cb.Message.MessageID, cb.Message.Text+"\n\n⏭ Skipped")
	}
}

// handleAskAnswerCallback — ответ на AskUserQuestion: пишется файлом в
// /tmp/godpack-answers-<session>/qN, hook-permission отдаёт его в правильном
// порядке (Part 2: не слать напрямую в tmux).
func handleAskAnswerCallback(config *Config, cb *CallbackQuery) {
	sessionName, questionIndex, _, optionIndex, ok := parseCallbackData(cb.Data)
	fmt.Printf("[callback] parseCallbackData: data=%q ok=%v session=%s q=%d opt=%d\n", cb.Data, ok, sessionName, questionIndex, optionIndex)
	if !ok {
		return
	}
	// === /: F-listener-guard ===
	// If AskUserQuestion already completed (PostToolUse wrote done-marker), don't write
	// the answer file — it would never be consumed and could be picked up by a stale hook.
	if askUserDoneMarkerExists(sessionName) {
		logDebug("[callback] AskUserQuestion already closed, ignoring q%d click (session=%s)", questionIndex, sessionName)
		answerCallbackQuery(config, cb.ID)
		if cb.Message != nil {
			editMessageRemoveKeyboard(config, cb.Message.Chat.ID, cb.Message.MessageID, "⏹ Вопрос уже закрыт")
		}
		return
	}
	// === Part 2: Don't send directly to tmux! ===
	// Ответ уходит через out.session.answer — hook-permission доставит его
	// в правильном порядке.
	res, err := answerSession(config, AnswerRequest{
		Session: sessionName, QuestionIndex: questionIndex, OptionIndex: optionIndex,
		Text: getOptionLabel(cb.Data), Source: eventlog.SourceTelegram,
	})
	if err != nil {
		logDebug("[callback] answer %s q%d: %v", sessionName, questionIndex, err)
		return
	}
	fmt.Printf("[callback] Saved answer q%d=%d to file %s\n", questionIndex, optionIndex, res.Path)

	// Edit message to show selection and remove buttons
	if cb.Message != nil {
		originalText := cb.Message.Text
		// Remove any previous selection marker
		if idx := strings.Index(originalText, "\n\n✓"); idx > 0 {
			originalText = originalText[:idx]
		}
		newText := fmt.Sprintf("%s\n\n✓ Selected: %s", originalText, getOptionLabel(cb.Data))
		editMessageRemoveKeyboard(config, cb.Message.Chat.ID, cb.Message.MessageID, newText)
	}
}

// Throttle аудита отказов входящим: не чаще одного события в
// минуту на ключ, иначе шумная группа раздувает общий _system.jsonl и
// держит его writer-lock на каждый чужой апдейт. Зеркало паттерна webui
// observer-deny (internal/webui/observer.go, denyAuditWindow) — общий
// хелпер ради двух мест не выносим. in-memory достаточно: рестарт
// listener'а просто обнуляет окно.
var (
	denyAuditTGMu   sync.Mutex
	denyAuditTGSeen = map[string]time.Time{}
	denyAuditTGNow  = time.Now // подменяется в тестах
)

const denyAuditTGWindow = time.Minute

// denyAuditTGThrottled — true, если событие по ключу уже писалось в
// текущем окне (подавленные события не пишутся — это и есть throttle).
func denyAuditTGThrottled(key string) bool {
	denyAuditTGMu.Lock()
	defer denyAuditTGMu.Unlock()
	if t, ok := denyAuditTGSeen[key]; ok && denyAuditTGNow().Sub(t) < denyAuditTGWindow {
		return true
	}
	denyAuditTGSeen[key] = denyAuditTGNow()
	return false
}

// auditObserverTelegram — персистентный аудит входящего из чата
// наблюдателя. Best-effort: сбой аудита не влияет на ответ.
// Throttle: одна запись в окно на (chatID, fromID).
func auditObserverTelegram(chatID, fromID int64) {
	if denyAuditTGThrottled(fmt.Sprintf("obs|%d|%d", chatID, fromID)) {
		return
	}
	lg, err := eventlog.Default()
	if err != nil {
		return
	}
	_, _ = lg.AppendAction(eventlog.SourceTelegram, eventlog.SystemSession, eventlog.ActionFields{
		Action:  fmt.Sprintf("observer-tg: chat=%d from=%d", chatID, fromID),
		OK:      false,
		Verdict: "deny",
		Actor:   eventlog.TGActor(chatID, fromID),
	})
}

// auditIncomingDeny — аудит отказа входящему от не-владельца (
// P1): вердикт deny, actor tg:<chat>:<from>, без текста сообщения.
// kind — "message" | "callback". Best-effort.
// Throttle: одна запись в окно на (chatID, fromID, kind).
func auditIncomingDeny(kind string, chatID, fromID int64) {
	if denyAuditTGThrottled(fmt.Sprintf("deny|%d|%d|%s", chatID, fromID, kind)) {
		return
	}
	lg, err := eventlog.Default()
	if err != nil {
		return
	}
	_, _ = lg.AppendAction(eventlog.SourceTelegram, eventlog.SystemSession, eventlog.ActionFields{
		Action:  "incoming-deny:" + kind,
		OK:      false,
		Verdict: "deny",
		Actor:   eventlog.TGActor(chatID, fromID),
	})
}

// handleTelegramMessage — вход для обычных сообщений. Возвращает снапшот
// конфига для принятия циклом (nil — не менять).
func handleTelegramMessage(config *Config, msg *TelegramMessage) *Config {
	//: чат наблюдателя — read-only: входящее игнорируем с
	// аудитом (проверка до owner-гейта: там писатель другой).
	if config.ObserverChatID != 0 && msg.Chat.ID == config.ObserverChatID {
		auditObserverTelegram(msg.Chat.ID, msg.From.ID)
		return nil
	}
	// Only accept from authorized user (: policy-гейт уже
	// прошёл; здесь defense-in-depth — owner или явный operator).
	if !tgUserIsOwner(config, msg.From.ID) && !tgUserIsOperator(config, msg.From.ID) {
		//: молчаливый отказ → аудит с субъектом, без текста.
		auditIncomingDeny("message", msg.Chat.ID, msg.From.ID)
		return nil
	}
	isOperator := !tgUserIsOwner(config, msg.From.ID)

	chatID := msg.Chat.ID
	threadID := msg.MessageThreadID
	isGroup := msg.Chat.Type == "supergroup"

	//: вложения — только owner (оператор не пишет в проекты).
	if isOperator && (len(msg.Photo) > 0 || msg.Document != nil) {
		auditIncomingDeny("attachment", chatID, msg.From.ID)
		return nil
	}

	// Handle photo messages
	if len(msg.Photo) > 0 && isGroup && threadID > 0 {
		return handlePhotoMessage(config, msg, chatID, threadID)
	}

	//: .json documents in private chat = automation import
	if msg.Document != nil && !isGroup {
		if handleScheduleDocument(config, chatID, msg.Document) {
			return nil
		}
	}

	// Handle document messages
	if msg.Document != nil && isGroup && threadID > 0 {
		return handleDocumentMessage(config, msg, chatID, threadID)
	}

	text := strings.TrimSpace(msg.Text)
	if text == "" {
		return nil
	}
	text = stripBotMention(text)

	//: текстовый fallback — reply на открытую карточку
	// ask-вопроса отвечает на него (каналы без кнопок / текст вместо
	// кнопок). Только owner: оператор отсечён выше (текстовые команды).
	if isGroup && tgUserIsOwner(config, msg.From.ID) && !strings.HasPrefix(text, "/") {
		if resolveAskTextFallback(config, msg, text) {
			return nil
		}
	}

	fmt.Printf("[%s] @%s: %s (threadID=%d, isGroup=%v)\n", msg.Chat.Type, msg.From.Username, text, threadID, isGroup)

	return handleTextMessage(config, msg, text, chatID, threadID, isGroup)
}

// handlePhotoMessage — фото в топике сессии: сохраняется в папку проекта.
func handlePhotoMessage(config *Config, msg *TelegramMessage, chatID, threadID int64) *Config {
	// Р3.1б: снапшот из store; перечитывание только при изменении.
	config = maybeRefreshConfig(config)
	sessionName := getSessionByTopic(config, threadID)
	if sessionName == "" {
		return config
	}
	tmuxName := "claude-" + sessionName
	if !tmuxSessionExists(tmuxName) {
		return config
	}
	if _, err := getProjectPathForSession(config, sessionName); err != nil {
		sendMessage(config, chatID, threadID, fmt.Sprintf("❌ Invalid session path: %v", err))
		return config
	}
	// Get largest photo (last in array)
	photo := msg.Photo[len(msg.Photo)-1]
	tmp, err := downloadTelegramFileToTemp(config, photo.FileID)
	if err != nil {
		sendMessage(config, chatID, threadID, fmt.Sprintf("❌ Download failed: %v", err))
		return config
	}
	defer os.RemoveAll(filepath.Dir(tmp))
	imgPath, err := attachSession(config, AttachRequest{
		Session: sessionName, Path: tmp, Kind: "image", Source: "telegram",
	})
	if err != nil {
		sendMessage(config, chatID, threadID, fmt.Sprintf("❌ Save failed: %v", err))
	} else {
		sendMessage(config, chatID, threadID, fmt.Sprintf("📷 Image saved:\n```\n%s\n```", imgPath))
	}
	return config
}

// handleDocumentMessage — файл в топике сессии: сохраняется в папку проекта.
func handleDocumentMessage(config *Config, msg *TelegramMessage, chatID, threadID int64) *Config {
	// Р3.1б: снапшот из store; перечитывание только при изменении.
	config = maybeRefreshConfig(config)
	sessionName := getSessionByTopic(config, threadID)
	if sessionName == "" {
		return config
	}
	tmuxName := "claude-" + sessionName
	if !tmuxSessionExists(tmuxName) {
		return config
	}
	if _, err := getProjectPathForSession(config, sessionName); err != nil {
		sendMessage(config, chatID, threadID, fmt.Sprintf("❌ Invalid session path: %v", err))
		return config
	}
	tmp, err := downloadTelegramFileToTemp(config, msg.Document.FileID)
	if err != nil {
		sendMessage(config, chatID, threadID, fmt.Sprintf("❌ Download failed: %v", err))
		return config
	}
	defer os.RemoveAll(filepath.Dir(tmp))
	destPath, err := attachSession(config, AttachRequest{
		Session: sessionName, Path: tmp, Name: msg.Document.FileName, Kind: "document", Source: "telegram",
	})
	if err != nil {
		sendMessage(config, chatID, threadID, fmt.Sprintf("❌ Save failed: %v", err))
	} else {
		sendMessage(config, chatID, threadID, fmt.Sprintf("📎 File saved:\n```\n%s\n```", destPath))
	}
	return config
}

// handleTextMessage — роутинг текста: schedule-диалоги → registry команд
// → auth → топик сессии → one-shot Claude в личке.
func handleTextMessage(config *Config, msg *TelegramMessage, text string, chatID, threadID int64, isGroup bool) *Config {
	//: оператору — только read-only команды из allowlist;
	// доставка текста в сессии, schedule-диалоги и one-shot Claude
	// (не-команды в личке) — привилегия owner.
	if !tgUserIsOwner(config, msg.From.ID) && !operatorCommandAllowed(text) {
		auditIncomingDeny("message", chatID, msg.From.ID)
		sendDenyPolite(config, chatID, threadID, msg.From.ID)
		return nil
	}

	//: pending two-step input for /schedule add|prompt (private chat)
	if trySchedulePendingMessage(config, chatID, threadID, isGroup, text) {
		return nil
	}

	// /cancel without a pending draft — fall through to normal routing
	if text == "/cancel" && cancelSchedulePending(chatID) {
		return nil
	}

	//: единый registry команд (Telegram + web UI).
	// Для известных команд старые inline-ветки ниже становятся
	// недостижимы и будут удалены после регресса.
	//: субъект — серверные id апдейта (chat/from), не текст.
	actor := eventlog.TGActor(chatID, msg.From.ID)
	if handled, freshCfg := dispatchTelegramAction(config, chatID, threadID, isGroup, text, actor); handled {
		return freshCfg
	}

	if authCodeWaiting() && !strings.HasPrefix(text, "/") {
		go handleAuthCode(config, chatID, threadID, text)
		return nil
	}

	// Check if message is in a topic (interactive session)
	if isGroup && threadID > 0 {
		// Р3.1б: снапшот из store; перечитывание только при изменении.
		config = maybeRefreshConfig(config)
		sessName := getSessionByTopic(config, threadID)
		if sessName == "" {
			sendMessage(config, chatID, threadID, "⚠️ No session linked to this topic. Use /new <name> to create one.")
			return config
		}
		//: единая доставка текста (Telegram и web UI).
		if _, err := deliverUserText(config, sessName, text, eventlog.SourceTelegram, func(reply string) {
			sendMessage(config, chatID, threadID, reply)
		}); err != nil {
			logDebug("deliverUserText telegram: %v", err)
		}
		return config
	}

	// Private chat: run one-shot Claude
	if !isGroup {
		go runPrivateClaude(config, msg, text, chatID)
	}
	return nil
}

// runPrivateClaude — one-shot запуск Claude в личном чате (не в топике).
// Выполняется в горутине; panic отдаётся в чат, а не роняет listener.
func runPrivateClaude(config *Config, msg *TelegramMessage, text string, chatID int64) {
	defer func() {
		if r := recover(); r != nil {
			sendMessage(config, chatID, 0, fmt.Sprintf("💥 Panic: %v", r))
		}
	}()

	sendMessage(config, chatID, 0, "🤖 Running Claude...")

	prompt := text
	if msg.ReplyToMessage != nil && msg.ReplyToMessage.Text != "" {
		origText := msg.ReplyToMessage.Text
		origWords := strings.Fields(origText)
		if len(origWords) > 0 {
			home, _ := os.UserHomeDir()
			// Sanitize to prevent path traversal attacks
			safeOrig := sanitizeFileName(origWords[0])
			if safeOrig == "" || safeOrig == "." || safeOrig == ".." {
				safeOrig = "."
			}
			potentialDir := filepath.Join(home, safeOrig)
			if info, err := os.Stat(potentialDir); err == nil && info.IsDir() {
				prompt = origWords[0] + " " + text
			}
		}
		prompt = fmt.Sprintf("Original message:\n%s\n\nReply:\n%s", origText, prompt)
	}

	output, err := runClaude(prompt)
	if err != nil {
		if strings.Contains(err.Error(), "context deadline exceeded") {
			output = fmt.Sprintf("⏱️ Timeout (10min)\n\n%s", output)
		} else {
			output = fmt.Sprintf("⚠️ %s\n\nExit: %v", output, err)
		}
	}
	sendMessage(config, chatID, 0, output)
}

// stripBotMention убирает упоминание бота из команды (/ping@botname → /ping).
func stripBotMention(text string) string {
	if !strings.HasPrefix(text, "/") {
		return text
	}
	if idx := strings.Index(text, "@"); idx != -1 {
		spaceIdx := strings.Index(text, " ")
		if spaceIdx == -1 || idx < spaceIdx {
			text = text[:idx] + text[strings.Index(text+" ", " "):]
		}
	}
	return strings.TrimSpace(text)
}
