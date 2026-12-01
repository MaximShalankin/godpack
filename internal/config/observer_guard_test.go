package config

// observer_guard_test.go §5: observer-контур не должен
// пересекаться с владельцем (chat_id/group_id) — ни через CLI-сеттер
// (там отказ), ни через ручную правку JSON (здесь: defensive при загрузке).

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

func TestObserverChatConflict(t *testing.T) {
	cfg := &Config{ChatID: 11, GroupID: -100}
	for _, id := range []int64{11, -100} {
		if !cfg.ObserverChatConflict(id) {
			t.Fatalf("id=%d должен конфликтовать с chat_id/group_id", id)
		}
	}
	for _, id := range []int64{0, 777} {
		if cfg.ObserverChatConflict(id) {
			t.Fatalf("id=%d не должен конфликтовать", id)
		}
	}
}

func TestLoadObserverChatConflictDisabled(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GODPACK_HOME", home)
	t.Setenv("TGTMUX_HOME", home)

	write := func(observer int64) {
		data := []byte(`{"bot_token":"t","chat_id":11,"group_id":-100,"observer_chat_id":` +
			strconv.FormatInt(observer, 10) + `,"enabled":true,"config_version":1}`)
		if err := os.WriteFile(filepath.Join(home, ".godpack.json"), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// Пересечение с group_id — контур выключен в памяти, файл не тронут.
	write(-100)
	cfg, err := LoadQuiet()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ObserverChatID != 0 {
		t.Fatalf("ObserverChatID = %d, want 0 (конфликт с group_id)", cfg.ObserverChatID)
	}

	// Пересечение с chat_id — то же.
	write(11)
	cfg, err = LoadQuiet()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ObserverChatID != 0 {
		t.Fatalf("ObserverChatID = %d, want 0 (конфликт с chat_id)", cfg.ObserverChatID)
	}

	// Легитимный отдельный чат — сохраняется.
	write(777)
	cfg, err = LoadQuiet()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ObserverChatID != 777 {
		t.Fatalf("ObserverChatID = %d, want 777", cfg.ObserverChatID)
	}
}
