package tmuxx

import (
	"strings"
	"testing"
)

// TestSanitizePasteText verifies that characters dangerous for bracketed paste
// (ESC sequences, most importantly the paste-end marker ESC[201~) are stripped
// while legitimate formatting (\n, \t) and unicode survive (Phase 1).
func TestSanitizePasteText(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"plain", "hello world", "hello world"},
		{"multiline kept", "line1\nline2\nline3", "line1\nline2\nline3"},
		{"tab kept", "a\tb", "a\tb"},
		{"paste-end escape stripped", "before\x1b[201~after", "before[201~after"},
		{"arrow keys stripped", "up\x1b[Adown", "up[Adown"},
		{"bare ESC stripped", "a\x1bb", "ab"},
		{"control chars stripped", "a\x00\x07\x1fb", "ab"},
		{"DEL stripped", "a\x7fb", "ab"},
		{"C1 controls stripped", "a\u0085\u009fb", "ab"},
		{"unicode kept", "текст ❯ emoji 🔥 `code` $VAR \"q\"", "текст ❯ emoji 🔥 `code` $VAR \"q\""},
		{"empty", "", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := sanitizePasteText(c.in); got != c.want {
				t.Errorf("sanitizePasteText(%q) = %q, want %q", c.in, got, c.want)
			}
		})
	}
}

// TestSanitizePasteTextNoEscapeSequences is a brute-force check: for a text
// with special chars of every kind, the sanitized output must contain no ESC
// and no C0/C1 control runes other than \n and \t.
func TestSanitizePasteTextNoEscapeSequences(t *testing.T) {
	in := "line\nwith\tall\x1b[201~\x1b[200~specials❯`$\"'\x00\x1b[1;31m"
	got := sanitizePasteText(in)
	if strings.ContainsRune(got, 0x1b) {
		t.Errorf("ESC survived sanitization: %q", got)
	}
	for _, r := range got {
		if (r < 0x20 && r != '\n' && r != '\t') || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
			t.Errorf("control rune %#x survived: %q", r, got)
		}
	}
	if !strings.Contains(got, "line\nwith\tall") {
		t.Errorf("formatting lost: %q", got)
	}
}

func TestSessionRunArgAddsHomeBinToPath(t *testing.T) {
	arg := sessionRunArg("/home/user/bin/godpack", "my-session", false)
	for _, want := range []string{
		`export PATH="$HOME/bin:$PATH"`,
		"/home/user/bin/godpack run --session 'my-session';",
		"exec bash",
	} {
		if !strings.Contains(arg, want) {
			t.Errorf("run arg missing %q: %q", want, arg)
		}
	}
	if cont := sessionRunArg("/x/godpack", "s p", true); !strings.Contains(cont, "/x/godpack run --session 's p' -c;") {
		t.Errorf("continue arg wrong: %q", cont)
	}
}

// TestEscapeShellEnv tests value escaping for `bash -c "VAR=\"<value>\""`.
// Security-relevant: prevents command injection from untrusted backend env values.
func TestEscapeShellEnv(t *testing.T) {
	tests := []struct {
		name, input, want string
	}{
		{"plain", "abc", "abc"},
		{"with quote", `a"b`, `a\"b`},
		{"with backslash", `a\b`, `a\\b`},
		{"with both", `a"b\c`, `a\"b\\c`},
		{"empty", "", ""},
		{"oauth-like", "sk-ant-xyz123", "sk-ant-xyz123"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := escapeShellEnv(tt.input)
			if got != tt.want {
				t.Errorf("escapeShellEnv(%q) = %q, want %q", tt.input, got, tt.want)
			}
		})
	}
}
