package telegram

// edit_test.go —: EditMessage должен повторять 429, не
// глотать реальные ошибки и отличать штатный «message is not modified».

import (
	"net/url"
	"strings"
	"testing"
)

func TestEditMessageRetriesRateLimit(t *testing.T) {
	calls := withTelegramStub(t, func(call int, _ url.Values) string {
		if call == 1 {
			return `{"ok":false,"description":"Too Many Requests: retry after 0"}`
		}
		return `{"ok":true,"result":true}`
	})
	if err := EditMessage(stubConfig(), 1, 42, 2, "hello"); err != nil {
		t.Fatal(err)
	}
	if len(*calls) != 2 {
		t.Fatalf("calls = %d, want 2 (429 + retry)", len(*calls))
	}
	if got := (*calls)[0].Get("message_id"); got != "42" {
		t.Fatalf("message_id = %q, want 42", got)
	}
}

func TestEditMessageRateLimitBudget(t *testing.T) {
	calls := withTelegramStub(t, func(_ int, _ url.Values) string {
		return `{"ok":false,"description":"Too Many Requests: retry after 60"}`
	})
	err := EditMessage(stubConfig(), 1, 42, 2, "hello")
	if err == nil || !strings.Contains(err.Error(), "budget") {
		t.Fatalf("want rate-limit budget error, got %v", err)
	}
	if len(*calls) != 1 {
		t.Fatalf("calls = %d, want 1 (no sleep before budget check)", len(*calls))
	}
}

func TestEditMessageNotModifiedIsOK(t *testing.T) {
	calls := withTelegramStub(t, func(_ int, _ url.Values) string {
		return `{"ok":false,"description":"Bad Request: message is not modified"}`
	})
	if err := EditMessage(stubConfig(), 1, 42, 2, "hello"); err != nil {
		t.Fatalf("not modified must be a no-op, got %v", err)
	}
	if len(*calls) != 1 {
		t.Fatalf("calls = %d, want 1", len(*calls))
	}
}

func TestEditMessageReturnsRealError(t *testing.T) {
	withTelegramStub(t, func(_ int, _ url.Values) string {
		return `{"ok":false,"description":"Bad Request: message to edit not found"}`
	})
	err := EditMessage(stubConfig(), 1, 42, 2, "hello")
	if err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("real edit error must surface, got %v", err)
	}
}

func TestEditMessageHTMLParseFallback(t *testing.T) {
	calls := withTelegramStub(t, func(call int, _ url.Values) string {
		if call == 1 {
			return `{"ok":false,"description":"Bad Request: can't parse entities: Unmatched end tag"}`
		}
		return `{"ok":true,"result":true}`
	})
	if err := EditMessage(stubConfig(), 1, 42, 2, "**bold** text"); err != nil {
		t.Fatal(err)
	}
	if len(*calls) != 2 {
		t.Fatalf("calls = %d, want 2 (HTML + plain fallback)", len(*calls))
	}
	plain := (*calls)[1]
	if plain.Get("parse_mode") != "" {
		t.Fatalf("fallback must be plain, parse_mode=%q", plain.Get("parse_mode"))
	}
	if !strings.Contains(plain.Get("text"), "**bold**") {
		t.Fatalf("fallback must carry source markdown, got %q", plain.Get("text"))
	}
}

func TestEditMessageOverflowUsesPreformattedHTML(t *testing.T) {
	calls := withTelegramStub(t, func(_ int, _ url.Values) string {
		return `{"ok":true,"result":{"message_id":7}}`
	})
	text := strings.Repeat("**bold** ", 600) // после конвертации > 4000 units
	if err := EditMessage(stubConfig(), 1, 42, 2, text); err != nil {
		t.Fatal(err)
	}
	if len(*calls) != 2 {
		t.Fatalf("calls = %d, want 2 (edit + overflow part)", len(*calls))
	}
	overflow := (*calls)[1]
	if overflow.Get("parse_mode") != "HTML" {
		t.Fatalf("overflow must be HTML, parse_mode=%q", overflow.Get("parse_mode"))
	}
	body := overflow.Get("text")
	if !strings.Contains(body, "<b>bold</b>") {
		t.Fatalf("overflow must stay preformatted, got %q", body)
	}
	if strings.Contains(body, "&lt;b") {
		t.Fatalf("overflow was converted twice: %q", body)
	}
}
