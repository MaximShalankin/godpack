package main

// pins_bridge_hooks_test.go — контейнерные ветки хук-отправок через pins
// call-мост: pin/payload, message_id из ответа, host-путь
// не тронут.

import (
	"os"
	"testing"

	"github.com/MaximShalankin/godpack/internal/paths"
	"github.com/MaximShalankin/godpack/internal/pins"
	"github.com/MaximShalankin/godpack/internal/telegram"
)

func TestHookSendMessageGetIDContainer(t *testing.T) {
	isolateHome(t)
	t.Setenv("GODPACK_CONTAINER", "1")
	rec := stubPinBridge(t)
	rec.res = pins.Result{OK: true, Status: pins.OpSucceeded, Results: []pins.ProviderResult{
		{Provider: "telegram", OK: true, Detail: map[string]any{"message_id": int64(555)}},
	}}

	id, err := hookSendMessageGetID(&Config{Enabled: true}, -100, 7, "🔧 Bash")
	if err != nil || id != 555 {
		t.Fatalf("id=%d err=%v", id, err)
	}
	if len(rec.calls) != 1 {
		t.Fatalf("calls=%d", len(rec.calls))
	}
	c := rec.calls[0]
	if c.pin != "out.notify.text" || c.target != "telegram" || c.payload["text"] != "🔧 Bash" {
		t.Fatalf("call=%+v", c)
	}
}

func TestHookSendMessageGetIDContainerError(t *testing.T) {
	isolateHome(t)
	t.Setenv("GODPACK_CONTAINER", "1")
	rec := stubPinBridge(t)
	rec.res = pins.Result{OK: false, Status: pins.OpFailed, Error: "forbidden"}

	if _, err := hookSendMessageGetID(&Config{Enabled: true}, -100, 7, "x"); err == nil {
		t.Fatal("ожидалась ошибка при не-OK ответе моста")
	}
}

func TestHookSendPermissionCardContainer(t *testing.T) {
	isolateHome(t)
	t.Setenv("GODPACK_CONTAINER", "1")
	rec := stubPinBridge(t)
	rec.res = pins.Result{OK: true, Status: pins.OpSucceeded, Results: []pins.ProviderResult{
		{Provider: "telegram", OK: true, Detail: map[string]any{"message_id": int64(42)}},
	}}

	buttons := [][]telegram.InlineKeyboardButton{{
		{Text: "✅ Разрешить", CallbackData: "perm:allow:1"},
		{Text: "⛔ Запретить", CallbackData: "perm:deny:1"},
	}}
	id, err := hookSendPermissionCard(&Config{Enabled: true}, -100, 7, "🔐 Разрешение", buttons)
	if err != nil || id != 42 {
		t.Fatalf("id=%d err=%v", id, err)
	}
	if len(rec.calls) != 1 {
		t.Fatalf("calls=%d", len(rec.calls))
	}
	c := rec.calls[0]
	if c.pin != "out.notify.keyboard" || c.target != "telegram" {
		t.Fatalf("call=%+v", c)
	}
	rows, ok := c.payload["buttons"].([]any)
	if !ok || len(rows) != 1 {
		t.Fatalf("buttons=%v", c.payload["buttons"])
	}
	items := rows[0].([]any)
	first := items[0].(map[string]any)
	if first["text"] != "✅ Разрешить" || first["data"] != "perm:allow:1" {
		t.Fatalf("button=%v", first)
	}
}

func TestHookSendQuestionWithRetryContainer(t *testing.T) {
	isolateHome(t)
	t.Setenv("GODPACK_CONTAINER", "1")
	rec := stubPinBridge(t)
	rec.res = pins.Result{OK: true, Status: pins.OpSucceeded, Results: []pins.ProviderResult{
		{Provider: "telegram", OK: true, Detail: map[string]any{"message_id": int64(77)}},
	}}

	buttons := [][]telegram.InlineKeyboardButton{{
		{Text: "Да", CallbackData: "s:0:1:0"},
	}}
	// AskUser-цикл ведёт статус-файл; отправка только обновляет его.
	if err := os.MkdirAll(paths.RunDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := telegram.SavePendingFile("sess", &telegram.PendingFile{
		Questions: []telegram.QuestionStatus{{Index: 0, Status: "pending"}},
	}); err != nil {
		t.Fatal(err)
	}
	id, err := hookSendQuestionWithRetry(&Config{Enabled: true}, -100, 7, "❓ Вопрос", buttons, 3, "sess", 0)
	if err != nil || id != 77 {
		t.Fatalf("id=%d err=%v", id, err)
	}
	if len(rec.calls) != 1 || rec.calls[0].pin != "out.notify.keyboard" {
		t.Fatalf("calls=%+v", rec.calls)
	}

	// Статус-файл вопроса обновился (sent + message_id), как у host-пути.
	pending, err := telegram.LoadPendingFile("sess")
	if err != nil || pending == nil {
		t.Fatalf("pending=%v err=%v", pending, err)
	}
	if len(pending.Questions) != 1 || pending.Questions[0].Status != "sent" ||
		pending.Questions[0].MessageID != 77 {
		t.Fatalf("questions=%+v", pending.Questions)
	}
}

func TestHookSendQuestionMessageContainer(t *testing.T) {
	isolateHome(t)
	t.Setenv("GODPACK_CONTAINER", "1")
	rec := stubPinBridge(t)

	buttons := [][]telegram.InlineKeyboardButton{{
		{Text: "Да", CallbackData: "s:0:1:0"},
	}}
	if err := hookSendQuestionMessage(&Config{Enabled: true}, -100, 7, "❓", buttons); err != nil {
		t.Fatalf("keyboard: %v", err)
	}
	if err := hookSendQuestionMessage(&Config{Enabled: true}, -100, 7, "❓", nil); err != nil {
		t.Fatalf("plain: %v", err)
	}
	if len(rec.calls) != 2 {
		t.Fatalf("calls=%d", len(rec.calls))
	}
	if rec.calls[0].pin != "out.notify.keyboard" {
		t.Fatalf("call0=%+v", rec.calls[0])
	}
	if rec.calls[1].pin != "out.notify.text" || rec.calls[1].target != "outbox" {
		t.Fatalf("call1=%+v", rec.calls[1])
	}
}
