package main

// cmd_table_observer_test.go §5: `godpack config
// observer-chat <id>` отклоняет id, совпадающий с chat_id/group_id
// (observer-гейт входящих раньше owner-гейта — пересечение глушит
// владельца). При отказе конфиг не пишется.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSetObserverChatRejectsOwnerChats(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GODPACK_HOME", home)
	t.Setenv("TGTMUX_HOME", home)

	cfg := &Config{ChatID: 11, GroupID: -100}

	for _, value := range []string{"-100", "11"} {
		if _, err := setObserverChat(cfg, value); err == nil {
			t.Fatalf("observer-chat %s: want reject", value)
		} else if !strings.Contains(err.Error(), "observer-chat") {
			t.Fatalf("observer-chat %s: unexpected error: %v", value, err)
		}
		if cfg.ObserverChatID != 0 {
			t.Fatalf("observer-chat %s: конфиг в памяти изменён: %d", value, cfg.ObserverChatID)
		}
	}
	// Отказ не пишет файл.
	if _, err := os.Stat(filepath.Join(home, ".godpack.json")); !os.IsNotExist(err) {
		t.Fatalf("конфиг не должен быть записан при отказе: %v", err)
	}

	// Легитимный отдельный чат — принимается и сохраняется.
	id, err := setObserverChat(cfg, "777")
	if err != nil || id != 777 {
		t.Fatalf("observer-chat 777: id=%d err=%v", id, err)
	}
	if cfg.ObserverChatID != 777 {
		t.Fatalf("ObserverChatID = %d, want 777", cfg.ObserverChatID)
	}
	if _, err := os.Stat(filepath.Join(home, ".godpack.json")); err != nil {
		t.Fatalf("конфиг должен быть записан: %v", err)
	}

	// off — отключение работает и при пустом observer.
	if id, err := setObserverChat(cfg, "off"); err != nil || id != 0 {
		t.Fatalf("observer-chat off: id=%d err=%v", id, err)
	}
}
