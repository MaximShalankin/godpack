package telegram

// poll_test.go P3: GetUpdatesURL (allowed_updates reset,
//) и toast-вариант AnswerCallbackQuery.

import (
	"net/url"
	"strings"
	"testing"
)

func TestGetUpdatesURLResetsAllowedUpdates(t *testing.T) {
	t.Setenv("TGTMUX_TELEGRAM_API_BASE", "")
	got := GetUpdatesURL("0:test", 123, 30)
	want := "https://api.telegram.org/bot0:test/getUpdates?offset=123&timeout=30&allowed_updates=%5B%5D"
	if got != want {
		t.Fatalf("GetUpdatesURL() = %q, want %q", got, want)
	}
}

func TestGetUpdatesURLHonoursBaseOverride(t *testing.T) {
	t.Setenv("TGTMUX_TELEGRAM_API_BASE", "http://127.0.0.1:9099/")
	got := GetUpdatesURL("tok", 0, 5)
	if !strings.HasPrefix(got, "http://127.0.0.1:9099/bottok/getUpdates?") {
		t.Fatalf("GetUpdatesURL() = %q, want overridden base", got)
	}
	if !strings.Contains(got, "allowed_updates=%5B%5D") {
		t.Fatalf("GetUpdatesURL() = %q, missing allowed_updates reset", got)
	}
}

func TestAnswerCallbackQueryWithText(t *testing.T) {
	calls := withTelegramStub(t, func(_ int, _ url.Values) string {
		return `{"ok":true,"result":true}`
	})
	AnswerCallbackQuery(stubConfig(), "cb1", "⚠️ привет")
	if len(*calls) != 1 {
		t.Fatalf("calls = %d, want 1", len(*calls))
	}
	form := (*calls)[0]
	if got := form.Get("callback_query_id"); got != "cb1" {
		t.Fatalf("callback_query_id = %q, want cb1", got)
	}
	if got := form.Get("text"); got != "⚠️ привет" {
		t.Fatalf("text = %q, want toast text", got)
	}
}

func TestAnswerCallbackQueryWithoutText(t *testing.T) {
	calls := withTelegramStub(t, func(_ int, _ url.Values) string {
		return `{"ok":true,"result":true}`
	})
	AnswerCallbackQuery(stubConfig(), "cb2")
	form := (*calls)[0]
	if _, ok := form["text"]; ok {
		t.Fatalf("text param must be absent without toast, got %q", form.Get("text"))
	}
}
