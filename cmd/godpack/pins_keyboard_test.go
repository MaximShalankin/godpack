package main

// pins_keyboard_test.go — out.notify.keyboard: кнопки как
// данные, адресация через session, валидация callback data.

import (
	"context"
	"testing"

	"github.com/MaximShalankin/godpack/internal/pins"
	"github.com/MaximShalankin/godpack/internal/telegram"
)

func TestKeyboardPin(t *testing.T) {
	isolateHome(t)
	cfg := &Config{
		GroupID: -100, ChatID: 1,
		Sessions: map[string]*SessionInfo{"alpha": {Path: t.TempDir(), TopicID: 7}},
	}
	oldCfg := pinsLiveConfig
	pinsLiveConfig = func() *Config { return cfg }
	t.Cleanup(func() { pinsLiveConfig = oldCfg })

	var gotChat, gotThread int64
	var gotText string
	var gotButtons [][]telegram.InlineKeyboardButton
	oldSend := keyboardSend
	keyboardSend = func(_ *Config, chatID, threadID int64, text string, buttons [][]telegram.InlineKeyboardButton) (int64, error) {
		gotChat, gotThread, gotText, gotButtons = chatID, threadID, text, buttons
		return 42, nil
	}
	t.Cleanup(func() { keyboardSend = oldSend })

	res, err := pinsBus.Call(context.Background(), pins.Call{
		Pin:    "out.notify.keyboard",
		Caller: pins.Principal{Kind: pins.PrincipalOwner, ID: "test"},
		Payload: map[string]any{
			"text":    "hi",
			"session": "alpha",
			"buttons": []any{[]any{
				map[string]any{"text": "OK", "data": "ok"},
				map[string]any{"text": "No", "data": "no"},
			}},
		},
	})
	if err != nil || !res.OK {
		t.Fatalf("call: %+v err=%v", res, err)
	}
	if gotChat != -100 || gotThread != 7 || gotText != "hi" {
		t.Fatalf("send: chat=%d thread=%d text=%q", gotChat, gotThread, gotText)
	}
	if len(gotButtons) != 1 || len(gotButtons[0]) != 2 ||
		gotButtons[0][0].Text != "OK" || gotButtons[0][0].CallbackData != "ok" {
		t.Fatalf("buttons: %+v", gotButtons)
	}
	if id := res.Results[0].Detail["message_id"]; id != int64(42) {
		t.Fatalf("message_id=%v", id)
	}

	// data > 64 байт — ошибка валидации.
	res, err = pinsBus.Call(context.Background(), pins.Call{
		Pin:    "out.notify.keyboard",
		Caller: pins.Principal{Kind: pins.PrincipalOwner, ID: "test"},
		Payload: map[string]any{
			"text": "hi",
			"buttons": []any{[]any{
				map[string]any{"text": "x", "data": string(make([]byte, 65))},
			}},
		},
	})
	if err != nil {
		t.Fatalf("bad call err: %v", err)
	}
	if res.OK || len(res.Results) == 0 {
		t.Fatalf("bad result: %+v", res)
	}
}
