package config

// (parent-фикс): синтезированные LoadTo refs не должны
// попадать на диск при последующем Save — иначе первый же save мигрирует
// refs всех 100+ существующих сессий.

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSynthRefsNotPersistedOnSave(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".godpack.json")
	os.WriteFile(path, []byte(`{"chat_id":1,"group_id":-100,"sessions":{"a":{"topic_id":42,"path":"/tmp/a"}}}`), 0600)
	t.Setenv("GODPACK_HOME", dir)

	cfg, err := LoadTo(io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Sessions["a"].Refs) == 0 {
		t.Fatal("синтез refs не сработал")
	}
	if err := Save(cfg); err != nil {
		t.Fatal(err)
	}
	out, _ := os.ReadFile(path)
	if strings.Contains(string(out), "\"refs\"") {
		t.Fatalf("синтезированные refs утекли на диск:\n%s", out)
	}

	// Явные не-TG refs при этом сохраняются.
	cfg.Sessions["a"].Refs = []ChannelRef{{Transport: "mattermost", Channel: "chan1", Thread: "ts9"}}
	if err := Save(cfg); err != nil {
		t.Fatal(err)
	}
	out, _ = os.ReadFile(path)
	if !strings.Contains(string(out), "mattermost") {
		t.Fatalf("явный MM-ref не сохранён:\n%s", out)
	}
}
