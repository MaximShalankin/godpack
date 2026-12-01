package config

import (
	"crypto/md5"
	"os"
	"testing"
)

// : LoadTo синтезирует refs в памяти ({telegram, GroupID,
// TopicID}) для сессий без refs; файл конфига при этом НЕ меняется
// (правило «Защита конфига»: загрузка не пишет).
func TestLoadSynthesizesRefsInMemoryOnly(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GODPACK_HOME", home)
	t.Setenv("TGTMUX_HOME", home)
	raw := `{
	  "config_version": 1,
	  "group_id": -100123,
	  "sessions": {
	    "alpha": {"topic_id": 11, "path": "/tmp/alpha"},
	    "beta":  {"topic_id": 0, "path": "/tmp/beta"},
	    "gamma": {"topic_id": 33, "path": "/tmp/gamma",
	              "refs": [{"transport":"telegram","channel":"-100123","thread":"33"},
	                       {"transport":"mattermost","channel":"town","thread":"t42"}]}
	  }
	}`
	if err := os.WriteFile(Path(), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	before := md5.Sum(mustRead(t, Path()))

	cfg, err := LoadQuiet()
	if err != nil {
		t.Fatal(err)
	}

	// alpha: синтезирован telegram-эквивалент.
	alpha := cfg.Sessions["alpha"]
	if len(alpha.Refs) != 1 {
		t.Fatalf("alpha: refs=%+v, want 1 синтезированный", alpha.Refs)
	}
	want := ChannelRef{Transport: "telegram", Channel: "-100123", Thread: "11"}
	if alpha.Refs[0] != want {
		t.Errorf("alpha: ref=%+v, want %+v", alpha.Refs[0], want)
	}

	// beta без топика: синтез тоже есть (Thread "0"), числовая
	// семантика не меняется.
	if ref, ok := betaRef(cfg); !ok || ref.Thread != "0" || ref.Channel != "-100123" {
		t.Errorf("beta: ref=%+v ok=%v, want {telegram,-100123,0}", ref, ok)
	}

	// gamma: сохранённые refs не тронуты (никакого дублирования
	// telegram-записи поверх существующих).
	gamma := cfg.Sessions["gamma"]
	if len(gamma.Refs) != 2 {
		t.Fatalf("gamma: refs=%+v, want исходные 2", gamma.Refs)
	}
	if r, _ := gamma.Ref("mattermost"); r.Thread != "t42" || r.Channel != "town" {
		t.Errorf("gamma mattermost: %+v", r)
	}

	after := mustRead(t, Path())
	if md5.Sum(after) != before {
		t.Fatalf("конфиг перезаписан загрузкой (правило «Защита конфига»)")
	}
}

// Идемпотентность синтеза: повторный SynthesizeRefs не растит refs.
func TestSynthesizeRefsIdempotent(t *testing.T) {
	cfg := &Config{GroupID: 42, Sessions: map[string]*SessionInfo{
		"a": {TopicID: 7},
	}}
	SynthesizeRefs(cfg)
	SynthesizeRefs(cfg)
	if n := len(cfg.Sessions["a"].Refs); n != 1 {
		t.Fatalf("refs после повторного синтеза = %d, want 1", n)
	}
}

func betaRef(cfg *Config) (ChannelRef, bool) {
	return cfg.Sessions["beta"].Ref("telegram")
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
