package config

import (
	"io"
	"os"
	"path/filepath"
	"testing"
)

// : если нового конфига нет, LoadTo читает legacy
// ~/.tgtmux.json, но не перезаписывает его и не создаёт новый файл.
func TestLoadLegacyConfigReadOnly(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GODPACK_HOME", home)
	t.Setenv("TGTMUX_HOME", "")

	legacy := []byte(`{"bot_token":"legacy","sessions":{"proj":123},"enabled":true}`)
	legacyPath := filepath.Join(home, ".tgtmux.json")
	if err := os.WriteFile(legacyPath, legacy, 0o600); err != nil {
		t.Fatal(err)
	}

	cfg, err := LoadTo(io.Discard)
	if err != nil {
		t.Fatalf("LoadTo: %v", err)
	}
	if cfg.BotToken != "legacy" {
		t.Fatalf("BotToken = %q, want legacy", cfg.BotToken)
	}
	if _, ok := cfg.Sessions["proj"]; !ok {
		t.Fatalf("legacy migration produced no proj session: %+v", cfg.Sessions)
	}

	// Migration/normalization must not be persisted while the source is legacy.
	if _, err := os.Stat(filepath.Join(home, ".godpack.json")); !os.IsNotExist(err) {
		t.Fatalf("new config must not be created on legacy load, stat err=%v", err)
	}
	got, err := os.ReadFile(legacyPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(legacy) {
		t.Fatalf("legacy config was modified:\n%s", got)
	}
}

// Новый конфиг приоритетнее legacy.
func TestLoadPrefersNewConfig(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GODPACK_HOME", home)
	t.Setenv("TGTMUX_HOME", "")

	if err := os.WriteFile(filepath.Join(home, ".godpack.json"),
		[]byte(`{"bot_token":"new","config_version":1,"enabled":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".tgtmux.json"),
		[]byte(`{"bot_token":"old","config_version":1,"enabled":true}`), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg, err := LoadTo(io.Discard)
	if err != nil {
		t.Fatalf("LoadTo: %v", err)
	}
	if cfg.BotToken != "new" {
		t.Fatalf("BotToken = %q, want new", cfg.BotToken)
	}
}
