package main

// (parent-фикс): пин колбэка обязан нести data кнопки —
// регресс, пойманный parent-ревью (i054 терял Text в
// tgCallbackToTransport; бит-в-бит с).

import (
	"testing"

	"github.com/MaximShalankin/godpack/internal/pins"
)

func TestCallbackPinKeepsData(t *testing.T) {
	reg := pins.NewRegistry()
	registerCorePins(reg)
	bus := pins.NewBus(reg, pins.DenyDangerous{}, nil)
	oldBus, oldActive := pinsBus, pinsBusActive
	pinsBus, pinsBusActive = bus, true
	t.Cleanup(func() { pinsBus, pinsBusActive = oldBus, oldActive })
	sub, _ := bus.SubscribeInternal("in.telegram.update", 16)

	var cb CallbackQuery
	cb.ID = "cb1"
	cb.From.ID = 42
	cb.Data = "sim-main:0:1"
	cb.Message = &TelegramMessage{}
	cb.Message.Chat.ID = -100
	cb.Message.Chat.Type = "supergroup"

	handleUpdate(&Config{ChatID: 42}, TelegramUpdateItem{CallbackQuery: &cb})

	evs, _ := sub.Poll()
	if len(evs) != 1 {
		t.Fatalf("пин колбэка: %d событий, want 1", len(evs))
	}
	pl, ok := evs[0].Payload.(map[string]any)
	if !ok {
		t.Fatalf("payload не map: %T", evs[0].Payload)
	}
	if got := pl["text"]; got != "sim-main:0:1" {
		t.Fatalf("пин колбэка потерял data: text=%v", got)
	}
	if _, has := pl["chat_id"]; has {
		t.Fatalf("у пина колбэка не должно быть chat_id (бит-в-бит)")
	}
}
