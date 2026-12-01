package telegram

// keyboard_ratelimit_test.go: последняя часть
// сообщения с кнопками уходила через API() без обработки 429, ошибка
// глоталась, и human-гейт «запрашивался» без фактически доставленных
// кнопок. Теперь кнопочная часть идёт через callWithRateLimit, а сбой
// возвращается вызывающему.

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"
	"time"

	tconfig "github.com/MaximShalankin/godpack/internal/config"
)

func TestKeyboardSendRetriesRateLimitOnFinalPart(t *testing.T) {
	resetTopicSeams(t)
	sleepFunc = func(time.Duration) {}

	var calls int
	apiFunc = func(_ *tconfig.Config, method string, params url.Values) (*TelegramResponse, error) {
		if method != "SendMessage" {
			t.Fatalf("method = %q, want SendMessage", method)
		}
		if params.Get("reply_markup") == "" {
			t.Fatalf("ожидали кнопочную часть, reply_markup пуст")
		}
		calls++
		if calls == 1 {
			return &TelegramResponse{OK: false, Description: "Too Many Requests: retry after 3"}, nil
		}
		return &TelegramResponse{OK: true, Result: json.RawMessage(`{"message_id":4242}`)}, nil
	}

	cfg := &tconfig.Config{BotToken: "t", Enabled: true}
	id, err := SendMessageWithKeyboard(cfg, 1, 2, "hi",
		[][]InlineKeyboardButton{{{Text: "ok", CallbackData: "x"}}})
	if err != nil {
		t.Fatalf("SendMessageWithKeyboard: %v", err)
	}
	if id != 4242 {
		t.Fatalf("message_id = %d, want 4242", id)
	}
	if calls != 2 {
		t.Fatalf("вызовов SendMessage = %d, want 2 (429 + повтор)", calls)
	}
}

func TestKeyboardSendReturnsErrorWhenRejected(t *testing.T) {
	resetTopicSeams(t)
	sleepFunc = func(time.Duration) {}

	apiFunc = func(_ *tconfig.Config, _ string, _ url.Values) (*TelegramResponse, error) {
		return &TelegramResponse{OK: false, Description: "Bad Request: message is too long"}, nil
	}

	cfg := &tconfig.Config{BotToken: "t", Enabled: true}
	_, err := SendMessageWithKeyboard(cfg, 1, 2, "hi",
		[][]InlineKeyboardButton{{{Text: "ok", CallbackData: "x"}}})
	if err == nil {
		t.Fatal("ожидали ошибку доставки, получили nil")
	}
	if !strings.Contains(err.Error(), "message is too long") {
		t.Fatalf("err = %v, want описание от Telegram", err)
	}
}

func TestPinChatMessageRateLimited(t *testing.T) {
	resetTopicSeams(t)
	sleepFunc = func(time.Duration) {}

	var methods []string
	apiFunc = func(_ *tconfig.Config, method string, params url.Values) (*TelegramResponse, error) {
		methods = append(methods, method)
		if params.Get("message_id") != "77" {
			t.Fatalf("message_id = %q, want 77", params.Get("message_id"))
		}
		if len(methods) == 1 {
			return &TelegramResponse{OK: false, Description: "Too Many Requests: retry after 1"}, nil
		}
		return &TelegramResponse{OK: true, Result: json.RawMessage(`true`)}, nil
	}

	if err := PinChatMessage(&tconfig.Config{BotToken: "t"}, 1, 77); err != nil {
		t.Fatalf("PinChatMessage: %v", err)
	}
	if len(methods) != 2 || methods[0] != "pinChatMessage" || methods[1] != "pinChatMessage" {
		t.Fatalf("methods = %v, want pinChatMessage x2", methods)
	}
}
