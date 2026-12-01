package claudecode

// trust_test.go — MarkTrusted пишет и логический, и resolved-путь
// (2026-11-10: /tmp → /private/tmp, иначе trust-диалог всё равно
// появляется и Enter убивает сессию).

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestMarkTrustedWritesResolvedPath(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	real := filepath.Join(home, "real")
	if err := os.MkdirAll(real, 0755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(home, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if err := MarkTrusted(link); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(home, ".claude.json"))
	if err != nil {
		t.Fatal(err)
	}
	var root struct {
		Projects map[string]map[string]any `json:"projects"`
	}
	if err := json.Unmarshal(raw, &root); err != nil {
		t.Fatal(err)
	}
	resolved, err := filepath.EvalSymlinks(real)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{link, resolved} {
		if v, _ := root.Projects[key]["hasTrustDialogAccepted"].(bool); !v {
			t.Errorf("%s: trust не записан (%v)", key, root.Projects)
		}
	}
}
