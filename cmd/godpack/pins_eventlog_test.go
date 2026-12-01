package main

// pins_eventlog_test.go — Ф2 срез 4: appendSessionEvent идёт через
// out.event.append[eventlog]; поля события переживают конверт.

import (
	"errors"
	"testing"
	"time"

	"github.com/MaximShalankin/godpack/internal/eventlog"
	"github.com/MaximShalankin/godpack/internal/pins"
)

func activateEventLogTestBus(t *testing.T) {
	t.Helper()
	reg := pins.NewRegistry()
	registerCorePins(reg)
	bus := pins.NewBus(reg, pins.DenyDangerous{}, nil)
	if err := bus.RegisterProvider("out.event.append", "eventlog", eventlogAppendProvider); err != nil {
		t.Fatalf("provider event.append: %v", err)
	}
	oldBus, oldActive := pinsBus, pinsBusActive
	pinsBus = bus
	pinsBusActive = true
	t.Cleanup(func() { pinsBus, pinsBusActive = oldBus, oldActive })
}

func TestAppendSessionEventRoutesThroughPin(t *testing.T) {
	activateEventLogTestBus(t)

	ts := time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)
	var got eventlog.Event
	old := eventlogAppend
	eventlogAppend = func(session string, ev eventlog.Event) (eventlog.Event, error) {
		got = ev
		got.Session = session
		return eventlog.Event{Seq: 7, TS: ts,
			Type: ev.Type, Source: ev.Source, Role: ev.Role, Text: ev.Text, Meta: ev.Meta}, nil
	}
	t.Cleanup(func() { eventlogAppend = old })

	appendSessionEvent("proj", eventlog.Event{
		Source: eventlog.SourceHook,
		Type:   eventlog.TypeToolStarted,
		Role:   eventlog.RoleAssistant,
		Text:   "событие",
		Meta:   map[string]any{"tool": "Bash"},
		TS:     ts,
	})

	if got.Session != "proj" || got.Source != eventlog.SourceHook ||
		got.Type != eventlog.TypeToolStarted || got.Role != eventlog.RoleAssistant ||
		got.Text != "событие" || got.Meta["tool"] != "Bash" {
		t.Fatalf("event = %+v", got)
	}
	if !got.TS.Equal(ts) {
		t.Fatalf("ts = %v, want %v", got.TS, ts)
	}
}

func TestAppendSessionEventProviderErrorIsLogged(t *testing.T) {
	activateEventLogTestBus(t)
	old := eventlogAppend
	eventlogAppend = func(string, eventlog.Event) (eventlog.Event, error) {
		return eventlog.Event{}, errors.New("disk full")
	}
	t.Cleanup(func() { eventlogAppend = old })

	// Ошибка не паникует и не меняет сигнатуру адаптера.
	appendSessionEvent("proj", eventlog.Event{Type: eventlog.TypeSystem})
}
