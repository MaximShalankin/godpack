package sessions

import (
	"crypto/md5"
	"os"
	"strconv"
	"testing"

	tconfig "github.com/MaximShalankin/godpack/internal/config"
)

// : ByTopic — обёртка над ByAddress; для telegram refs
// зеркалит TopicID. Инвариант §1: две модели адреса не расходятся.
func TestByTopicByAddressEquivalence(t *testing.T) {
	cfg := &tconfig.Config{GroupID: -100500}
	cfg.Sessions = map[string]*tconfig.SessionInfo{
		"alpha": {TopicID: 11},
		"beta":  {TopicID: 22},
		"none":  {TopicID: 0},
	}
	// Как после LoadTo-синтеза…
	tconfig.SynthesizeRefs(cfg)
	// …и без него (ручной конфиг) — оба пути обязаны совпадать.
	for _, variant := range []string{"synthesized", "manual"} {
		if variant == "manual" {
			for _, info := range cfg.Sessions {
				info.Refs = nil
			}
		}
		for topic := int64(-1); topic <= 30; topic++ {
			byTopic := ByTopic(cfg, topic)
			byAddress := ByAddress(cfg, "telegram", "", strconv.FormatInt(topic, 10))
			// Топик 0 легаси-кодом не запрашивается, а сессий без топика
			// может быть несколько — совпадение достаточно проверить для
			// ненулевых тем.
			if topic == 0 && byTopic != "" {
				continue
			}
			if byTopic != byAddress {
				t.Fatalf("%s: topic=%d ByTopic=%q ByAddress=%q", variant, topic, byTopic, byAddress)
			}
		}
		if ByTopic(cfg, 11) != "alpha" || ByTopic(cfg, 22) != "beta" || ByTopic(cfg, 33) != "" {
			t.Fatalf("%s: ByTopic сломан", variant)
		}
	}
}

// ByAddress различает транспорты и каналы; пустой channel — wildcard.
func TestByAddressTransportChannel(t *testing.T) {
	cfg := &tconfig.Config{GroupID: 7}
	cfg.Sessions = map[string]*tconfig.SessionInfo{
		"tg": {TopicID: 5},
		"mm": {Refs: []tconfig.ChannelRef{
			{Transport: "mattermost", Channel: "town", Thread: "t42"},
		}},
	}
	if got := ByAddress(cfg, "mattermost", "town", "t42"); got != "mm" {
		t.Errorf("mattermost exact = %q, want mm", got)
	}
	if got := ByAddress(cfg, "Mattermost", "town", "t42"); got != "mm" {
		t.Errorf("transport case-insensitive = %q, want mm", got)
	}
	if got := ByAddress(cfg, "mattermost", "other", "t42"); got != "" {
		t.Errorf("чужой канал = %q, want \"\"", got)
	}
	if got := ByAddress(cfg, "telegram", "", "5"); got != "tg" {
		t.Errorf("telegram wildcard channel = %q, want tg", got)
	}
	if got := ByAddress(cfg, "telegram", "7", "5"); got != "tg" {
		t.Errorf("telegram точный канал = %q, want tg", got)
	}
	if got := ByAddress(cfg, "slack", "", "5"); got != "" {
		t.Errorf("slack = %q, want \"\"", got)
	}
}

// RefFor — исходящая резолюция: сохранённый ref приоритетнее синтеза;
// отсутствующий транспорт — ok=false (unsupported, не имитируем).
func TestRefFor(t *testing.T) {
	cfg := &tconfig.Config{GroupID: -100}
	mm := &tconfig.SessionInfo{Refs: []tconfig.ChannelRef{
		{Transport: "mattermost", Channel: "town", Thread: "t9"},
	}}
	if ref, ok := RefFor(cfg, mm, "mattermost"); !ok || ref.Channel != "town" {
		t.Errorf("mattermost = %+v ok=%v", ref, ok)
	}
	if _, ok := RefFor(cfg, mm, "telegram"); ok {
		t.Error("telegram у mm-сессии: want ok=false (не имитируем)")
	}
	plain := &tconfig.SessionInfo{TopicID: 3}
	if ref, ok := RefFor(cfg, plain, "telegram"); !ok || ref.Thread != "3" || ref.Channel != "-100" {
		t.Errorf("синтез = %+v ok=%v", ref, ok)
	}
	if _, ok := RefFor(cfg, nil, "telegram"); ok {
		t.Error("nil info: want ok=false")
	}
}

// Критерий: на копии РЕАЛЬНОГО ~/.godpack.json каждая
// сессия резолвится в telegram-ref, эквивалентный прежнему TopicID
// (ByTopic ↔ ByAddress), и файл не меняется (md5). Opt-in:
// GODPACK_TEST_REAL_CONFIG=<путь к живому конфигу>.
func TestRealConfigRefEquivalence(t *testing.T) {
	src := os.Getenv("GODPACK_TEST_REAL_CONFIG")
	if src == "" {
		t.Skip("нужен GODPACK_TEST_REAL_CONFIG=<путь к копии реального конфига>")
	}
	raw, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GODPACK_HOME", home)
	t.Setenv("TGTMUX_HOME", home)
	if err := os.WriteFile(tconfig.Path(), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := tconfig.LoadQuiet()
	if err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(tconfig.Path())
	if err != nil {
		t.Fatal(err)
	}
	if md5.Sum(after) != md5.Sum(raw) {
		t.Fatal("конфиг перезаписан загрузкой")
	}
	checked := 0
	for name, info := range cfg.Sessions {
		if info == nil || info.TopicID == 0 {
			continue
		}
		checked++
		ref, ok := RefFor(cfg, info, "telegram")
		if !ok {
			t.Errorf("%s: нет telegram-ref", name)
			continue
		}
		if ref.Thread != strconv.FormatInt(info.TopicID, 10) {
			t.Errorf("%s: ref.Thread=%q, TopicID=%d (зеркало нарушено)", name, ref.Thread, info.TopicID)
		}
		if got := ByAddress(cfg, "telegram", "", ref.Thread); got != name && got != "" {
			t.Errorf("%s: ByAddress -> %q", name, got)
		}
		if ByTopic(cfg, info.TopicID) != ByAddress(cfg, "telegram", "", strconv.FormatInt(info.TopicID, 10)) {
			t.Errorf("%s: ByTopic ≠ ByAddress", name)
		}
	}
	// Защита от вакуумного прохождения: конфиг без проверенных сессий —
	// не доказательство эквивалентности.
	if checked == 0 {
		t.Fatal("в конфиге нет сессий с topic_id — тест ничего не проверил")
	}
	t.Logf("проверено сессий: %d из %d", checked, len(cfg.Sessions))
}
