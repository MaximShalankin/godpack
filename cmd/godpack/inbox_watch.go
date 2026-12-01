// inbox_watch.go — доставка уведомлений inbox-watcher'а.
//
// Политика (режимы, state, pending, prompt, lazy-сводка) живёт в
// internal/inbox. Здесь — только glue пакета main,
// который пакет импортировать не может: deliverUserText, sendNotify и
// appendSessionEvent; tmux-проверка сессии инъектится в Poll.

package main

import (
	"fmt"
	"strconv"
	"time"

	"github.com/MaximShalankin/godpack/internal/eventlog"
	"github.com/MaximShalankin/godpack/internal/inbox"
	"github.com/MaximShalankin/godpack/internal/pins"
	"github.com/MaximShalankin/godpack/internal/sessions"
)

// inboxWatcher — зависимости вотчера (Р2.5: вместо глобальных швов — поля
// структуры, собираемой при старте; тесты инъектируют напрямую).
type inboxWatcher struct {
	sessionRunning func(session string) bool
	deliver        inboxDeliverFunc
}

type inboxDeliverFunc func(*Config, string, string, eventlog.Source, func(string)) (DeliveryResult, error)

// newInboxWatcher — продовые зависимости: проверка tmux-сессии и
// deliverUserText.
func newInboxWatcher() *inboxWatcher {
	return &inboxWatcher{
		sessionRunning: func(session string) bool {
			return tmuxSessionExists(sessionName(session))
		},
		deliver: deliverUserText,
	}
}

// inboxPoll — тонкая обёртка: политика — в internal/inbox, проверка
// запущенности сессии — из this watcher.
func (w *inboxWatcher) inboxPoll(cfg *Config, state *inboxWatchState, now time.Time) ([]inboxNotice, bool) {
	return inbox.Poll(cfg, state, now, w.sessionRunning)
}

func (w *inboxWatcher) deliverInboxNotice(cfg *Config, notice inboxNotice, state *inboxWatchState, now time.Time) {
	ps := state.Projects[notice.Session]
	if ps == nil {
		return
	}
	info := cfg.Sessions[notice.Session]
	notify := func(msg string) {
		if info != nil && cfg.GroupID != 0 {
			//: адрес — через ChannelRef (для TG зеркалит
			// {GroupID, TopicID}; Thread "0" = сессия без топика — молчим,
			// как прежде при TopicID == 0).
			if ref, ok := sessions.RefFor(cfg, info, "telegram"); ok {
				chatID, _ := strconv.ParseInt(ref.Channel, 10, 64)
				threadID, _ := strconv.ParseInt(ref.Thread, 10, 64)
				if chatID == 0 {
					chatID = cfg.GroupID
				}
				if threadID != 0 {
					_ = sendNotify(cfg, chatID, threadID, msg)
				}
			}
		}
	}

	prompt := inboxPrompt(notice.Session, notice.Mode, notice.Files)
	res, err := w.deliver(cfg, notice.Session, prompt, eventlog.SourceSystem, notify)
	if err != nil {
		notify(fmt.Sprintf("❌ inbox %s: не удалось доставить — %v", notice.Session, err))
		logDebug("inbox notify %s: %v", notice.Session, err)
	}
	for _, f := range notice.Files {
		ps.Seen[f.Name] = true
	}
	ps.LastNotice = now.Unix()

	files := make([]string, 0, len(notice.Files))
	for _, f := range notice.Files {
		files = append(files, f.Name)
	}
	inboxPayload := map[string]any{
		"from":  "inbox",
		"kind":  string(notice.Mode),
		"files": files,
	}
	if len(files) > 0 {
		inboxPayload["path"] = files[0]
	}
	emitPin(pins.Event{Pin: "in.inbox.message", Session: notice.Session,
		Source: "inbox", Payload: inboxPayload})
	text := fmt.Sprintf("inbox notify (%s): %d", notice.Mode, len(notice.Files))
	if err != nil {
		text += " — failed: " + err.Error()
	}
	appendSessionEvent(notice.Session, eventlog.Event{
		Source: eventlog.SourceSystem,
		Type:   eventlog.TypeSystem,
		Role:   eventlog.RoleSystem,
		Text:   text,
		Meta: map[string]any{
			"kind":     "inbox_notify",
			"mode":     notice.Mode,
			"files":    files,
			"delivery": res.Kind,
			"started":  res.AutoStarted,
		},
	})
}

// startInboxWatcher запускается из listen(): поллинг зарегистрированных
// проектов, без новых Go-зависимостей (fsnotify не тянем).
func startInboxWatcher() {
	go inboxWatcherLoop()
}

func inboxWatcherLoop() {
	w := newInboxWatcher()
	state, _ := loadInboxWatchState()
	poll := func(now time.Time) {
		cfg := currentConfig() // Р3.1б: снапшот из store
		if cfg == nil {
			return
		}
		notices, changed := w.inboxPoll(cfg, state, now)
		for _, n := range notices {
			w.deliverInboxNotice(cfg, n, state, now)
			changed = true
		}
		if changed {
			if err := saveInboxWatchState(state); err != nil {
				logDebug("inbox state save: %v", err)
			}
		}
	}
	poll(time.Now())
	ticker := time.NewTicker(inboxPollInterval)
	defer ticker.Stop()
	for now := range ticker.C {
		poll(now)
	}
}
