package telegram

// send_test.go — регрессии отправки длинных сообщений:
// 429 должен повторять ту же часть, а не пропускать её; битый HTML одной
// части не должен переотправлять уже доставленные части.

import (
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"unicode/utf8"

	tconfig "github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/tgoutbox"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// withTelegramStub подменяет HTTPClient фейком; respond получает номер
// вызова (с 1) и form-параметры, возвращает JSON-тело ответа.
func withTelegramStub(t *testing.T, respond func(call int, form url.Values) string) *[]url.Values {
	t.Helper()
	calls := &[]url.Values{}
	old := HTTPClient
	HTTPClient = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		_ = r.ParseForm()
		form := r.PostForm
		*calls = append(*calls, form)
		return &http.Response{
			StatusCode: 200,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(respond(len(*calls), form))),
		}, nil
	})}
	t.Cleanup(func() { HTTPClient = old })
	return calls
}

func stubConfig() *tconfig.Config {
	return &tconfig.Config{BotToken: "test"}
}

// Длина считается в UTF-16 units, как у Telegram: кириллица больше не
// режется вдвое раньше (: 4094 байта ≈ 2736 units влезали в одно
// сообщение).
func TestSplitMessageUsesUTF16Units(t *testing.T) {
	text := strings.Repeat("я", 3000) // 6000 байт, 3000 units
	parts := splitMessage(text, 4000)
	if len(parts) != 1 {
		t.Fatalf("parts = %d, want 1 (3000 UTF-16 units)", len(parts))
	}
}

// Split не должен резать руну/суррогатную пару и не должен превышать
// лимит в units.
func TestSplitMessageKeepsRunesAndLimit(t *testing.T) {
	text := strings.Repeat("😀", 3000) // 12000 байт, 6000 units
	parts := splitMessage(text, 4000)
	if len(parts) != 2 {
		t.Fatalf("parts = %d, want 2", len(parts))
	}
	for i, part := range parts {
		if !utf8.ValidString(part) {
			t.Fatalf("part %d is not valid UTF-8", i+1)
		}
		if got := telegramTextLen(part); got > 4000 {
			t.Fatalf("part %d = %d units, want <= 4000", i+1, got)
		}
	}
}

// Суммарное ожидание 429 ограничено бюджетом хука.
func TestSendMessageRateLimitWaitBudget(t *testing.T) {
	calls := withTelegramStub(t, func(_ int, _ url.Values) string {
		return `{"ok":false,"description":"Too Many Requests: retry after 60"}`
	})
	_, err := SendMessageGetID(stubConfig(), 1, 2, "short")
	if err == nil || !strings.Contains(err.Error(), "budget") {
		t.Fatalf("want rate-limit budget error, got %v", err)
	}
	if len(*calls) != 1 {
		t.Fatalf("calls = %d, want 1 (no sleep before budget check)", len(*calls))
	}
}

func TestSendMessageAsyncEnqueues(t *testing.T) {
	home := t.TempDir()
	t.Setenv("TGTMUX_HOME", home)
	t.Setenv("GODPACK_HOME", home) // D3: paths.Home читает GODPACK_HOME первым
	if err := SendMessageAsync(stubConfig(), 10, 20, "hello", "fp-1"); err != nil {
		t.Fatal(err)
	}
	store := tgoutbox.Store{Dir: tgoutbox.DefaultDir()}
	entries, err := store.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("entries = %d, want 1", len(entries))
	}
	e := entries[0]
	if e.ChatID != 10 || e.ThreadID != 20 || e.Text != "hello" || e.DedupKey != "fp-1" {
		t.Fatalf("unexpected entry: %+v", e)
	}
}

func TestHTMLPartToPlainKeepsLinkURL(t *testing.T) {
	got := htmlPartToPlain(`see <a href="https://example.com/a?x=1&amp;y=2">link</a> now`)
	want := "see link (https://example.com/a?x=1&y=2) now"
	if got != want {
		t.Fatalf("htmlPartToPlain = %q, want %q", got, want)
	}
}

// Rate limit на первой части не должен сдвигать отправку ко второй:
// та же часть повторяется после паузы.
func TestSendMessageRetriesRateLimitedPart(t *testing.T) {
	text := strings.Repeat("line 0123456789\n", 350) // ~5950 символов → 2 части
	calls := withTelegramStub(t, func(call int, _ url.Values) string {
		if call == 1 {
			return `{"ok":false,"description":"Too Many Requests: retry after 0"}`
		}
		return `{"ok":true,"result":{"message_id":100}}`
	})

	if _, err := SendMessageGetID(stubConfig(), 1, 2, text); err != nil {
		t.Fatal(err)
	}
	if len(*calls) != 3 {
		t.Fatalf("calls = %d, want 3 (429 + part 1 + part 2)", len(*calls))
	}
	firstPart := (*calls)[1].Get("text")
	if !strings.HasPrefix(firstPart, "line 0123456789") {
		t.Fatalf("part 1 must be retried after 429, got %q", firstPart)
	}
	secondPart := (*calls)[2].Get("text")
	if !strings.HasPrefix(secondPart, "📄 line 0123456789") {
		t.Fatalf("part 2 must follow part 1, got %q", secondPart)
	}
}

// Parse error на второй части: первая не дублируется, вторая уходит plain.
func TestSendMessageInvalidHTMLPartDoesNotDuplicateEarlierParts(t *testing.T) {
	text := strings.Repeat("plain line\n", 400) + "PARSEBAD tail\n"
	calls := withTelegramStub(t, func(_ int, form url.Values) string {
		if form.Get("parse_mode") == "HTML" && strings.Contains(form.Get("text"), "PARSEBAD") {
			return `{"ok":false,"description":"Bad Request: can't parse entities: Unmatched end tag"}`
		}
		return `{"ok":true,"result":{"message_id":200}}`
	})

	if _, err := SendMessageGetID(stubConfig(), 1, 2, text); err != nil {
		t.Fatal(err)
	}
	if len(*calls) != 3 {
		t.Fatalf("calls = %d, want 3 (part 1 + part 2 HTML + part 2 plain)", len(*calls))
	}
	if !strings.Contains((*calls)[0].Get("text"), "plain line") {
		t.Fatalf("part 1 must be sent first: %q", (*calls)[0].Get("text"))
	}
	plainRetry := (*calls)[2]
	if plainRetry.Get("parse_mode") != "" {
		t.Fatalf("retry of broken part must be plain, parse_mode=%q", plainRetry.Get("parse_mode"))
	}
	if !strings.Contains(plainRetry.Get("text"), "PARSEBAD") {
		t.Fatalf("retry must carry the broken part: %q", plainRetry.Get("text"))
	}
	// Первая часть отправлена ровно один раз.
	firstPartSends := 0
	for _, form := range *calls {
		if strings.HasPrefix(form.Get("text"), "plain line") {
			firstPartSends++
		}
	}
	if firstPartSends != 1 {
		t.Fatalf("part 1 must be sent exactly once, got %d", firstPartSends)
	}
}
