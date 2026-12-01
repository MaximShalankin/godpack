package generic

import (
	"strings"
	"testing"
)

func TestNewProfileValidation(t *testing.T) {
	if _, err := NewProfile("", nil, "x", "", nil, ""); err == nil {
		t.Fatal("empty bin must fail")
	}
	if _, err := NewProfile("codex --oss", nil, "x", "", nil, ""); err == nil {
		t.Fatal("bin with spaces must fail")
	}
	if _, err := NewProfile("codex", nil, "", "", nil, ""); err == nil {
		t.Fatal("empty ready_regex must fail")
	}
	if _, err := NewProfile("codex", nil, "(", "", nil, ""); err == nil {
		t.Fatal("bad ready_regex must fail")
	}
	if _, err := NewProfile("codex", nil, "x", "(", nil, ""); err == nil {
		t.Fatal("bad startup_regex must fail")
	}
}

func TestProfileCommandAndMatches(t *testing.T) {
	p, err := NewProfile("codex", []string{"--oss", "-m", "qwen"}, `Ctrl\+T transcript`, `Press Enter to continue`, nil, "~/.codex/sessions")
	if err != nil {
		t.Fatal(err)
	}
	if got := p.CommandLine(); len(got) != 4 || got[0] != "codex" || got[3] != "qwen" {
		t.Fatalf("command=%v", got)
	}
	if !p.ReadyMatches(" ⏎ send   Ctrl+J newline   Ctrl+T transcript   Ctrl+C quit") {
		t.Fatal("ready footer not matched")
	}
	if p.ReadyMatches("> SPIKE_OK") {
		t.Fatal("transcript must not look ready without footer")
	}
	if !p.StartupMatches("Press Enter to continue") {
		t.Fatal("startup dialog not matched")
	}
	if len(p.StartupKeys) != 1 || p.StartupKeys[0] != "Enter" {
		t.Fatalf("default startup keys=%v", p.StartupKeys)
	}
}

func TestHarnessHealth(t *testing.T) {
	p, err := NewProfile("sh", nil, "x", "", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	h := Harness{Profile: p}
	if h.Name() != "generic" || h.Detect() == "" || h.Health() != nil {
		t.Fatalf("health=%v detect=%q", h.Health(), h.Detect())
	}
	bad := Harness{Profile: Profile{Bin: "definitely-not-installed-xyz", Ready: p.Ready}}
	if bad.Detect() != "" || bad.Health() == nil {
		t.Fatal("missing binary must be unhealthy")
	}
	dir := h.TranscriptDir("")
	if dir != "" {
		t.Fatalf("dir=%q", dir)
	}
}

func TestTranscriptDirTilde(t *testing.T) {
	t.Setenv("HOME", "/tmp/gp-home")
	p, err := NewProfile("sh", nil, "x", "", nil, "~/.codex/sessions")
	if err != nil {
		t.Fatal(err)
	}
	got := Harness{Profile: p}.TranscriptDir("")
	if !strings.HasSuffix(got, "/.codex/sessions") || strings.HasPrefix(got, "~") {
		t.Fatalf("dir=%q", got)
	}
}
