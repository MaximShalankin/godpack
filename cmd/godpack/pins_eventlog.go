package main

// pins_eventlog.go — out.event.append: провайдер durable-записи журнала
// и адаптер appendSessionEvent (срез 4).

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/MaximShalankin/godpack/internal/eventlog"
	"github.com/MaximShalankin/godpack/internal/pins"
)

const eventAppendTimeout = 30 * time.Second

// eventlogAppend — шов реализации (тесты подменяют, диск не нужен).
var eventlogAppend = appendSessionEventImpl

// pinsAppendEvent — вызов out.event.append из listener'а. Ошибки не
// фатальны: журнал — наблюдаемость, а не критический путь.
func pinsAppendEvent(session string, ev eventlog.Event) {
	payload := map[string]any{
		"session": session,
		"source":  string(ev.Source),
		"type":    string(ev.Type),
		"role":    string(ev.Role),
		"text":    ev.Text,
	}
	if ev.FP != "" {
		payload["fp"] = ev.FP
	}
	if len(ev.Meta) > 0 {
		payload["meta"] = ev.Meta
	}
	if !ev.TS.IsZero() {
		payload["ts"] = ev.TS.Format(time.RFC3339Nano)
	}
	ctx, cancel := context.WithTimeout(context.Background(), eventAppendTimeout)
	defer cancel()
	res, err := pinsBus.Call(ctx, pins.Call{
		Pin:     "out.event.append",
		Target:  "eventlog",
		Caller:  pins.Principal{Kind: pins.PrincipalOwner, ID: "core"},
		Payload: payload,
	})
	if err != nil {
		logDebug("eventlog: pin append %s: %v", session, err)
		return
	}
	if !res.OK {
		logDebug("eventlog: pin append %s: %s", session, res.Error)
	}
}

// eventlogAppendProvider — провайдер out.event.append[eventlog].
func eventlogAppendProvider(_ context.Context, c pins.Call) (pins.ProviderResult, error) {
	payload := c.PayloadMap()
	session, _ := payload["session"].(string)
	typ, _ := payload["type"].(string)
	if session == "" || typ == "" {
		return pins.ProviderResult{}, fmt.Errorf("%w: нужны session и type", pins.ErrBadRequest)
	}
	ev := eventlog.Event{
		Source: eventlog.Source(pinString(payload["source"])),
		Type:   eventlog.Type(typ),
		Role:   eventlog.Role(pinString(payload["role"])),
		Text:   pinString(payload["text"]),
		FP:     pinString(payload["fp"]),
	}
	if m, ok := payload["meta"].(map[string]any); ok {
		ev.Meta = m
	}
	if ts, _ := payload["ts"].(string); strings.TrimSpace(ts) != "" {
		if t, err := time.Parse(time.RFC3339Nano, ts); err == nil {
			ev.TS = t
		}
	}
	saved, err := eventlogAppend(session, ev)
	if err != nil {
		return pins.ProviderResult{OK: false, Error: err.Error()}, err
	}
	return pins.ProviderResult{OK: true, Detail: map[string]any{
		"seq": saved.Seq,
		"ts":  saved.TS.Format(time.RFC3339Nano),
	}}, nil
}
