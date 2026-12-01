package telegram

// htmlsafe_test.go —, срез 2: ссылки, нормализация вложенности
// тегов и HTML-aware разбиение на части.

import (
	"strings"
	"testing"
)

// validNesting проверяет, что теги корректно вложены и парны.
func validNesting(s string) bool {
	var stack []string
	for _, m := range htmlTagRE.FindAllStringIndex(s, -1) {
		name, closing, ok := parseHTMLTag(s[m[0]:m[1]])
		if !ok {
			continue
		}
		if closing {
			if len(stack) == 0 || stack[len(stack)-1] != name {
				return false
			}
			stack = stack[:len(stack)-1]
			continue
		}
		stack = append(stack, name)
	}
	return len(stack) == 0
}

func TestMarkdownToTelegramHTMLLinks(t *testing.T) {
	got := MarkdownToTelegramHTML(`[x](https://foo.com/a_b_c)`)
	want := `<a href="https://foo.com/a_b_c">x</a>`
	if got != want {
		t.Fatalf("link HTML = %q, want %q", got, want)
	}
	if strings.Contains(got, "&lt;a") || strings.Contains(got, "<i>") {
		t.Fatalf("anchor must not be escaped or formatted inside URL: %q", got)
	}
}

func TestNormalizeTelegramHTMLRepairsCrossingTags(t *testing.T) {
	got := normalizeTelegramHTML(`<b>a <i>b</b> c</i>`)
	want := `<b>a <i>b</i></b><i> c</i>`
	if got != want {
		t.Fatalf("normalized = %q, want %q", got, want)
	}
	if !validNesting(got) {
		t.Fatalf("crossing tags survived normalization: %q", got)
	}
}

func TestNormalizeTelegramHTMLClosesUnclosed(t *testing.T) {
	got := normalizeTelegramHTML(`<b>a <i>b</i>`)
	want := `<b>a <i>b</i></b>`
	if got != want {
		t.Fatalf("normalized = %q, want %q", got, want)
	}
}

func TestNormalizeTelegramHTMLDropsStrayClose(t *testing.T) {
	got := normalizeTelegramHTML(`a</b> b`)
	want := `a b`
	if got != want {
		t.Fatalf("normalized = %q, want %q", got, want)
	}
}

func TestSplitHTMLMessageBalancesTags(t *testing.T) {
	body := strings.Repeat("слово ", 900) // 5400 UTF-16 units
	html := "<b>" + body + "</b>"
	parts := splitHTMLMessage(html, 4000)
	if len(parts) != 2 {
		t.Fatalf("parts = %d, want 2", len(parts))
	}
	for i, part := range parts {
		if !validNesting(part) {
			t.Fatalf("part %d has broken tags: %q", i+1, part)
		}
		if got := telegramTextLen(part); got > 4096 {
			t.Fatalf("part %d = %d units, Telegram limit is 4096", i+1, got)
		}
	}
	if !strings.HasPrefix(parts[0], "<b>") || !strings.HasSuffix(parts[0], "</b>") {
		t.Fatalf("part 1 must close <b>: %q", parts[0])
	}
	if !strings.HasPrefix(parts[1], "<b>") {
		t.Fatalf("part 2 must reopen <b>: %q", parts[1])
	}
}

func TestSplitHTMLMessageBalancesCodeBlock(t *testing.T) {
	body := strings.Repeat("code line\n", 700) // ~7000 units
	html := normalizeTelegramHTML("<pre><code>" + body + "</code></pre>")
	parts := splitHTMLMessage(html, 4000)
	if len(parts) < 2 {
		t.Fatalf("parts = %d, want >= 2", len(parts))
	}
	for i, part := range parts {
		if !validNesting(part) {
			t.Fatalf("part %d has broken tags: %q", i+1, part)
		}
	}
	if !strings.HasSuffix(parts[0], "</code></pre>") {
		t.Fatalf("part 1 must close code block: %q", parts[0][len(parts[0])-30:])
	}
	if !strings.HasPrefix(parts[1], "<pre><code>") {
		t.Fatalf("part 2 must reopen code block: %q", parts[1][:30])
	}
}

func TestSplitHTMLMessageFromConverter(t *testing.T) {
	md := strings.Repeat("**жирный текст** и обычный. ", 200)
	parts := splitHTMLMessage(MarkdownToTelegramHTML(md), 4000)
	if len(parts) < 2 {
		t.Fatalf("parts = %d, want >= 2", len(parts))
	}
	for i, part := range parts {
		if !validNesting(part) {
			t.Fatalf("part %d has broken tags: %q", i+1, part)
		}
	}
}
