package main

//: адресация out.notify.* — числовой TG-путь не меняется,
// аддитивные строковые channel/thread_ref резолвятся; нечисловой
// строковый адрес у telegram-провайдера — ErrUnsupported.

import (
	"errors"
	"testing"

	"github.com/MaximShalankin/godpack/internal/pins"
)

func TestResolveNotifyTargetNumericParity(t *testing.T) {
	cfg := &Config{Enabled: true, GroupID: -100, Sessions: map[string]*SessionInfo{
		"proj": {TopicID: 42},
	}}
	chat, thread, err := resolveNotifyTarget(cfg, pins.Call{
		Payload: map[string]any{"text": "x", "session": "proj"},
	})
	if err != nil || chat != -100 || thread != 42 {
		t.Fatalf("got %d/%d/%v, want -100/42/nil", chat, thread, err)
	}

	// Явные числовые поля приоритетнее сессии — как раньше.
	chat, thread, err = resolveNotifyTarget(cfg, pins.Call{
		Payload: map[string]any{"session": "proj", "chat_id": -200, "thread_id": 7},
	})
	if err != nil || chat != -200 || thread != 7 {
		t.Fatalf("explicit numeric: got %d/%d/%v, want -200/7/nil", chat, thread, err)
	}

	// Без сессии — общий чат конфига, thread 0.
	chat, thread, err = resolveNotifyTarget(cfg, pins.Call{
		Payload: map[string]any{"text": "x"},
	})
	if err != nil || chat != -100 || thread != 0 {
		t.Fatalf("no session: got %d/%d/%v, want -100/0/nil", chat, thread, err)
	}
}

func TestResolveNotifyTargetChannelRefStrings(t *testing.T) {
	cfg := &Config{Enabled: true, GroupID: -100, Sessions: map[string]*SessionInfo{
		"proj": {TopicID: 42},
	}}
	// Строковые адреса (транспорт-нейтральная модель): числовой
	// telegram-эквивалент.
	chat, thread, err := resolveNotifyTarget(cfg, pins.Call{
		Payload: map[string]any{"session": "proj", "channel": "-100", "thread_ref": "42"},
	})
	if err != nil || chat != -100 || thread != 42 {
		t.Fatalf("string addr: got %d/%d/%v, want -100/42/nil", chat, thread, err)
	}

	// Числовой payload выигрывает у строкового (v1-совместимость).
	chat, thread, err = resolveNotifyTarget(cfg, pins.Call{
		Payload: map[string]any{"session": "proj", "channel": "-999", "thread_ref": "1", "chat_id": -100, "thread_id": 42},
	})
	if err != nil || chat != -100 || thread != 42 {
		t.Fatalf("numeric wins: got %d/%d/%v, want -100/42/nil", chat, thread, err)
	}

	// Нечисловые строки у telegram — unsupported (транспорт без таких
	// адресов; не имитируем).
	_, _, err = resolveNotifyTarget(cfg, pins.Call{
		Payload: map[string]any{"session": "proj", "thread_ref": "abc"},
	})
	if !errors.Is(err, pins.ErrUnsupported) {
		t.Fatalf("thread_ref=abc: err=%v, want ErrUnsupported", err)
	}
	_, _, err = resolveNotifyTarget(cfg, pins.Call{
		Payload: map[string]any{"channel": "town-square"},
	})
	if !errors.Is(err, pins.ErrUnsupported) {
		t.Fatalf("channel=town-square: err=%v, want ErrUnsupported", err)
	}
}

func TestResolveNotifyTargetSynthesizedRefs(t *testing.T) {
	// Конфиг после LoadTo: refs синтезированы в памяти — резолюция сессии
	// идёт через них, результат эквивалентен TopicID.
	cfg := &Config{Enabled: true, GroupID: -100, Sessions: map[string]*SessionInfo{
		"proj": {TopicID: 42, Refs: []ChannelRef{{Transport: "telegram", Channel: "-100", Thread: "42"}}},
	}}
	chat, thread, err := resolveNotifyTarget(cfg, pins.Call{
		Payload: map[string]any{"session": "proj"},
	})
	if err != nil || chat != -100 || thread != 42 {
		t.Fatalf("synthesized: got %d/%d/%v, want -100/42/nil", chat, thread, err)
	}
}
