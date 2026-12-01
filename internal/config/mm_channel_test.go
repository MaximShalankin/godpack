package config

// mm_channel_test.go P2a: синтез/стриппинг mattermost-ref
// из SessionInfo.MMChannel и transports.mattermost.default_channel.
// Инвариант тот же, что у TG-синтеза: в память — да, на
// диск — нет; явный ref с channel id переживает Save.

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func mmTestConfig(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, ".godpack.json")
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GODPACK_HOME", dir)
	return path
}

func TestMMSynthFromMMChannel(t *testing.T) {
	path := mmTestConfig(t, `{"chat_id":1,"group_id":-100,
		"transports":{"mattermost":{"url":"http://localhost:8065","token":"x","team":"t","enabled":true}},
		"sessions":{"a":{"topic_id":42,"path":"/tmp/a","mm_channel":"town-square"}}}`)

	cfg, err := LoadTo(io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	info := cfg.Sessions["a"]
	if _, ok := info.Ref("mattermost"); !ok {
		t.Fatalf("MM-ref не синтезирован: %+v", info.Refs)
	}
	if ref, _ := info.Ref("mattermost"); ref.Channel != "town-square" || ref.Thread != "" {
		t.Fatalf("MM-ref = %+v", ref)
	}
	// TG-эквивалент тоже на месте (dual-address, §2).
	if ref, ok := info.Ref("telegram"); !ok || ref.Thread != "42" {
		t.Fatalf("TG-ref потерян: %+v", info.Refs)
	}

	// На диск синтез не пишется.
	if err := Save(cfg); err != nil {
		t.Fatal(err)
	}
	out, _ := os.ReadFile(path)
	if strings.Contains(string(out), "town-square\"") && strings.Contains(string(out), "\"refs\"") {
		t.Fatalf("MM-синтез утёк на диск:\n%s", out)
	}
	if !strings.Contains(string(out), "\"mm_channel\": \"town-square\"") {
		t.Fatalf("поле mm_channel не сохранено:\n%s", out)
	}
}

func TestMMSynthDefaultChannelFallback(t *testing.T) {
	mmTestConfig(t, `{"chat_id":1,"group_id":-100,
		"transports":{"mattermost":{"url":"http://localhost:8065","token":"x","team":"t","enabled":true,"default_channel":"general"}},
		"sessions":{
			"withown":{"topic_id":1,"path":"/tmp/w","mm_channel":"own"},
			"nodefault":{"topic_id":2,"path":"/tmp/n"},
			"explicit":{"topic_id":3,"path":"/tmp/e","refs":[{"transport":"mattermost","channel":"chan-id-123"}]}
		}}`)

	cfg, err := LoadTo(io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if ref, ok := cfg.Sessions["withown"].Ref("mattermost"); !ok || ref.Channel != "own" {
		t.Fatalf("MMChannel должен бить default: %+v", cfg.Sessions["withown"].Refs)
	}
	if ref, ok := cfg.Sessions["nodefault"].Ref("mattermost"); !ok || ref.Channel != "general" {
		t.Fatalf("default_channel не сработал: %+v", cfg.Sessions["nodefault"].Refs)
	}
	// Явный ref (channel id) не заменяется и не дублируется.
	ref, ok := cfg.Sessions["explicit"].Ref("mattermost")
	if !ok || ref.Channel != "chan-id-123" {
		t.Fatalf("явный MM-ref затёрт: %+v", cfg.Sessions["explicit"].Refs)
	}
	n := 0
	for _, r := range cfg.Sessions["explicit"].Refs {
		if r.Transport == "mattermost" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("дубликат MM-ref: %+v", cfg.Sessions["explicit"].Refs)
	}
}

func TestMMSynthNoChannelNoRef(t *testing.T) {
	mmTestConfig(t, `{"chat_id":1,"group_id":-100,
		"transports":{"mattermost":{"url":"http://localhost:8065","token":"x","team":"t","enabled":true}},
		"sessions":{"a":{"topic_id":7,"path":"/tmp/a"}}}`)

	cfg, err := LoadTo(io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := cfg.Sessions["a"].Ref("mattermost"); ok {
		t.Fatal("без MMChannel/default_channel MM-ref не синтезируется")
	}
}

// Синтез MM-ref не подавляет TG-адрес сессий с явными refs.
func TestMMSynthKeepsExplicitRefsTG(t *testing.T) {
	mmTestConfig(t, `{"chat_id":1,"group_id":-100,
		"transports":{"mattermost":{"default_channel":"general"}},
		"sessions":{"a":{"topic_id":9,"path":"/tmp/a","refs":[{"transport":"telegram","channel":"-100","thread":"9"}]}}}`)

	cfg, err := LoadTo(io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	info := cfg.Sessions["a"]
	if _, ok := info.Ref("telegram"); !ok {
		t.Fatalf("TG-ref потерян: %+v", info.Refs)
	}
	if _, ok := info.Ref("mattermost"); !ok {
		t.Fatalf("MM-ref не досыпан к явным refs: %+v", info.Refs)
	}
}
