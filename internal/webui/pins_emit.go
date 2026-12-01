package webui

// pins_emit.go — наблюдение действий web UI в in.web.action (
// Ф1). Это именно наблюдение: действие уже выполняет вызвавший код; пин
// не должен создавать второго исполнителя.

import "github.com/MaximShalankin/godpack/internal/pins"

func emitWebPin(action, session string, extra map[string]any) {
	if PinsBus == nil {
		return
	}
	bus := PinsBus()
	if bus == nil {
		return
	}
	payload := map[string]any{"action": action}
	if session != "" {
		payload["session"] = session
	}
	for k, v := range extra {
		payload[k] = v
	}
	_, _ = bus.Emit(pins.Event{
		Pin:     "in.web.action",
		Session: session,
		Source:  "web",
		Payload: payload,
	})
}
