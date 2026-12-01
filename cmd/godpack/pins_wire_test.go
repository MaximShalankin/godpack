package main

// pins_wire_test.go — приёмка первого реального провода:
// in.agent.event(answer, harness=opencode) → out.notify.text[telegram].

import (
	"testing"
	"time"

	"github.com/MaximShalankin/godpack/internal/pins"
)

type wireSent struct {
	chat, thread int64
	text         string
}

// startAcceptanceWire поднимает шину со встроенными проводами и
// telegram-провайдером; транспорт пишет в канал.
func startAcceptanceWire(t *testing.T, cfg *Config) (chan wireSent, *pins.WireRuntime) {
	t.Helper()
	activateNotifyTestBus(t, cfg)
	ch := make(chan wireSent, 1)
	old := notifyTelegramSend
	notifyTelegramSend = func(_ *Config, chatID, threadID int64, text string) (int64, error) {
		ch <- wireSent{chat: chatID, thread: threadID, text: text}
		return 0, nil
	}
	t.Cleanup(func() { notifyTelegramSend = old })

	rt := pins.NewWireRuntime(pinsBus, newPinsWires(pinsBus), t.Logf)
	if err := rt.Start(); err != nil {
		t.Fatalf("wire runtime: %v", err)
	}
	t.Cleanup(rt.Stop)
	return ch, rt
}

func TestBuiltinWireOpencodeAnswerNotifies(t *testing.T) {
	cfg := &Config{Enabled: true, GroupID: -100,
		Sessions: map[string]*SessionInfo{"proj": {TopicID: 42}}}
	ch, _ := startAcceptanceWire(t, cfg)

	if _, err := pinsBus.Emit(pins.Event{
		Pin: "in.agent.event", Session: "proj", Harness: "opencode",
		Source:  "opencode:answer",
		Payload: map[string]any{"event": "answer", "text": "ответ opencode"},
	}); err != nil {
		t.Fatalf("emit: %v", err)
	}

	select {
	case got := <-ch:
		if got.chat != -100 || got.thread != 42 || got.text != "ответ opencode" {
			t.Fatalf("sent chat=%d thread=%d text=%q", got.chat, got.thread, got.text)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("провод не доставил ответ opencode")
	}
}

func TestBuiltinWireIgnoresClaudeAnswer(t *testing.T) {
	cfg := &Config{Enabled: true, GroupID: -100,
		Sessions: map[string]*SessionInfo{"proj": {TopicID: 42}}}
	ch, _ := startAcceptanceWire(t, cfg)

	// claudecode (harness пуст) доставляет ответ своим путём хука —
	// провод не должен дублировать.
	if _, err := pinsBus.Emit(pins.Event{
		Pin: "in.agent.event", Session: "proj",
		Payload: map[string]any{"event": "answer", "text": "ответ claude"},
	}); err != nil {
		t.Fatalf("emit: %v", err)
	}
	select {
	case got := <-ch:
		t.Fatalf("неожиданная доставка: %+v", got)
	case <-time.After(200 * time.Millisecond):
	}
}
