package main

// setup_config_test.go —: `godpack setup` должен сохранять
// существующий конфиг и включать Telegram на чистой установке.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func isolateSetupHome(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("GODPACK_HOME", dir)
	t.Setenv("TGTMUX_HOME", dir)
	return dir
}

func TestSetupBaseConfigFreshDefaults(t *testing.T) {
	home := isolateSetupHome(t)

	cfg, err := setupBaseConfig("1:fresh")
	if err != nil {
		t.Fatalf("setupBaseConfig: %v", err)
	}
	if !cfg.Enabled {
		t.Fatal("свежий конфиг должен включать Telegram (enabled=true)")
	}
	if cfg.BotToken != "1:fresh" {
		t.Fatalf("bot_token=%q", cfg.BotToken)
	}
	if cfg.Sessions == nil {
		t.Fatal("sessions должен быть готов к записи (/new)")
	}
	if _, err := os.Stat(filepath.Join(home, ".godpack.json")); !os.IsNotExist(err) {
		t.Fatalf("setupBaseConfig не должен писать конфиг: %v", err)
	}
}

func TestSetupBaseConfigPreservesExistingInstall(t *testing.T) {
	home := isolateSetupHome(t)
	existing := map[string]any{
		"bot_token":       "old:token",
		"chat_id":         42,
		"group_id":        -100777,
		"enabled":         true,
		"default_backend": "qwen",
		"backends":        map[string]any{"qwen": map[string]string{"ANTHROPIC_BASE_URL": "http://x"}},
		"sessions":        map[string]any{"demo": map[string]any{"topic_id": 5, "path": "/tmp/demo"}},
		"automations": []map[string]any{{
			"name":    "a1",
			"enabled": true,
			"trigger": map[string]any{"type": "time", "at": "09:00"},
			"action":  map[string]any{"type": "inject", "session": "demo", "prompt": "p"},
		}},
	}
	data, err := json.Marshal(existing)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, ".godpack.json")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}

	cfg, err := setupBaseConfig("2:new")
	if err != nil {
		t.Fatalf("setupBaseConfig: %v", err)
	}
	if cfg.BotToken != "2:new" {
		t.Fatalf("bot_token=%q", cfg.BotToken)
	}
	if cfg.ChatID != 42 || cfg.GroupID != -100777 {
		t.Fatalf("chat/group потеряны: %d/%d", cfg.ChatID, cfg.GroupID)
	}
	if cfg.Sessions["demo"] == nil {
		t.Fatal("сессия demo потеряна")
	}
	if cfg.DefaultBackend != "qwen" || cfg.Backends["qwen"] == nil {
		t.Fatal("бэкенды потеряны")
	}
	if len(cfg.Automations) != 1 {
		t.Fatalf("автоматизации потеряны: %d", len(cfg.Automations))
	}
	if !cfg.Enabled {
		t.Fatal("явный enabled=true должен сохраниться")
	}
}

func TestSetupBaseConfigKeepsDisabledToggle(t *testing.T) {
	home := isolateSetupHome(t)
	path := filepath.Join(home, ".godpack.json")
	if err := os.WriteFile(path, []byte(`{"bot_token":"old","enabled":false}`), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg, err := setupBaseConfig("2:new")
	if err != nil {
		t.Fatalf("setupBaseConfig: %v", err)
	}
	if cfg.Enabled {
		t.Fatal("пользовательский enabled=false не должен перетираться")
	}
}

func TestSetupBaseConfigRejectsCorruptConfig(t *testing.T) {
	home := isolateSetupHome(t)
	path := filepath.Join(home, ".godpack.json")
	const broken = `{"bot_token":`
	if err := os.WriteFile(path, []byte(broken), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := setupBaseConfig("2:new"); err == nil {
		t.Fatal("битый конфиг должен давать ошибку, а не молча перезаписываться")
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != broken {
		t.Fatalf("битый конфиг изменён: %q %v", data, err)
	}
}
