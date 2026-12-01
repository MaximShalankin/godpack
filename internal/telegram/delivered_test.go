package telegram

// delivered_test.go — аудит доставки: message_id каждой подтверждённой
// Bot API части обязан уходить в шов Delivered (main пишет его в основной
// лог и event log). Без этого «пришло ли сообщение» видно только в
// /tmp/godpack-telegram-debug.log.

import (
	"fmt"
	"net/url"
	"strings"
	"testing"
)

func TestSendMessageReportsDeliveredParts(t *testing.T) {
	withTelegramStub(t, func(call int, _ url.Values) string {
		return fmt.Sprintf(`{"ok":true,"result":{"message_id":%d}}`, 600+call)
	})

	type rec struct {
		chat, thread, id int64
		chars            int
	}
	var got []rec
	old := Delivered
	Delivered = func(chatID, threadID, messageID int64, chars int) {
		got = append(got, rec{chatID, threadID, messageID, chars})
	}
	t.Cleanup(func() { Delivered = old })

	// >4000 UTF-16 units → сообщение режется на две части, у каждой свой id.
	text := strings.Repeat("строка 0123456789\n", 350)
	if _, err := SendMessageGetID(stubConfig(), -100, 42, text); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("delivered вызовов = %d, want 2 (по одному на часть)", len(got))
	}
	for i, r := range got {
		if r.chat != -100 || r.thread != 42 {
			t.Fatalf("часть %d: chat/thread = %d/%d, want -100/42", i+1, r.chat, r.thread)
		}
		if want := int64(601 + i); r.id != want {
			t.Fatalf("часть %d: message_id = %d, want %d", i+1, r.id, want)
		}
		if r.chars == 0 {
			t.Fatalf("часть %d: chars = 0", i+1)
		}
	}
}

// Failed send не должен выдавать себя за доставку.
func TestSendMessageFailureDoesNotReportDelivered(t *testing.T) {
	withTelegramStub(t, func(_ int, _ url.Values) string {
		return `{"ok":false,"description":"Bad Request: chat not found"}`
	})
	old := Delivered
	called := 0
	Delivered = func(int64, int64, int64, int) { called++ }
	t.Cleanup(func() { Delivered = old })

	if _, err := SendMessageGetID(stubConfig(), -100, 42, "hi"); err == nil {
		t.Fatal("want error")
	}
	if called != 0 {
		t.Fatalf("Delivered вызван %d раз при ошибке", called)
	}
}
