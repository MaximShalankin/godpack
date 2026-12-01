package main

// opencode_bridge.go — вайринг opencode-сессий в ядро (порция
// 8б): доставка текста через REST (prompt_async), менеджер SSE-мостов
// (ответы ассистента → event log + Telegram), adopt/спавн сервера проекта.
//
// Отличие от claude-пути: нет tmux-pane и хуков — сервер opencode на
// проект + сессия по API; наблюдаемость — из SSE (session.idle и т.п.).

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"github.com/MaximShalankin/godpack/internal/automation"
	"github.com/MaximShalankin/godpack/internal/eventlog"
	"github.com/MaximShalankin/godpack/internal/harness/opencode"
	"github.com/MaximShalankin/godpack/internal/pins"
)

// sessionHarness — нормализованное имя harness'а сессии ("" = claudecode).
func sessionHarness(info *SessionInfo) string {
	if info == nil || info.Harness == "" {
		return "claudecode"
	}
	return info.Harness
}

// --- доставка текста ---

// deliverToOpenCode — ветка deliverUserText для harness=opencode:
// adopt/спавн сервера → (лениво) create session → prompt_async.
// answering-маркеры AskUserQuestion здесь не участвуют (вопросы opencode
// — через его question API; не в MVP).
func deliverToOpenCode(config *Config, sessName string, info *SessionInfo, text string, source eventlog.Source, notify func(string)) (DeliveryResult, error) {
	var res DeliveryResult
	notifyf := func(format string, args ...any) {
		if notify != nil {
			notify(fmt.Sprintf(format, args...))
		}
	}
	if info.Path == "" {
		return res, fmt.Errorf("session %q: no path", sessName)
	}
	sess, err := ensureOpenCodeSession(sessName, info)
	if err != nil {
		notifyf("❌ opencode: %v", err)
		return res, err
	}
	appendSessionEvent(sessName, eventlog.Event{
		Source: source,
		Type:   eventlog.TypeUserMessage,
		Role:   eventlog.RoleUser,
		Text:   text,
	})
	automation.MarkBusy(sessName) // фида: working до session.idle
	if err := sess.Send(text); err != nil {
		automation.ClearBusy(sessName)
		notifyf("❌ opencode send: %v", err)
		return res, err
	}
	ensureOCBridge(sessName, info)
	return DeliveryResult{Kind: DeliverySent}, nil
}

// ensureOpenCodeSession — живой ServerSession для info: adopt по
// AgentPort → spawn → (лениво) create; свежие AgentPort/AgentSessionID
// персистятся в конфиг.
func ensureOpenCodeSession(sessName string, info *SessionInfo) (*opencode.ServerSession, error) {
	srv, err := opencode.EnsureServerAdopt(info.Path, info.AgentPort)
	if err != nil {
		return nil, err
	}
	port := 0
	fmt.Sscanf(srv.Port(), "%d", &port)
	sess := opencode.NewServerSession(info.Path, sessName, nil)
	if info.AgentSessionID != "" {
		// Сессия переживает рестарты (SQLite проекта) — используем ту же.
		sess.RestoreID(srv, info.AgentSessionID)
	} else {
		sess.SetServer(srv)
		if err := sess.Start(); err != nil {
			return nil, err
		}
	}
	if port != info.AgentPort || sess.SessionID() != info.AgentSessionID {
		newID, newPort := sess.SessionID(), port
		if err := withConfigUpdate(func(c *Config) error {
			i := c.Sessions[sessName]
			if i == nil {
				return nil
			}
			i.AgentSessionID, i.AgentPort = newID, newPort
			return nil
		}); err != nil {
			logDebug("opencode: persist %s: %v", sessName, err)
		}
		// info — снапшот вызывающего; актуализируем для моста.
		info.AgentSessionID, info.AgentPort = newID, newPort
	}
	return sess, nil
}

// --- SSE-мосты ---

var ocBridges = struct {
	sync.Mutex
	m map[string]ocBridge
}{m: map[string]ocBridge{}}

type ocBridge struct {
	port   int
	cancel context.CancelFunc
}

// ensureOCBridge — мост для opencode-сессии: идемпотентно; при смене
// порта (re-spawn сервера) мост перезапускается на новый.
func ensureOCBridge(name string, info *SessionInfo) {
	if sessionHarness(info) != "opencode" || info.AgentPort == 0 {
		return
	}
	ocBridges.Lock()
	if b, ok := ocBridges.m[name]; ok && b.port == info.AgentPort {
		ocBridges.Unlock()
		return
	}
	if b, ok := ocBridges.m[name]; ok {
		b.cancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	ocBridges.m[name] = ocBridge{port: info.AgentPort, cancel: cancel}
	ocBridges.Unlock()

	base := fmt.Sprintf("http://127.0.0.1:%d", info.AgentPort)
	sid := info.AgentSessionID

	// Дедуп-затравка: последний отправленный ответ из eventlog — рестарт
	// listener'а не должен пересылать старые ответы (ocLastSent — in-memory).
	if l, err := eventlog.Default(); err == nil {
		if res, err := l.Query(eventlog.Filter{
			Session: name,
			Types:   []eventlog.Type{eventlog.TypeAssistantMessage},
			Limit:   5,
		}); err == nil && len(res.Events) > 0 {
			ocLastSent.Lock()
			ocLastSent.m[name] = strings.TrimSpace(res.Events[len(res.Events)-1].Text)
			ocLastSent.Unlock()
		}
	}

	go opencode.RunBridge(ctx, base, sid, func(ev opencode.Event) {
		handleOCEvent(name, info, base, ev)
	})
	logDebug("opencode: bridge started for %s (port %d, session %s)", name, info.AgentPort, sid)

	// Сверка пропущенного: ответ мог прийти до поднятия моста (CLI-старт,
	// рестарт listener'а) — дедуп по eventlog отсекает уже отправленное.
	// ctx-гейт: отменённый мост (stopOCBridge) не доставляет.
	go func() {
		if ctx.Err() != nil {
			return
		}
		ocDeliverAnswerCtx(ctx, name, info, base)
	}()
}

// stopOCBridge — снять мост (сессия удалена/переведена на другой harness).
func stopOCBridge(name string) {
	ocBridges.Lock()
	if b, ok := ocBridges.m[name]; ok {
		b.cancel()
		delete(ocBridges.m, name)
	}
	ocBridges.Unlock()
}

// startOCBridges — мосты всех opencode-сессий из конфига (старт listener'а).
func startOCBridges(config *Config) {
	if config == nil {
		return
	}
	for name, info := range config.Sessions {
		if sessionHarness(info) == "opencode" && info.AgentPort != 0 {
			ensureOCBridge(name, info)
		}
	}
}

// ocLastSent — дедуп ответов: session.idle может дублироваться.
var ocLastSent = struct {
	sync.Mutex
	m map[string]string
}{m: map[string]string{}}

// handleOCEvent — маппинг SSE-событий opencode в ядро: фида (busy),
// ответы (idle → последний assistant → eventlog + Telegram), ошибки.
func handleOCEvent(name string, info *SessionInfo, base string, ev opencode.Event) {
	switch ev.Type {
	case "session.status":
		// {"sessionID":"…","status":{"type":"busy"|"idle"}}
		var p struct {
			Status struct {
				Type string `json:"type"`
			} `json:"status"`
		}
		if json.Unmarshal(ev.Properties, &p) == nil && p.Status.Type == "busy" {
			automation.MarkBusy(name)
			emitPin(pins.Event{Pin: "in.agent.event", Session: name, Harness: "opencode",
				Source: "opencode:session.status",
				Payload: map[string]any{"event": "turn_start",
					"origin": "native", "observation_method": "sse"}})
		}
	case "session.idle":
		automation.ClearBusy(name)
		emitPin(pins.Event{Pin: "in.agent.event", Session: name, Harness: "opencode",
			Source: "opencode:session.idle",
			Payload: map[string]any{"event": "turn_end",
				"origin": "native", "observation_method": "sse"}})
		ocDeliverAnswer(name, info, base)
	case "session.error":
		emitPin(pins.Event{Pin: "in.agent.event", Session: name, Harness: "opencode",
			Source: "opencode:session.error",
			Payload: map[string]any{"event": "error", "kind": "error",
				"origin": "native", "observation_method": "sse"}})
		appendSessionEvent(name, eventlog.Event{
			Source: eventlog.SourceSystem,
			Type:   eventlog.TypeSystem,
			Role:   eventlog.RoleSystem,
			Text:   "opencode session error",
			Meta:   map[string]any{"kind": "error", "harness": "opencode"},
		})
		notifyOCTopic(info, "❌ opencode: ошибка сессии")
	}
}

// ocDeliverAnswer — по session.idle: последний assistant-текст →
// event log (assistant_message) + уведомление в топик.
func ocDeliverAnswer(name string, info *SessionInfo, base string) {
	ocDeliverAnswerCtx(context.Background(), name, info, base)
}

// ocDeliverAnswerCtx — то же с ctx-гейтом (мост: отменённый не доставляет).
func ocDeliverAnswerCtx(ctx context.Context, name string, info *SessionInfo, base string) {
	text, _, err := opencode.NewClient(base).LastAssistantText(info.AgentSessionID)
	if err != nil {
		logDebug("opencode: last assistant %s: %v", name, err)
		return
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	ocLastSent.Lock()
	if ocLastSent.m[name] == text {
		ocLastSent.Unlock()
		return
	}
	ocLastSent.m[name] = text
	ocLastSent.Unlock()
	if ctx.Err() != nil {
		return
	}

	appendSessionEvent(name, eventlog.Event{
		Source: eventlog.SourceHook,
		Type:   eventlog.TypeAssistantMessage,
		Role:   eventlog.RoleAssistant,
		Text:   text,
		Meta:   map[string]any{"harness": "opencode", "final": true},
	})
	// Доставка ответа — первый реальный провод:
	// in.agent.event(answer) → out.notify.text. Вне listener'а (CLI-start)
	// шина не поднята — прежний прямой путь.
	if !pinsBusActive {
		notifyOCTopic(info, text)
		return
	}
	emitPin(pins.Event{
		Pin: "in.agent.event", Session: name, Harness: "opencode",
		Source: "opencode:answer",
		Payload: map[string]any{"event": "answer", "text": text,
			"origin": "native", "observation_method": "sse"},
	})
}

// notifyOCTopic — уведомление в топик сессии (через sendNotify →
// уважает cfg.Enabled; шов ocNotify тестируем).
var ocNotify = func(cfg *Config, info *SessionInfo, text string) {
	sendNotify(cfg, cfg.GroupID, info.TopicID, text)
}

func notifyOCTopic(info *SessionInfo, text string) {
	cfg := currentConfig()
	if cfg == nil || info == nil || info.TopicID == 0 {
		return
	}
	ocNotify(cfg, info, text)
}

// startDetachedOpenCode — detached-старт opencode-сессии (топик +
// scaffold + сервер + сессия + промпт), параллельно startDetached.
func startDetachedOpenCode(name string, workDir string, prompt string) error {
	config := currentConfig()
	if config == nil {
		return fmt.Errorf("failed to load config")
	}

	topicID, err := ensureTopicForSession(config, name)
	if err != nil {
		return fmt.Errorf("failed to create topic: %w", err)
	}
	ensureProjectScaffoldReason(workDir, prompt)

	info := &SessionInfo{TopicID: topicID, Path: workDir, Harness: "opencode"}
	sess, err := ensureOpenCodeSession(name, info)
	if err != nil {
		return fmt.Errorf("opencode start: %w", err)
	}

	if err := withConfigUpdate(func(c *Config) error {
		if c.Sessions == nil {
			c.Sessions = make(map[string]*SessionInfo)
		}
		c.Sessions[name] = info
		return nil
	}); err != nil {
		return fmt.Errorf("failed to save config: %w", err)
	}
	ensureOCBridge(name, info)

	if prompt != "" {
		appendSessionEvent(name, eventlog.Event{
			Source: eventlog.SourceSystem,
			Type:   eventlog.TypeUserMessage,
			Role:   eventlog.RoleUser,
			Text:   prompt,
			Meta:   map[string]any{"kind": "initial_prompt"},
		})
		automation.MarkBusy(name)
		if err := sess.Send(prompt); err != nil {
			return fmt.Errorf("failed to send prompt: %w", err)
		}
	}
	fmt.Printf("Session '%s' started (opencode, %s) with topic %d\n", name, sess.BaseURL(), topicID)
	return nil
}
