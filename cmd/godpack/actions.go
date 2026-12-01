package main

// Общий слой действий над сессией (; расширяется в 049).
//
// Telegram и web UI не должны иметь две реализации отправки. Сейчас здесь
// ровно два действия — доставка текста и Stop (Escape); остальные команды
// переедут сюда в.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/MaximShalankin/godpack/internal/actions"
	"github.com/MaximShalankin/godpack/internal/automation"
	"github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/eventlog"
	"github.com/MaximShalankin/godpack/internal/harness/opencode"
	"github.com/MaximShalankin/godpack/internal/paths"
	"github.com/MaximShalankin/godpack/internal/tmuxx"
)

const (
	DeliverySent        = actions.DeliverySent
	DeliveryStarted     = actions.DeliveryStarted
	DeliveryAnswerSaved = actions.DeliveryAnswerSaved
)

// deliverUserTextImpl — реализация доставки текста в сессию:
// answering-mode → автостарт → sendToTmux. notify (может быть nil) получает
// те же пользовательские сообщения, что раньше отправляла Telegram-ветка.
// Потребители ходят через адаптер deliverUserText (pins_session.go).
func deliverUserTextImpl(config *Config, sessName, text string, source eventlog.Source, notify func(string)) (DeliveryResult, error) {
	var res DeliveryResult
	if config == nil {
		return res, fmt.Errorf("no config")
	}
	if sessName == "" || text == "" {
		return res, fmt.Errorf("empty session or text")
	}
	info := config.Sessions[sessName]
	if info == nil {
		return res, fmt.Errorf("session %q not found", sessName)
	}
	// Гвард ДО generic/opencode-веток (review P1.3).
	if err := containerHarnessError(info); err != nil {
		return res, err
	}
	notifyf := func(format string, args ...any) {
		if notify != nil {
			notify(fmt.Sprintf(format, args...))
		}
	}

	// порция 8б: opencode-сессии — без tmux/answering-маркеров,
	// доставка через REST (prompt_async), ответы — по SSE-мосту.
	if sessionHarness(info) == "opencode" {
		return deliverToOpenCode(config, sessName, info, text, source, notify)
	}

	// AskUserQuestion: текст — это ответ, а не новый prompt.
	answeringMarker := paths.RunFileFor(sessName, "godpack-answering-"+sessName)
	if _, err := os.Stat(answeringMarker); err == nil {
		if isAnsweringMarkerStale(answeringMarker) {
			cleanupStaleAnsweringMarker(sessName)
		} else {
			// Ответ на вопрос пишется через out.session.answer: единый
			// протокол qN-файлов для Telegram, web и текстового ответа.
			ans, err := answerSession(config, AnswerRequest{
				Session: sessName, QuestionIndex: -1, OptionIndex: -1,
				Text: text, Source: source,
			})
			if err != nil {
				return res, err
			}
			notifyf("✅ Answer %d saved", ans.QuestionIndex+1)
			return DeliveryResult{Kind: DeliveryAnswerSaved, QuestionIndex: ans.QuestionIndex}, nil
		}
	}

	tmuxName := sessionName(sessName)
	started := false
	if !tmuxSessionExists(tmuxName) {
		//: delete в процессе (маркер файловый — виден
		// и CLI delete, и listener'у) — автостарт запрещён, иначе deliver
		// пересоздаёт только что удалённую сессию/контейнер.
		if isSessionDeleting(sessName) {
			err := fmt.Errorf("session %q is being deleted, autostart refused", sessName)
			notifyf("⏳ %v", err)
			return res, err
		}
		workDir := info.Path
		if workDir == "" {
			var err error
			workDir, err = resolveProjectPathValidated(config, sessName)
			if err != nil {
				notifyf("❌ Session has no valid path: %v", err)
				return res, err
			}
		}
		if _, err := os.Stat(workDir); os.IsNotExist(err) {
			os.MkdirAll(workDir, 0755)
		}
		ensureProjectScaffold(workDir)
		// Generic-сессию нельзя автостартовать через `godpack run`:
		// это запустило бы Claude вместо профиля из harness.generic.
		if sessionHarness(info) == "generic" {
			if err := startDetachedGeneric(sessName, workDir, "", info.Backend); err != nil {
				notifyf("❌ Failed to start generic session: %v", err)
				return res, err
			}
		} else if err := startClaudePane(config, sessName, workDir, tmuxName, false); err != nil {
			notifyf("❌ Failed to start session: %v", err)
			return res, err
		}
		started = true
		appendSessionEvent(sessName, eventlog.Event{
			Source: eventlog.SourceSystem,
			Type:   eventlog.TypeSystem,
			Role:   eventlog.RoleSystem,
			Text:   "session auto-started",
			Meta:   map[string]any{"kind": "auto_start", "source": string(source)},
		})
		notifyf("🚀 Session '%s' auto-started", sessName)
		time.Sleep(3 * time.Second) // Wait for Claude to fully start
	}

	if err := markPendingUserSource(sessName, text, source); err != nil {
		logDebug("eventlog: mark %s source: %v", source, err)
	}
	if err := sendToTmux(tmuxName, text); err != nil {
		clearPendingUserSource(sessName)
		notifyf("❌ Failed to send: %v", err)
		return res, err
	}
	kind := DeliverySent
	if started {
		kind = DeliveryStarted
	}
	return DeliveryResult{Kind: kind, AutoStarted: started}, nil
}

// injectSessionImpl — «сырой» ввод текста в живую сессию: без автостарта,
// answering-режима и pending-source (automation inject).
// Потребители ходят через адаптер injectSession (pins_session.go) с
// mode=inject. Отсутствие сессии и занятость — ошибка вызывающему:
// automation сама решает, спавнить ли сессию (if_missing=spawn).
func injectSessionImpl(sessName, text string) error {
	if sessName == "" || text == "" {
		return fmt.Errorf("empty session or text")
	}
	tmuxName := sessionName(sessName)
	if !tmuxSessionExists(tmuxName) {
		return fmt.Errorf("session %q does not exist", sessName)
	}
	if isClaudeBusy(sessName) {
		return fmt.Errorf("session became busy between tick and execution")
	}
	return sendToTmux(tmuxName, text)
}

// stopSessionImpl отправляет Escape в tmux (аналог Telegram /esc); для
// opencode-сессий — abort текущего хода через REST (8б).
// Потребители ходят через адаптер stopSession (pins_session.go).
func stopSessionImpl(sessName string, source eventlog.Source) error {
	if sessName == "" {
		return fmt.Errorf("empty session")
	}
	if cfg := currentConfig(); cfg != nil {
		if info := cfg.Sessions[sessName]; sessionHarness(info) == "opencode" {
			if info.AgentPort == 0 || info.AgentSessionID == "" {
				return fmt.Errorf("opencode session '%s' not started", sessName)
			}
			base := fmt.Sprintf("http://127.0.0.1:%d", info.AgentPort)
			if err := opencode.NewClient(base).Abort(info.AgentSessionID); err != nil {
				return fmt.Errorf("opencode abort: %w", err)
			}
			automation.ClearBusy(sessName)
			appendSessionEvent(sessName, eventlog.Event{
				Source: source,
				Type:   eventlog.TypeSystem,
				Role:   eventlog.RoleSystem,
				Text:   "stop (abort)",
				Meta:   map[string]any{"kind": "stop", "source": string(source), "harness": "opencode"},
			})
			return nil
		}
	}
	tmuxName := sessionName(sessName)
	if !tmuxSessionExists(tmuxName) {
		return fmt.Errorf("tmux session '%s' not found", tmuxName)
	}
	if err := exec.Command(tmuxx.Bin(), "send-keys", "-t", tmuxName, "Escape").Run(); err != nil {
		return fmt.Errorf("send Escape: %w", err)
	}
	appendSessionEvent(sessName, eventlog.Event{
		Source: source,
		Type:   eventlog.TypeSystem,
		Role:   eventlog.RoleSystem,
		Text:   "stop (Esc)",
		Meta:   map[string]any{"kind": "stop", "source": string(source)},
	})
	return nil
}

// --- Shared action layer (/P1) ---

// Р4.2: типы и реестр переехали в godpack/internal/actions (пакет-фича
// должен уметь регистрировать команду, не импортируя main). Здесь —
// алиасы, чтобы существующие обработчики не менялись.
type (
	ActionIO       = actions.IO
	ActionContext  = actions.Context
	ActionHandler  = actions.Handler
	ActionSpec     = actions.Spec
	DeliveryResult = actions.DeliveryResult
)

// Швы к пакетному ядру: разбор/диспетчеризация/audit —
// в internal/actions, имена в main сохранены для существующих вызовов.
var (
	DispatchAction     = actions.Dispatch
	DispatchActionName = actions.DispatchName
	parseSlashCommand  = actions.ParseSlashCommand
	logAction          = actions.LogAction
	logActionActor     = actions.LogActionActor
)

// RegisterAction — core-вайринг в пакетный реестр (shim над
// actions.Register; пакеты-фичи зовут actions.Register напрямую).
func RegisterAction(name, description string, h ActionHandler) {
	actions.Register(name, description, h)
}

// RegisteredActions — снапшот реестра (shim над actions.List).
func RegisteredActions() []ActionSpec { return actions.List() }

// actionKnown — зарегистрирована ли команда (проверки «это наша команда?»
// в telegram/web-диспетчерах).
func actionKnown(name string) bool { return actions.Known(name) }

// tmuxSessionFor — tmux-часть контекста, оставшаяся в main (шов Р4.2:
// пакет actions tmux не знает).
func tmuxSessionFor(c *ActionContext) (string, error) {
	if c == nil || c.Session == "" {
		return "", c.Errorf("❌ No session in this topic.")
	}
	name := sessionName(c.Session)
	if !tmuxSessionExists(name) {
		return "", c.Errorf("❌ Session is not running.")
	}
	return name, nil
}

func init() {
	// Р4.1: вайринг ядровых команд. auth регистрирует себя сам в
	// auth_actions.go — та же конвенция для будущих фич (Р4.2).
	RegisterAction("esc", "Send Escape key to tmux session", actionEsc)
	RegisterAction("enter", "Send Enter key to tmux session", actionEnter)
	RegisterAction("last", "Resend last assistant message", actionLast)
	RegisterAction("backend", "Show or switch LLM backend: /backend [name|default]", actionBackend)
	RegisterAction("new", "Create/restart session: /new <name>", actionNew)
	RegisterAction("compact", "Compact conversation to reduce context", actionCompact)
	RegisterAction("context", "Show context window usage stats", actionContext)
	RegisterAction("screen", "Показать текущий экран tmux-сессии", actionScreen)
	RegisterAction("diff", "Показать git diff сессии/экземпляра: /diff [--stat|--full] [session]", actionDiff)
	RegisterAction("stats", "Show system stats (RAM, disk, etc)", actionStats)
	RegisterAction("toggle", "Enable/disable bot messages", actionToggle)
	RegisterAction("interp", "LLM-интерпретация сообщений: /interp on|off", actionInterp)
	RegisterAction("inbox", "Политика inbox: /inbox off|lazy|force|queue", actionInbox)
	RegisterAction("schedule", "Автоматики по расписанию: список, запуск, добавление", actionSchedule)
	RegisterAction("tokens", "Учёт токенов: /tokens [today|7d|30d|all]", actionTokens)
	RegisterAction("photo", "Send image: /photo <path> [caption]", actionPhoto)
	RegisterAction("file", "Send file: /file <path> [caption]", actionFile)
	RegisterAction("audio_medium", "Summarize + TTS: medium detailed voice of last reply", actionAudioMedium)
	RegisterAction("audio_short", "Summarize + TTS: concise voice of last reply", actionAudioShort)
	// /help и /pwd регистрирует сам internal/actions (init пакета).
}

// actionHelp — /help (обработчик живёт в internal/actions; обёртка нужна
// main-тестам, которые зовут его напрямую).
func actionHelp(ctx *ActionContext, args string) error { return actions.Help(ctx, args) }

func actionEsc(ctx *ActionContext, _ string) error {
	if err := stopSession(ctx.Session, ctx.Source); err != nil {
		return ctx.Errorf("❌ %v", err)
	}
	ctx.Infof("⎋ Escape sent")
	return nil
}

func actionEnter(ctx *ActionContext, _ string) error {
	tmuxName, err := tmuxSessionFor(ctx)
	if err != nil {
		return err
	}
	if err := exec.Command(tmuxx.Bin(), "send-keys", "-t", tmuxName, "C-m").Run(); err != nil {
		return ctx.Errorf("❌ Failed to send Enter: %v", err)
	}
	appendSessionEvent(ctx.Session, eventlog.Event{
		Source: ctx.Source,
		Type:   eventlog.TypeSystem,
		Role:   eventlog.RoleSystem,
		Text:   "enter",
		Meta:   map[string]any{"kind": "enter", "source": string(ctx.Source)},
	})
	ctx.Infof("↵ Enter sent")
	return nil
}

func actionLast(ctx *ActionContext, _ string) error {
	info := getSessionInfo(ctx.Config, ctx.Session)
	if info == nil || info.Path == "" {
		return ctx.Errorf("❌ No path saved for this session.")
	}
	transcriptPath := transcriptPathForSession(ctx.Session, info)
	if transcriptPath == "" {
		return ctx.Errorf("❌ No transcript found.")
	}
	// requireLastEntryText=true — это Stop-hook путь (не отправлять tool-only
	// запись). Для /last нужен последний *текст* ответа, даже если агент уже
	// ушёл в следующий tool_use/thinking (частая ситуация: /last во время
	// активного хода раньше падал с «No assistant message found»).
	lastMessage := getLastAssistantMessage(transcriptPath, false)
	if lastMessage == "" {
		if cached, ok := readLastAssistant(ctx.Session); ok && cached.Text != "" {
			lastMessage = cached.Text
		}
	}
	if lastMessage == "" {
		return ctx.Errorf("❌ No assistant message found in transcript.")
	}
	ctx.Infof("📨 %s (resend)\n\n%s", ctx.Session, lastMessage)
	return nil
}

func actionBackend(ctx *ActionContext, args string) error {
	if ctx.Session == "" {
		return ctx.Errorf("❌ No session mapped to this topic. Use /new <name> to create one.")
	}
	info := ctx.Config.Sessions[ctx.Session]
	if info == nil {
		return ctx.Errorf("❌ Session %q has no SessionInfo", ctx.Session)
	}
	if args == "" {
		ctx.Infof("%s", formatBackendStatus(ctx.Config, ctx.Session))
		return nil
	}
	if args == "default" || args == "auto" {
		if info.Backend == "" {
			ctx.Infof("ℹ️ Session '%s' already uses default backend.\n\n%s",
				ctx.Session, formatBackendStatus(ctx.Config, ctx.Session))
			return nil
		}
		info.Backend = ""
		if err := saveConfig(ctx.Config); err != nil {
			return ctx.Errorf("❌ Failed to save config: %v", err)
		}
		ctx.Infof("🔌 Backend cleared for '%s'.\n\n%s",
			ctx.Session, formatBackendStatus(ctx.Config, ctx.Session))
		requestLiveConfigReload()
		return actionRestart(ctx)
	}
	if !config.BackendKnown(ctx.Config, args) {
		return ctx.Errorf("❌ Unknown backend %q.\n\n%s", args, formatBackendStatus(ctx.Config, ctx.Session))
	}
	info.Backend = args
	if err := saveConfig(ctx.Config); err != nil {
		return ctx.Errorf("❌ Failed to save config: %v", err)
	}
	ctx.Infof("🔌 Backend set to '%s' for '%s'.\n\n%s",
		args, ctx.Session, formatBackendStatus(ctx.Config, ctx.Session))
	requestLiveConfigReload()
	return actionRestart(ctx)
}

func actionRestart(ctx *ActionContext) error {
	if err := restartSessionCore(ctx.Config, ctx.Session); err != nil {
		return ctx.Errorf("%v", err)
	}
	ctx.Infof("🚀 Session '%s' restarted", ctx.Session)
	return nil
}

// newSessionRequest — структурированный запрос создания сессии.
// Telegram /new по-прежнему использует строковый sugar (`docker:`, `oc:`,
// `gen:`); web UI передаёт JSON.
type newSessionRequest struct {
	Name        string `json:"name"`
	Path        string `json:"path,omitempty"`
	Backend     string `json:"backend,omitempty"`
	Harness     string `json:"harness,omitempty"`
	CreateTopic *bool  `json:"create_topic,omitempty"`
	Docker      bool   `json:"docker,omitempty"`
	fromWeb     bool
}

// parseNewSessionRequest разбирает либо JSON (web), либо строковый sugar
// (Telegram /new <name>).
func parseNewSessionRequest(args string) (newSessionRequest, error) {
	trimmed := strings.TrimSpace(args)
	if strings.HasPrefix(trimmed, "{") {
		var req newSessionRequest
		if err := json.Unmarshal([]byte(trimmed), &req); err != nil {
			return req, fmt.Errorf("invalid request JSON: %w", err)
		}
		req.fromWeb = true
		return req, nil
	}
	rest, dockerMode, harnessName := parseNewArgs(args)
	return newSessionRequest{
		Name:    rest,
		Harness: harnessName,
		Docker:  dockerMode,
	}, nil
}

func actionNew(ctx *ActionContext, args string) error {
	if args == "" {
		if ctx.Session == "" {
			return ctx.Errorf("❌ No session mapped to this topic. Use /new <name> to create one.")
		}
		return actionRestart(ctx)
	}
	req, err := parseNewSessionRequest(args)
	if err != nil {
		return ctx.Errorf("❌ %v", err)
	}
	return actionNewFromRequest(ctx, req)
}

func actionNewFromRequest(ctx *ActionContext, req newSessionRequest) error {
	name := strings.TrimSpace(req.Name)
	if name == "" {
		return ctx.Errorf("❌ Имя сессии не задано.")
	}
	harnessName := strings.TrimSpace(req.Harness)
	if harnessName == "" {
		harnessName = "claudecode"
	}
	switch harnessName {
	case "claudecode", "opencode", "generic":
	default:
		return ctx.Errorf("❌ Неизвестный harness '%s' (claudecode/opencode/generic).", harnessName)
	}
	if req.Docker && harnessName == "opencode" {
		return ctx.Errorf("❌ opencode в контейнере не поддерживается (P3: claudecode/generic).")
	}
	if req.Docker {
		// Docker недоступен → ошибка ДО создания топика/сессии.
		if err := containerAvailableFn(); err != nil {
			return ctx.Errorf("❌ Docker недоступен: %v", err)
		}
	}

	shortName := shortNameOf(name)
	if sessionExists(ctx.Config, shortName) {
		if req.fromWeb {
			return ctx.Errorf("❌ Сессия '%s' уже существует.", shortName)
		}
		ctx.Infof("⚠️ Session '%s' already exists. Use /new without args in that topic to restart.", shortName)
		return nil
	}

	if req.Backend != "" && req.Backend != ctx.Config.DefaultBackend {
		if !config.BackendKnown(ctx.Config, req.Backend) {
			return ctx.Errorf("❌ Неизвестный backend '%s'.", req.Backend)
		}
	}

	// Топик: Telegram /new всегда создаёт его; web может отказаться
	// (create_topic=false). Generic/opencode без топика пока не умеют —
	// им нужен ensureTopicForSession.
	createTopic := true
	if req.CreateTopic != nil {
		createTopic = *req.CreateTopic
	}
	if harnessName != "claudecode" && !createTopic {
		return ctx.Errorf("❌ %s-harness требует Telegram-топик; включите создание топика.", harnessName)
	}
	topicID := int64(0)
	if createTopic {
		tid, err := createForumTopic(ctx.Config, shortName)
		if err != nil {
			// Web + claudecode: сессия может жить без топика (web UI —
			// первый класс). Остальные случаи — как раньше, ошибка.
			if req.fromWeb && harnessName == "claudecode" {
				ctx.Infof("⚠️ Telegram-топик не создан: %v", err)
			} else {
				return ctx.Errorf("❌ Failed to create topic: %v", err)
			}
		} else {
			topicID = tid
		}
	}

	workPath := name
	if strings.TrimSpace(req.Path) != "" {
		workPath = req.Path
	}
	workDir, err := resolveProjectPathValidated(ctx.Config, workPath)
	if err != nil {
		return ctx.Errorf("❌ Invalid session name: %v", err)
	}
	newInfo := &SessionInfo{TopicID: topicID, Path: workDir, Harness: harnessName}
	if req.Backend != "" {
		newInfo.Backend = req.Backend
	}
	if req.Docker {
		newInfo.Container = newContainerRef()
	}
	ctx.Config.Sessions[shortName] = newInfo
	if err := saveConfig(ctx.Config); err != nil {
		return ctx.Errorf("❌ Failed to save config: %v", err)
	}
	requestLiveConfigReload()
	if _, err := os.Stat(workDir); os.IsNotExist(err) {
		os.MkdirAll(workDir, 0755)
	}
	ensureProjectScaffold(workDir)

	notify := func(format string, args ...any) {
		if topicID != 0 {
			ctx.InfoToTopicf(topicID, format, args...)
			return
		}
		ctx.Infof(format, args...)
	}

	if harnessName == "opencode" {
		info := ctx.Config.Sessions[shortName]
		if _, err := ensureOpenCodeSession(shortName, info); err != nil {
			notify("❌ opencode не стартовал: %v", err)
			return err
		}
		ensureOCBridge(shortName, info)
		notify("🚀 Session '%s' started (opencode, server-режим)!\n\nSend messages here to interact.", shortName)
		return nil
	}
	if harnessName == "generic" {
		if err := startDetachedGeneric(shortName, workDir, "", newInfo.Backend); err != nil {
			notify("❌ generic CLI не стартовал: %v", err)
			return err
		}
		notify("🚀 Session '%s' started (generic CLI)!\n\nSend messages here; /screen shows the current pane.", shortName)
		return nil
	}

	if err := startClaudePane(ctx.Config, shortName, workDir, sessionName(shortName), false); err != nil {
		notify("❌ Failed to start tmux: %v", err)
		return err
	}
	time.Sleep(500 * time.Millisecond)
	if tmuxSessionExists(sessionName(shortName)) {
		notify("🚀 Session '%s' started!\n\nSend messages here to interact with Claude.", shortName)
	} else {
		notify("⚠️ Session '%s' created but died immediately. Check if ~/bin/godpack works.", shortName)
	}
	return nil
}

func actionStats(ctx *ActionContext, _ string) error {
	ctx.Infof("%s", getSystemStats())
	return nil
}

func actionCompact(ctx *ActionContext, _ string) error {
	tmuxName, err := tmuxSessionFor(ctx)
	if err != nil {
		return err
	}
	if err := sendToTmux(tmuxName, "/compact"); err != nil {
		return ctx.Errorf("❌ Failed to send /compact: %v", err)
	}
	id := ctx.IO.StartProgress("🔄 Compacting conversation...")
	go monitorCompactingIO(tmuxName, ctx.IO, id)
	return nil
}

func actionContext(ctx *ActionContext, _ string) error {
	tmuxName, err := tmuxSessionFor(ctx)
	if err != nil {
		return err
	}
	info := getSessionInfo(ctx.Config, ctx.Session)
	if info == nil {
		return ctx.Errorf("❌ No session info.")
	}
	transcriptPath := transcriptPathForSession(ctx.Session, info)
	if transcriptPath == "" {
		return ctx.Errorf("❌ Cannot locate session transcript.")
	}
	var offset int64
	if st, err := os.Stat(transcriptPath); err == nil {
		offset = st.Size()
	}
	since := time.Now().Add(-2 * time.Second)
	if err := sendToTmux(tmuxName, "/context"); err != nil {
		return ctx.Errorf("❌ Failed to send /context: %v", err)
	}
	id := ctx.IO.StartProgress("⏳ Запрашиваю контекст…")
	go monitorContextIO(transcriptPath, offset, since, ctx.IO, id)
	return nil
}

func monitorCompactingIO(tmuxName string, out ActionIO, id string) {
	defer func() { recover() }()
	timeout := time.After(5 * time.Minute)
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	lastPromptCount := 0
	if outBytes, err := exec.Command(tmuxx.Bin(), "capture-pane", "-t", tmuxName, "-p").Output(); err == nil {
		lastPromptCount = strings.Count(string(outBytes), "❯")
	}
	for {
		select {
		case <-timeout:
			out.UpdateProgress(id, "⚠️ Compacting is taking too long...", true)
			return
		case <-ticker.C:
			outBytes, err := exec.Command(tmuxx.Bin(), "capture-pane", "-t", tmuxName, "-p").Output()
			if err != nil {
				continue
			}
			content := string(outBytes)
			promptCount := strings.Count(content, "❯")
			if strings.Contains(content, "Compacted") || strings.Contains(content, "compacted") ||
				(promptCount > lastPromptCount && promptCount > 0) {
				time.Sleep(time.Second)
				out.UpdateProgress(id, "✅ Conversation compacted", true)
				return
			}
		}
	}
}

func monitorContextIO(transcriptPath string, offset int64, since time.Time, out ActionIO, id string) {
	defer func() { recover() }()
	timeout := time.After(5 * time.Minute)
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	var buf []byte
	for {
		select {
		case <-timeout:
			out.UpdateProgress(id, "⚠️ /context не дождался вывода за 5 минут.", true)
			return
		case <-ticker.C:
			data, newOffset := readTranscriptTailFrom(transcriptPath, offset)
			offset = newOffset
			if len(data) == 0 {
				continue
			}
			buf = append(buf, data...)
			if len(buf) > 512*1024 {
				buf = buf[len(buf)-512*1024:]
			}
			if ctxOut, ok := findContextInBuf(buf, since); ok {
				summary, parsed := formatContextSummary(ctxOut)
				if !parsed {
					summary = "```\n" + ctxOut + "\n```"
				}
				out.UpdateProgress(id, summary, true)
				return
			}
		}
	}
}

// restartSessionCore — общий рестарт без Telegram-сообщений; сообщения
// отправляет ActionIO или telegram-обёртка restartSession.
func restartSessionCore(config *Config, sess string) error {
	info := config.Sessions[sess]
	if info == nil {
		return fmt.Errorf("❌ Session %q not found in config", sess)
	}
	// Гвард ДО kill/generic/opencode-веток (review P1.3): restart
	// container+иной harness не должен поднять host-процесс.
	if err := containerHarnessError(info); err != nil {
		return err
	}
	if sessionHarness(info) == "claudecode" {
		if err := proxyEnsureSession(config, sess); err != nil {
			return fmt.Errorf("backend proxy: %w", err)
		}
	}
	tmuxName := sessionName(sess)
	if tmuxSessionExists(tmuxName) {
		if err := killTmuxSessionAndWait(tmuxName, 10*time.Second); err != nil {
			fmt.Printf("[godpack] %v; proceeding with recreate anyway\n", err)
		}
		//: процесс в контейнере переживает tmux kill.
		stopContainerForTmux(tmuxName, config)
	}
	os.RemoveAll(paths.RunFileFor(sess, "godpack-answers-"+sess))
	os.Remove(paths.RunFileFor(sess, "godpack-answering-"+sess))
	os.Remove(paths.RunFileFor(sess, "godpack-answer-order-"+sess+".txt"))
	os.Remove(paths.RunFileFor(sess, "godpack-skip-"+sess))
	os.Remove(getPendingFilePath(sess))

	workDir := info.Path
	if workDir == "" {
		var err error
		workDir, err = resolveProjectPathValidated(config, sess)
		if err != nil {
			return fmt.Errorf("❌ Invalid session path: %v", err)
		}
	}
	if _, err := os.Stat(workDir); os.IsNotExist(err) {
		os.MkdirAll(workDir, 0755)
	}
	ensureProjectScaffold(workDir)
	// Перезапуск не должен менять harness: generic остаётся generic,
	// opencode — server-режимом.
	switch sessionHarness(info) {
	case "generic":
		return startDetachedGeneric(sess, workDir, "", info.Backend)
	case "opencode":
		return startDetachedOpenCode(sess, workDir, "")
	}
	if err := startClaudePane(config, sess, workDir, tmuxName, false); err != nil {
		return fmt.Errorf("❌ Failed to start: %v", err)
	}
	time.Sleep(500 * time.Millisecond)
	if !tmuxSessionExists(tmuxName) {
		return fmt.Errorf("⚠️ Session died immediately")
	}
	return nil
}

func actionToggle(ctx *ActionContext, _ string) error {
	cfg := ctx.Config
	if cfg == nil {
		return ctx.Errorf("❌ No config")
	}
	cfg.Enabled = !cfg.Enabled
	if err := saveConfig(cfg); err != nil {
		return ctx.Errorf("❌ Failed to save config: %v", err)
	}
	if ctx.LiveConfig != nil {
		*ctx.LiveConfig = *cfg
	}
	// Р3.1в: воркеры сами читают store; флага достаточно.
	requestLiveConfigReload()
	if cfg.Enabled {
		ctx.Infof("✅ Bot включен - сообщения будут отправляться")
	} else {
		ctx.Infof("⏸️ Bot выключен - сообщения НЕ отправляются")
	}
	return nil
}

func actionInterp(ctx *ActionContext, args string) error {
	cfg := ctx.Config
	if cfg == nil {
		return ctx.Errorf("❌ No config")
	}
	arg := strings.ToLower(strings.TrimSpace(args))
	if arg == "" {
		state := "⏸️ выключена"
		if cfg.Interpreter.Enabled {
			state = "✅ включена"
		}
		ctx.Infof("💭 LLM-интерпретация: %s (модель %s)\nУправление: /interp on | off",
			state, effectiveInterpreterConfig(cfg).Model)
		return nil
	}
	if arg != "on" && arg != "off" {
		return ctx.Errorf("Usage: /interp on | off")
	}
	cfg.Interpreter.Enabled = arg == "on"
	if err := saveConfig(cfg); err != nil {
		return ctx.Errorf("❌ Failed to save config: %v", err)
	}
	if ctx.LiveConfig != nil {
		ctx.LiveConfig.Interpreter = cfg.Interpreter
	}
	// Р3.1в: воркеры сами читают store; флага достаточно.
	requestLiveConfigReload()
	if arg == "on" {
		ctx.Infof("💭 LLM-интерпретация включена")
		go interpWarmupOnce(cfg)
	} else {
		ctx.Infof("💭 LLM-интерпретация выключена — сообщения без заметок")
	}
	return nil
}

func actionInbox(ctx *ActionContext, args string) error {
	cfg := ctx.Config
	if cfg == nil {
		return ctx.Errorf("❌ No config")
	}
	if ctx.Session == "" {
		return ctx.Errorf("❌ /inbox работает в топике сессии. Открой тему проекта и повтори.")
	}
	info := getSessionInfo(cfg, ctx.Session)
	if info == nil {
		return ctx.Errorf("❌ Сессия %q не найдена в реестре.", ctx.Session)
	}

	mode := strings.ToLower(strings.TrimSpace(args))
	if mode == "" || mode == "status" {
		line := inboxSummaryLine(info.Path)
		if line == "" {
			line = "📬 inbox: пусто"
		}
		ctx.Infof("📬 Inbox policy: %s\n%s\nрежимы: off | lazy | force | queue",
			effectiveInboxMode(info), line)
		return nil
	}
	if !validInboxMode(mode) {
		return ctx.Errorf("Usage: /inbox off | lazy | force | queue")
	}

	info.InboxMode = mode
	if err := saveConfig(cfg); err != nil {
		return ctx.Errorf("❌ Failed to save config: %v", err)
	}
	if ctx.LiveConfig != nil {
		*ctx.LiveConfig = *cfg
	}
	requestLiveConfigReload()

	hint := ""
	if mode == InboxModeForce || mode == InboxModeQueue {
		hint = "\nСуществующие непрочитанные не будут разбужены — они останутся в сводке; режим действует на новые сообщения."
	}
	ctx.Infof("📬 Inbox policy → %s%s", mode, hint)
	return nil
}

func scheduleActionButtons(name string, idx int, enabled, admin bool) [][]actions.Button {
	src := scheduleCardKeyboard(name, idx, enabled, admin)
	out := make([][]actions.Button, 0, len(src))
	for _, row := range src {
		line := make([]actions.Button, 0, len(row))
		for _, b := range row {
			line = append(line, actions.Button{Text: b.Text, Data: b.CallbackData})
		}
		out = append(out, line)
	}
	return out
}

func scheduleDeleteButtons(name string, idx int) [][]actions.Button {
	return [][]actions.Button{{
		{Text: "✅ Да, удалить", Data: scheduleCallback("delc", name, idx)},
		{Text: "Отмена", Data: scheduleCallback("delk", name, idx)},
	}}
}

func actionSchedule(ctx *ActionContext, args string) error {
	args = strings.TrimSpace(args)
	access := scheduleAccessForContext(ctx)
	if args == "help" {
		ctx.Infof("%s", scheduleUsage())
		return nil
	}
	if args == "" {
		cfg := ctx.Config
		if cfg == nil {
			return ctx.Errorf("❌ No config")
		}
		visible := make([]int, 0, len(cfg.Automations))
		for i, a := range cfg.Automations {
			if access.visible(a) {
				visible = append(visible, i)
			}
		}
		if len(visible) == 0 {
			switch {
			case access.Admin:
				ctx.Infof("📋 Автоматик пока нет.\n\nДобавить первую — /schedule add (JSON следующим сообщением, только в личке).\nВсе команды: /schedule help")
			case access.Project != "":
				ctx.Infof("📋 У проекта «%s» автоматик нет.\nЛичные и чужие проектные ритуалы — в личке.", access.Project)
			default:
				ctx.Infof("📋 Автоматики смотрятся в топике проекта или в личке.")
			}
			return nil
		}
		ctx.Infof("📋 Автоматики (%d):", len(visible))
		st := loadAutomationState()
		now := time.Now()
		for _, i := range visible {
			a := cfg.Automations[i]
			ctx.Keyboardf(formatAutomationCard(cfg, a, st[a.Name], now),
				scheduleActionButtons(a.Name, i, a.Enabled, access.Admin))
		}
		return nil
	}
	fields := strings.Fields(args)
	switch fields[0] {
	case "run":
		if len(fields) < 2 {
			return ctx.Errorf("Usage: /schedule run <name>")
		}
		name := fields[1]
		a := findAutomation(ctx.Config, name)
		if a == nil {
			return ctx.Errorf("❌ Автоматика %q не найдена", name)
		}
		if !access.visible(*a) {
			return ctx.Errorf("%v", scheduleScopeError(*a))
		}
		refreshAutomationSnapshot()
		automationRunAsync(name)
		ctx.Infof("▶️ «%s» запущена вне расписания", name)
		return nil
	case "on", "off":
		if len(fields) < 2 {
			return ctx.Errorf("Usage: /schedule on|off <name>")
		}
		on := fields[0] == "on"
		name := fields[1]
		if a := findAutomation(ctx.Config, name); a == nil {
			return ctx.Errorf("❌ Автоматика %q не найдена", name)
		} else if !access.visible(*a) {
			return ctx.Errorf("%v", scheduleScopeError(*a))
		}
		err := withConfigUpdate(func(c *Config) error {
			a := findAutomation(c, name)
			if a == nil {
				return fmt.Errorf("автоматика %q не найдена", name)
			}
			a.Enabled = on
			return nil
		})
		if err != nil {
			return ctx.Errorf("❌ %v", err)
		}
		refreshAutomationSnapshot()
		ctx.Infof("⏰ %s: %s", name, map[bool]string{true: "включена", false: "выключена"}[on])
		return nil
	case "del":
		if !access.manage() {
			return ctx.Errorf("🔒 Удаление автоматик — только в личке")
		}
		if len(fields) < 2 {
			return ctx.Errorf("Usage: /schedule del <name>")
		}
		name := fields[1]
		// Web UI уже спросил подтверждение (window.confirm), поэтому
		// удаляем сразу: у webActionIO нет inline-кнопок, и старый путь
		// с Keyboardf оставлял карточку висеть без удаления.
		if ctx.Source == eventlog.SourceUI {
			err := withConfigUpdate(func(c *Config) error {
				for i := range c.Automations {
					if c.Automations[i].Name == name {
						c.Automations = append(c.Automations[:i], c.Automations[i+1:]...)
						return nil
					}
				}
				return fmt.Errorf("автоматика %q не найдена", name)
			})
			if err != nil {
				return ctx.Errorf("❌ %v", err)
			}
			refreshAutomationSnapshot()
			ctx.Infof("🗑 Автоматика «%s» удалена", name)
			return nil
		}
		for i := range ctx.Config.Automations {
			if ctx.Config.Automations[i].Name == name {
				a := ctx.Config.Automations[i]
				ctx.Keyboardf(fmt.Sprintf("🗑 Удалить автоматику «%s» (%s → %s %s)?",
					a.Name, formatAutomationSchedule(a), a.Action.Type, a.Action.Session),
					scheduleDeleteButtons(a.Name, i))
				return nil
			}
		}
		return ctx.Errorf("❌ Автоматика %q не найдена", name)
	case "add":
		if !access.manage() {
			return ctx.Errorf("🔒 Создание автоматик — только в личке")
		}
		raw := strings.TrimSpace(strings.TrimPrefix(args, "add"))
		if raw == "" {
			setSchedulePending(ctx.ChatID, &schedulePending{kind: pendingAddJSON})
			ctx.Infof(`✏️ Отправьте JSON автоматики следующим сообщением. Шаблон:

{
  "name": "morning",
  "scope": "project",
  "project": "morning-ritual",
  "trigger": {"type": "time", "at": "09:00"},
  "action": {
    "type": "spawn",
    "session": "morning-ritual",
    "workdir": "~/Desktop/morning-ritual",
    "prompt": "Собери git-логи за сутки и доложи итог"
  }
}

scope: "project" — ритуал проекта (виден только в его топике), "personal" — только личка.
project можно не указывать, если заполнен action.session.
Описание всех полей: /schedule help · Отмена: /cancel`)
			return nil
		}
		added, problems, fatal := importAutomationsJSON(ctx.Config, []byte(raw))
		if fatal != nil {
			return ctx.Errorf("❌ %v", fatal)
		}
		if len(problems) > 0 {
			return ctx.Errorf("❌ Валидация не прошла:\n%s", strings.Join(problems, "\n"))
		}
		refreshAutomationSnapshot()
		ctx.Infof("✅ Сохранено: %s", strings.Join(added, ", "))
		return nil
	case "edit":
		if !access.manage() {
			return ctx.Errorf("🔒 Редактирование — только в личке")
		}
		if len(fields) < 4 {
			return ctx.Errorf("Usage: /schedule edit <name> <field> <value>")
		}
		name, field := fields[1], fields[2]
		value := strings.Join(fields[3:], " ")
		err := withConfigUpdate(func(c *Config) error {
			return scheduleEditAutomation(c, name, field, value)
		})
		if err != nil {
			return ctx.Errorf("❌ %v", err)
		}
		refreshAutomationSnapshot()
		ctx.Infof("✅ «%s»: %s = %s", name, field, value)
		return nil
	case "prompt":
		if !access.manage() {
			return ctx.Errorf("🔒 Редактирование — только в личке")
		}
		if len(fields) < 2 {
			return ctx.Errorf("Usage: /schedule prompt <name>")
		}
		name := fields[1]
		if findAutomation(ctx.Config, name) == nil {
			return ctx.Errorf("❌ Автоматика %q не найдена", name)
		}
		promptText := strings.TrimSpace(strings.TrimPrefix(args, "prompt "+name))
		if promptText == "" {
			setSchedulePending(ctx.ChatID, &schedulePending{kind: pendingReplacePrompt, name: name})
			ctx.Infof("✏️ Отправьте новый промпт для «%s» следующим сообщением. /cancel — отмена.", name)
			return nil
		}
		err := withConfigUpdate(func(c *Config) error {
			a := findAutomation(c, name)
			if a == nil {
				return fmt.Errorf("автоматика %q не найдена", name)
			}
			a.Action.Prompt = promptText
			return nil
		})
		if err != nil {
			return ctx.Errorf("❌ %v", err)
		}
		refreshAutomationSnapshot()
		ctx.Infof("✅ «%s»: prompt обновлён", name)
		return nil
	default:
		return ctx.Errorf("Usage: /schedule [run|on|off|del|add|edit|prompt] …")
	}
}

func actionPhoto(ctx *ActionContext, args string) error {
	fields := strings.Fields(args)
	if len(fields) == 0 {
		return ctx.Errorf("Usage: /photo <path> [caption]")
	}
	path := expandPath(fields[0])
	caption := strings.Join(fields[1:], " ")
	if err := isValidImage(path); err != nil {
		return ctx.Errorf("❌ %v", err)
	}
	if err := ctx.IO.Attachment("photo", path, caption); err != nil {
		return ctx.Errorf("❌ Failed to send photo: %v", err)
	}
	return nil
}

func actionFile(ctx *ActionContext, args string) error {
	fields := strings.Fields(args)
	if len(fields) == 0 {
		return ctx.Errorf("Usage: /file <path> [caption]")
	}
	path := expandPath(fields[0])
	caption := strings.Join(fields[1:], " ")
	info, err := os.Stat(path)
	if err != nil {
		return ctx.Errorf("❌ File error: %v", err)
	}
	if info.Size() > 50*1024*1024 {
		return ctx.Errorf("❌ File too large (max 50MB)")
	}
	if err := ctx.IO.Attachment("file", path, caption); err != nil {
		return ctx.Errorf("❌ Failed to send file: %v", err)
	}
	return nil
}

func actionAudioMedium(ctx *ActionContext, _ string) error { return startAudioAction(ctx, "medium") }
func actionAudioShort(ctx *ActionContext, _ string) error  { return startAudioAction(ctx, "short") }

func startAudioAction(ctx *ActionContext, style string) error {
	info := getSessionInfo(ctx.Config, ctx.Session)
	if info == nil || info.Path == "" {
		return ctx.Errorf("❌ No path saved for this session.")
	}
	transcriptPath := transcriptPathForSession(ctx.Session, info)
	if transcriptPath == "" {
		return ctx.Errorf("❌ No transcript found.")
	}
	lastMessage := getLastAssistantMessage(transcriptPath, true)
	if lastMessage == "" {
		return ctx.Errorf("❌ No assistant message found in transcript.")
	}
	if len(lastMessage) > 20000 {
		return ctx.Errorf("❌ Message too long for TTS (%d chars, max 20000).", len(lastMessage))
	}
	tts := resolveTTSPaths(ctx.Config)
	if _, err := os.Stat(tts.python); err != nil {
		return ctx.Errorf("❌ TTS not available: venv python not found at %s. Setup — docs/tts.md (или tts.dir в ~/.godpack.json).", tts.python)
	}
	if _, err := os.Stat(tts.script); err != nil {
		return ctx.Errorf("❌ TTS not available: script not found at %s. Setup — docs/tts.md.", tts.script)
	}
	if _, err := os.Stat(tts.ref); err != nil {
		return ctx.Errorf("❌ TTS not available: reference voice not found at %s. Setup — docs/tts.md.", tts.ref)
	}
	if _, err := os.Stat(ollamaPath); err != nil {
		return ctx.Errorf("❌ Ollama not found at %s.", ollamaPath)
	}
	id := ctx.IO.StartProgress("🔊 Summarizing + generating audio...")
	go generateAudioJob(ctx, style, id, lastMessage, tts)
	return nil
}

func generateAudioJob(ctx *ActionContext, style, id, textContent string, tts ttsPaths) {
	defer func() {
		if r := recover(); r != nil {
			ctx.IO.UpdateProgress(id, fmt.Sprintf("❌ TTS panic: %v", r), true)
		}
	}()
	prompt := "Ты наблюдаешь за работой разработчика. Опиши от третьего лица, что он сделал и к чему пришёл — живо и неформально, как будто рассказываешь коллеге за кофе. Говори «он» (он посмотрел, он решил, он исправил). Не используй markdown, списки и форматирование. Просто текст абзацем.\n\n"
	if style == "medium" {
		prompt = "Ты наблюдаешь за работой разработчика. Подробно опиши от третьего лица, что он сделал, какие решения принял, какие проблемы решил и к каким выводам пришёл. Рассказывай обстоятельно, но без лишних деталей — средний уровень сжатия. Говори «он» (он посмотрел, он решил, он исправил). Не используй markdown, списки и форматирование. Просто текст, 2-3 абзаца.\n\n"
	}
	summary, err := callOllama(prompt + textContent)
	if err != nil {
		ctx.IO.UpdateProgress(id, fmt.Sprintf("❌ Ollama error: %v", err), true)
		return
	}
	tmpTxt := fmt.Sprintf("/tmp/godpack-tts-%d.txt", time.Now().UnixNano())
	tmpWav := fmt.Sprintf("/tmp/godpack-tts-%d.wav", time.Now().UnixNano())
	tmpOgg := fmt.Sprintf("/tmp/godpack-tts-%d.ogg", time.Now().UnixNano())
	defer func() {
		os.Remove(tmpTxt)
		os.Remove(tmpWav)
		os.Remove(tmpOgg)
	}()
	if err := os.WriteFile(tmpTxt, []byte(summary), 0644); err != nil {
		ctx.IO.UpdateProgress(id, fmt.Sprintf("❌ TTS error: %v", err), true)
		return
	}
	tctx, cancel := context.WithTimeout(context.Background(), 40*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(tctx, tts.python, tts.script,
		"--input", tmpTxt,
		"--output", tmpWav,
		"--ref", tts.ref,
		"--max_tokens", "7200",
	)
	cmd.Env = append(os.Environ(), "PATH="+os.Getenv("PATH")+":/opt/homebrew/bin")
	output, err := cmd.CombinedOutput()
	if err != nil {
		if tctx.Err() == context.DeadlineExceeded {
			ctx.IO.UpdateProgress(id, "❌ TTS timeout (>40 min). Text may be too long.", true)
		} else {
			ctx.IO.UpdateProgress(id, fmt.Sprintf("❌ TTS error: %v\n%s", err, string(output)), true)
		}
		return
	}
	if ffmpegPath == "" {
		ctx.IO.UpdateProgress(id, "❌ ffmpeg not found, cannot convert audio.", true)
		return
	}
	ffCmd := exec.Command(ffmpegPath, "-y", "-i", tmpWav, "-c:a", "libopus", "-b:a", "48k", tmpOgg)
	if output, err := ffCmd.CombinedOutput(); err != nil {
		ctx.IO.UpdateProgress(id, fmt.Sprintf("❌ ffmpeg error: %v\n%s", err, string(output)), true)
		return
	}
	if err := ctx.IO.Attachment("voice", tmpOgg, ""); err != nil {
		ctx.IO.UpdateProgress(id, fmt.Sprintf("❌ Failed to send voice: %v", err), true)
		return
	}
	ctx.IO.UpdateProgress(id, "🔊 Аудио готово", true)
}

// logAction — audit-лог действий (S3): живёт в internal/actions,
// имя сохранено шимом выше.
