package config

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadNormalizesAbsoluteLikeSessionKey(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GODPACK_HOME", home)
	t.Setenv("TGTMUX_HOME", home)
	key := strings.TrimPrefix(home, "/") + "/proj"
	raw, _ := json.Marshal(map[string]any{
		"sessions": map[string]any{
			key: map[string]any{"topic_id": 1, "path": filepath.Join(home, "proj")},
		},
	})
	if err := os.WriteFile(Path(), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadQuiet()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Sessions["proj"] == nil {
		t.Fatalf("key %q not normalized: sessions=%v", key, cfg.Sessions)
	}
	if _, stale := cfg.Sessions[key]; stale {
		t.Fatalf("old key %q still present", key)
	}
}

func TestLoadWarnsOnDuplicateSessionPath(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GODPACK_HOME", home)
	t.Setenv("TGTMUX_HOME", home)
	path := filepath.Join(home, "proj")
	raw, _ := json.Marshal(map[string]any{
		"sessions": map[string]any{
			"a": map[string]any{"topic_id": 1, "path": path},
			"b": map[string]any{"topic_id": 2, "path": path},
		},
	})
	if err := os.WriteFile(Path(), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if _, err := LoadTo(&buf); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "share path") || !strings.Contains(buf.String(), "route nondeterministically") {
		t.Fatalf("no duplicate-path warning: %s", buf.String())
	}
}

// С1: рецепт-сессия — законный сожитель пути, warning молчит.
func TestLoadSilentOnRecipeSessionPathShare(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GODPACK_HOME", home)
	t.Setenv("TGTMUX_HOME", home)
	path := filepath.Join(home, "proj")
	raw, _ := json.Marshal(map[string]any{
		"sessions": map[string]any{
			"main":     map[string]any{"topic_id": 1, "path": path},
			"bookworm": map[string]any{"topic_id": 2, "path": path, "recipe": "bookworm"},
		},
	})
	if err := os.WriteFile(Path(), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if _, err := LoadTo(&buf); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(buf.String(), "share path") {
		t.Fatalf("recipe-сессия не должна давать warning: %s", buf.String())
	}
}
