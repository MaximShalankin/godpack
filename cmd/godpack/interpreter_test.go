package main

// Контракт интерпретатора (конфиг-дефолты, триггеры, очередь, статистика,
// ollama-клиент) тестируется в internal/interp. Здесь — то, что осталось в
// main: загрузка конфига, ротация listener-лога и keep-alive-обвязка.

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestLoadConfigWithInterpreter(t *testing.T) {
	// Правило CLAUDE.md: тесты с конфигом — только с подменой HOME на tmp dir.
	home := isolateHome(t)

	cfgJSON := `{
		"bot_token": "x", "chat_id": 1, "enabled": true,
		"sessions": {"s": {"topic_id": 5, "path": "/tmp/s"}},
		"interpreter": {"enabled": true, "model": "qwen3.5:0.8b", "temperature": 0.8}
	}`
	if err := os.WriteFile(filepath.Join(home, ".godpack.json"), []byte(cfgJSON), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := loadConfig()
	if err != nil {
		t.Fatalf("loadConfig: %v", err)
	}
	if !cfg.Interpreter.Enabled || cfg.Interpreter.Model != "qwen3.5:0.8b" || cfg.Interpreter.Temperature != 0.8 {
		t.Errorf("interpreter config not parsed: %+v", cfg.Interpreter)
	}
	if len(cfg.Sessions) != 1 {
		t.Errorf("sessions parsed wrong: %+v", cfg.Sessions)
	}
}

func TestRotateLogFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "big.log")
	// маленький файл — не трогаем
	os.WriteFile(path, []byte("small"), 0600)
	if rotateLogFile(path, 100) {
		t.Error("small file must not rotate")
	}
	// большой — переименовываем в .1
	os.WriteFile(path, bytes.Repeat([]byte("x"), 200), 0600)
	if !rotateLogFile(path, 100) {
		t.Error("big file must rotate")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Error("original must be gone after rotate")
	}
	if data, err := os.ReadFile(path + ".1"); err != nil || len(data) != 200 {
		t.Errorf(".1 file wrong: %v, len=%d", err, len(data))
	}
}

func TestInterpWarmupOnceDisabled(t *testing.T) {
	// Выключенный интерпретатор не должен дёргать ollama (no-op).
	interpWarmupOnce(&Config{})
	interpWarmupOnce(nil)
}

func TestBotCommandsNoDuplicates(t *testing.T) {
	seen := map[string]bool{}
	for _, c := range botCommands() {
		if seen[c.Command] {
			t.Errorf("duplicate bot command in menu: %q", c.Command)
		}
		seen[c.Command] = true
		if c.Description == "" {
			t.Errorf("bot command %q has empty description", c.Command)
		}
	}
	if !seen["interp"] {
		t.Error("/interp must be present in the command menu")
	}
}
