package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestExpandPath(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	cases := map[string]string{
		"~":            home,
		"~/proj":       filepath.Join(home, "proj"),
		"/abs/path":    "/abs/path",
		"relative/dir": "relative/dir",
		"":             "",
	}
	for in, want := range cases {
		if got := ExpandPath(in); got != want {
			t.Errorf("ExpandPath(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestLoadExpandsTildeSessionPaths(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GODPACK_HOME", home)
	t.Setenv("TGTMUX_HOME", home)
	raw := `{"sessions":{"demo":{"topic_id":1,"path":"~/proj"}}}`
	if err := os.WriteFile(Path(), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadQuiet()
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(home, "proj")
	if got := cfg.Sessions["demo"].Path; got != want {
		t.Fatalf("Path = %q, want %q", got, want)
	}
	// Нормализация сохраняется: повторная загрузка уже без "~".
	reloaded, err := LoadQuiet()
	if err != nil {
		t.Fatal(err)
	}
	if got := reloaded.Sessions["demo"].Path; got != want {
		t.Fatalf("после перезагрузки Path = %q, want %q", got, want)
	}
}
