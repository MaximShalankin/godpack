package tmuxx

import (
	"strings"
	"testing"
)

func TestShellQuote(t *testing.T) {
	cases := map[string]string{
		"":      "''",
		"codex": "'codex'",
		"--oss": "'--oss'",
		"a b":   "'a b'",
		"it's":  `'it'\''s'`,
		"a\nb":  "'a\nb'",
	}
	for in, want := range cases {
		if got := ShellQuote(in); got != want {
			t.Errorf("ShellQuote(%q)=%q want %q", in, got, want)
		}
	}
}

func TestLoginShellPOSIX(t *testing.T) {
	got := LoginShell()
	if !strings.HasPrefix(got, "/") {
		t.Fatalf("shell=%q", got)
	}
	base := got[strings.LastIndex(got, "/")+1:]
	switch base {
	case "zsh", "bash", "sh", "dash", "ksh":
	default:
		t.Fatalf("non-POSIX shell %q", got)
	}
}
