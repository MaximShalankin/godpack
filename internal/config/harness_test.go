package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadExpandsGenericHarnessPaths(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GODPACK_HOME", home)
	t.Setenv("TGTMUX_HOME", home)
	raw := `{"harness":{"generic":{"bin":"~/bin/codex","args":["--oss"],"ready_regex":"ready","transcript_dir":"~/.codex/sessions"}}}`
	if err := os.WriteFile(Path(), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadQuiet()
	if err != nil {
		t.Fatal(err)
	}
	g := cfg.Harness.Generic
	if g.Bin != filepath.Join(home, "bin", "codex") {
		t.Fatalf("bin=%q", g.Bin)
	}
	if g.TranscriptDir != filepath.Join(home, ".codex", "sessions") {
		t.Fatalf("transcript_dir=%q", g.TranscriptDir)
	}
	// Bare-имя бинаря не должно превращаться в путь.
	raw = `{"harness":{"generic":{"bin":"codex","ready_regex":"ready"}}}`
	if err := os.WriteFile(Path(), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err = LoadQuiet()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Harness.Generic.Bin != "codex" {
		t.Fatalf("bare bin=%q", cfg.Harness.Generic.Bin)
	}
}
