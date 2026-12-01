package main

// observer_tg_test.go —: сообщения из чата наблюдателя
// игнорируются (read-only контур) с аудитом в event log; owner-гейт
// и чужие чаты без observer_chat_id ведут себя как раньше.

import (
	"strings"
	"testing"

	"github.com/MaximShalankin/godpack/internal/eventlog"
)

func TestObserverChatMessageIgnoredWithAudit(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GODPACK_HOME", home)

	cfg := &Config{ChatID: 111, ObserverChatID: -999}
	var msg TelegramMessage
	msg.Chat.ID = -999
	msg.Chat.Type = "supergroup"
	msg.MessageThreadID = 1
	msg.From.ID = 222 // наблюдатель — не владелец
	msg.Text = "/stop"

	if got := handleTelegramMessage(cfg, &msg); got != nil {
		t.Fatalf("observer-сообщение должно быть проигнорировано без смены конфига")
	}

	lg := eventlog.New(home + "/.godpack-logs/events")
	rr, err := lg.ReadTail(eventlog.SystemSession, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(rr.Events) != 1 {
		t.Fatalf("аудит-событий: %d, want 1", len(rr.Events))
	}
	ev := rr.Events[0]
	if ev.Type != eventlog.TypeAction || ev.Meta["verdict"] != "deny" || ev.Meta["ok"] != false {
		t.Fatalf("неверное аудит-событие: %+v", ev)
	}
	if ev.Meta["actor"] != "tg:-999:222" {
		t.Fatalf("actor=%v, want tg:-999:222", ev.Meta["actor"])
	}
}

func TestNonOwnerMessageDeniedWithActor(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GODPACK_HOME", home)

	cfg := &Config{ChatID: 111} // observer не настроен
	var msg TelegramMessage
	msg.Chat.ID = -999
	msg.From.ID = 222
	msg.Text = "hello"

	if got := handleTelegramMessage(cfg, &msg); got != nil {
		t.Fatalf("чужое сообщение — игнор без смены конфига")
	}
	lg := eventlog.New(home + "/.godpack-logs/events")
	rr, _ := lg.ReadTail(eventlog.SystemSession, 10)
	if len(rr.Events) != 1 {
		t.Fatalf("аудит отказа входящему: событий %d, want 1", len(rr.Events))
	}
	ev := rr.Events[0]
	if ev.Type != eventlog.TypeAction || ev.Meta["verdict"] != "deny" || ev.Meta["ok"] != false {
		t.Fatalf("неверное аудит-событие: %+v", ev)
	}
	//: субъект — серверные id апдейта; текста сообщения нет.
	if ev.Meta["actor"] != "tg:-999:222" {
		t.Fatalf("actor=%v, want tg:-999:222", ev.Meta["actor"])
	}
	if ev.Meta["action"] != "incoming-deny:message" {
		t.Fatalf("action=%v", ev.Meta["action"])
	}
	if strings.Contains(ev.Text, "hello") {
		t.Fatalf("текст сообщения не должен попадать в аудит: %q", ev.Text)
	}
}
