package main

// pins_actions.go — провайдер out.session.action:
// команды godpack из общего реестра действий через пин.
//
// IO действия не отправляет сообщения сам: он собирает их в detail
// результата (messages/errors/attachments/progress). Telegram/web-каналы
// при необходимости сами решают, что доставить; пин — единый вызов.

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/MaximShalankin/godpack/internal/actions"
	"github.com/MaximShalankin/godpack/internal/eventlog"
	"github.com/MaximShalankin/godpack/internal/pins"
)

const sessionActionTimeout = 120 * time.Second

type pinActionIO struct {
	mu          sync.Mutex
	messages    []string
	errors      []string
	attachments []map[string]any
	progress    map[string]string
	keyboards   []map[string]any
}

func newPinActionIO() *pinActionIO {
	return &pinActionIO{progress: map[string]string{}}
}

func (io *pinActionIO) Info(text string) {
	io.mu.Lock()
	defer io.mu.Unlock()
	io.messages = append(io.messages, text)
}

func (io *pinActionIO) InfoToTopic(topicID int64, text string) {
	io.mu.Lock()
	defer io.mu.Unlock()
	io.messages = append(io.messages, fmt.Sprintf("[topic %d] %s", topicID, text))
}

func (io *pinActionIO) Error(text string) {
	io.mu.Lock()
	defer io.mu.Unlock()
	io.errors = append(io.errors, text)
}

func (io *pinActionIO) StartProgress(text string) string {
	io.mu.Lock()
	defer io.mu.Unlock()
	id := fmt.Sprintf("p%d", len(io.progress)+1)
	io.progress[id] = text
	return id
}

func (io *pinActionIO) UpdateProgress(id, text string, done bool) {
	io.mu.Lock()
	defer io.mu.Unlock()
	if done {
		delete(io.progress, id)
		return
	}
	io.progress[id] = text
}

func (io *pinActionIO) Keyboard(text string, buttons [][]actions.Button) {
	io.mu.Lock()
	defer io.mu.Unlock()
	io.keyboards = append(io.keyboards, map[string]any{
		"text": text, "buttons": buttons,
	})
}

func (io *pinActionIO) Attachment(kind, path, caption string) error {
	io.mu.Lock()
	defer io.mu.Unlock()
	io.attachments = append(io.attachments, map[string]any{
		"kind": kind, "path": path, "caption": caption,
	})
	return nil
}

func (io *pinActionIO) detail(name string) map[string]any {
	io.mu.Lock()
	defer io.mu.Unlock()
	out := map[string]any{
		"name":        name,
		"messages":    append([]string{}, io.messages...),
		"attachments": append([]map[string]any{}, io.attachments...),
	}
	if len(io.errors) > 0 {
		out["errors"] = append([]string(nil), io.errors...)
	}
	if len(io.progress) > 0 {
		prog := make(map[string]string, len(io.progress))
		for k, v := range io.progress {
			prog[k] = v
		}
		out["progress"] = prog
	}
	if len(io.keyboards) > 0 {
		out["keyboards"] = append([]map[string]any(nil), io.keyboards...)
	}
	return out
}

func sessionActionProvider(_ context.Context, c pins.Call) (pins.ProviderResult, error) {
	cfg := pinsLiveConfig()
	if cfg == nil {
		return pins.ProviderResult{}, fmt.Errorf("config недоступен")
	}
	payload := c.PayloadMap()
	name := pinString(payload["name"])
	if name == "" {
		return pins.ProviderResult{}, fmt.Errorf("%w: нужен name", pins.ErrBadRequest)
	}
	session := pinString(payload["session"])
	if session == "" {
		session = c.Session
	}
	// session может быть пустым: /help, /schedule, /auth — сессионless.
	// Действия, которым сессия нужна, сами вернут понятную ошибку.
	if !actions.Known(name) {
		return pins.ProviderResult{OK: false, Error: "unknown action: " + name},
			fmt.Errorf("%w: unknown action %q", pins.ErrBadRequest, name)
	}
	io := newPinActionIO()
	actx := &actions.Context{
		Config: cfg, LiveConfig: cfg, Session: session,
		Source: eventlog.SourceUI, ChatID: cfg.ChatID, IO: io,
	}
	if info := cfg.Sessions[session]; info != nil {
		actx.ThreadID = info.TopicID
	}
	ok, err := actions.DispatchName(actx, name, pinString(payload["args"]))
	if !ok {
		return pins.ProviderResult{OK: false, Error: "unknown action: " + name},
			fmt.Errorf("%w: unknown action %q", pins.ErrBadRequest, name)
	}
	if err != nil {
		return pins.ProviderResult{OK: false, Error: err.Error(), Detail: io.detail(name)}, err
	}
	return pins.ProviderResult{OK: true, Detail: io.detail(name)}, nil
}
