package main

// observer_mirror_test.go —: успешное уведомление зеркалится
// в чат наблюдателя текстом с префиксом 👁; без observer_chat_id и для
// самого чата наблюдателя зеркала нет (защита от петли).

import (
	"sync"
	"testing"
)

type notifyCall struct {
	chatID   int64
	threadID int64
	text     string
}

func stubNotifySend(t *testing.T) *[]notifyCall {
	t.Helper()
	var mu sync.Mutex
	var calls []notifyCall
	orig := notifyTelegramSend
	notifyTelegramSend = func(cfg *Config, chatID, threadID int64, text string) (int64, error) {
		mu.Lock()
		calls = append(calls, notifyCall{chatID, threadID, text})
		mu.Unlock()
		return 1, nil
	}
	t.Cleanup(func() { notifyTelegramSend = orig })
	return &calls
}

func TestSendNotifyMirrorsToObserver(t *testing.T) {
	calls := stubNotifySend(t)
	cfg := &Config{Enabled: true, ChatID: 111, ObserverChatID: -999}

	if err := sendNotify(cfg, 111, 5, "готово"); err != nil {
		t.Fatal(err)
	}
	if len(*calls) != 2 {
		t.Fatalf("отправок: %d, want 2 (owner + observer)", len(*calls))
	}
	main, mirror := (*calls)[0], (*calls)[1]
	if main.chatID != 111 || main.threadID != 5 || main.text != "готово" {
		t.Fatalf("owner-отправка искажена: %+v", main)
	}
	if mirror.chatID != -999 || mirror.threadID != 0 || mirror.text != "👁 готово" {
		t.Fatalf("зеркало неверно: %+v", mirror)
	}
}

func TestSendNotifyNoMirrorWithoutObserver(t *testing.T) {
	calls := stubNotifySend(t)
	cfg := &Config{Enabled: true, ChatID: 111}

	if err := sendNotify(cfg, 111, 0, "готово"); err != nil {
		t.Fatal(err)
	}
	if len(*calls) != 1 {
		t.Fatalf("отправок: %d, want 1", len(*calls))
	}
}

func TestSendNotifyNoMirrorLoop(t *testing.T) {
	calls := stubNotifySend(t)
	cfg := &Config{Enabled: true, ChatID: 111, ObserverChatID: -999}

	// уведомление, адресованное самому чату наблюдателя, не зеркалится
	if err := sendNotify(cfg, -999, 0, "готово"); err != nil {
		t.Fatal(err)
	}
	if len(*calls) != 1 {
		t.Fatalf("отправок: %d, want 1 (нет петли)", len(*calls))
	}
}
