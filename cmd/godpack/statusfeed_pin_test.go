package main

// statusfeed_pin_test.go — in.sessions.snapshot (/§10.2):
// rich-строки только при подписчиках, лёгкий индекс без слушателей,
// путь сессии в пин не отдаётся.

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/MaximShalankin/godpack/internal/pins"
	"github.com/MaximShalankin/godpack/internal/sessionview"
	"github.com/MaximShalankin/godpack/internal/statusfeed"
)

func pinTestWriter(t *testing.T) (*feedWriter, *Config, *statusfeed.Snapshot, time.Time) {
	t.Helper()
	isolateHome(t)
	at := time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)
	cfg := &Config{
		DefaultBackend: "claude",
		Backends:       map[string]map[string]string{"glm": {}, "claude": {}},
		Sessions: map[string]*SessionInfo{
			"proj/billing": {TopicID: 7, Path: "/tmp/nonexistent-billing", Backend: "glm"},
		},
	}
	w := newFeedWriter(filepath.Join(t.TempDir(), "feed.json"))
	snap := &statusfeed.Snapshot{
		GeneratedAt: at,
		Sessions: []statusfeed.SessionStatus{{
			SessionID:  "proj/billing",
			TopicID:    7,
			State:      statusfeed.StateWorking,
			StateSince: at.Add(-time.Minute),
			Backend:    "glm",
			Peak:       true,
			Signals:    statusfeed.Signals{TmuxAlive: true},
		}},
	}
	return w, cfg, snap, at
}

func TestSnapshotPinPayloadRich(t *testing.T) {
	w, cfg, snap, _ := pinTestWriter(t)

	p := w.snapshotPinPayload(cfg, snap, true)
	rows, ok := p["sessions"].([]any)
	if !ok || len(rows) != 1 {
		t.Fatalf("sessions: %T %v", p["sessions"], p["sessions"])
	}
	v, ok := rows[0].(sessionview.View)
	if !ok {
		t.Fatalf("rich-строка: %T", rows[0])
	}
	if v.Session != "proj/billing" || v.Name != "billing" || v.State != statusfeed.StateWorking {
		t.Fatalf("view: %+v", v)
	}
	if v.TopicID != 7 || v.Path != "" || v.Backend != "glm" ||
		!v.Peak || !v.TmuxAlive || v.CurrentActivity != "думает…" {
		t.Fatalf("rich-поля: %+v", v)
	}
	if p["default_backend"] != "claude" {
		t.Fatalf("default_backend=%v", p["default_backend"])
	}
	if bs, _ := p["backends"].([]string); len(bs) != 2 || bs[0] != "claude" || bs[1] != "glm" {
		t.Fatalf("backends=%v", p["backends"])
	}

	// Payload должен сериализоваться так же, как его увидит подписчик пина.
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Sessions []map[string]any `json:"sessions"`
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"metrics", "current_activity", "state", "topic_id", "tmux_alive", "last_seq"} {
		if _, ok := got.Sessions[0][key]; !ok {
			t.Errorf("в rich-строке нет %q: %s", key, raw)
		}
	}
	if _, ok := got.Sessions[0]["path"]; ok {
		t.Errorf("path не должен попадать в пин: %s", raw)
	}
}

func TestSnapshotPinPayloadLight(t *testing.T) {
	w, cfg, snap, _ := pinTestWriter(t)

	p := w.snapshotPinPayload(cfg, snap, false)
	rows, ok := p["sessions"].([]any)
	if !ok || len(rows) != 1 {
		t.Fatalf("sessions: %T %v", p["sessions"], p["sessions"])
	}
	row, ok := rows[0].(map[string]any)
	if !ok {
		t.Fatalf("light-строка: %T", rows[0])
	}
	for _, key := range []string{"session", "topic_id", "state", "since", "backend", "peak"} {
		if _, ok := row[key]; !ok {
			t.Errorf("в лёгкой строке нет %q", key)
		}
	}
	for _, key := range []string{"metrics", "current_activity", "last_result", "path", "name"} {
		if _, ok := row[key]; ok {
			t.Errorf("в лёгкой строке лишнее поле %q", key)
		}
	}
}

// TestEmitPinsSessionMetrics — in.session.metrics эмитится только при
// внешнем подписчике и только при изменении значений.
func TestEmitPinsSessionMetrics(t *testing.T) {
	isolateHome(t) // D2: pins-журнал живёт в GODPACK_HOME
	oldActive := pinsBusActive
	pinsBusActive = true
	t.Cleanup(func() { pinsBusActive = oldActive })

	w, cfg, snap, _ := pinTestWriter(t)
	w.emitPins(cfg, snap) // без подписчиков — метрик нет

	sub, err := pinsBus.Subscribe("in.session.metrics", 8)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()

	// Метрики считаются асинхронно (warm транскрипта) — ждём готовности.
	var ev pins.Event
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		w.emitPins(cfg, snap)
		if got, _ := sub.Poll(); len(got) > 0 {
			ev = got[len(got)-1]
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if ev.Pin == "" {
		t.Fatal("ожидалось событие in.session.metrics")
	}
	if ev.Session != "proj/billing" {
		t.Fatalf("session=%q", ev.Session)
	}
	p := ev.PayloadMap()
	for _, key := range []string{"actions", "tokens_in", "tokens_out", "ready", "at"} {
		if _, ok := p[key]; !ok {
			t.Errorf("в payload нет %q: %v", key, p)
		}
	}

	// Без изменений повторный тик молчит (дедуп).
	_, _ = sub.Poll()
	w.emitPins(cfg, snap)
	if got, _ := sub.Poll(); len(got) != 0 {
		t.Fatalf("повторный тик эмитил %d событий", len(got))
	}

	// Сброс дедупа имитирует изменение метрик (в тесте транскрипт пуст).
	w.lastMetrics["proj/billing"] = feedMetricsStamp{actions: -1}
	w.emitPins(cfg, snap)
	if got, _ := sub.Poll(); len(got) != 1 {
		t.Fatalf("после изменения events=%d", len(got))
	}
}

// TestEmitPinsSubscriberGate — rich-строки строятся только при внешних
// подписчиках; без них state-пин несёт лёгкий индекс.
func TestEmitPinsSubscriberGate(t *testing.T) {
	isolateHome(t) // D2: pins-журнал живёт в GODPACK_HOME
	oldActive := pinsBusActive
	pinsBusActive = true
	t.Cleanup(func() { pinsBusActive = oldActive })

	w, cfg, snap, _ := pinTestWriter(t)
	w.emitPins(cfg, snap) // без подписчиков — лёгкий кадр

	sub, err := pinsBus.Subscribe("in.sessions.snapshot", 8)
	if err != nil {
		t.Fatal(err)
	}
	sub.Poll() // replay лёгкого кадра не нужен
	w.emitPins(cfg, snap)
	events, _ := sub.Poll()
	if len(events) != 1 {
		t.Fatalf("events=%d", len(events))
	}
	row := events[0].PayloadMap()["sessions"].([]any)[0].(map[string]any)
	if _, ok := row["metrics"]; !ok {
		t.Fatalf("при подписчике ожидалась rich-строка: %v", row)
	}
	if _, ok := row["path"]; ok {
		t.Fatalf("path в пин не отдаём: %v", row)
	}
	sub.Close()

	// Подписчик ушёл — снова лёгкий индекс.
	w.emitPins(cfg, snap)
	sub2, err := pinsBus.Subscribe("in.sessions.snapshot", 8)
	if err != nil {
		t.Fatal(err)
	}
	defer sub2.Close()
	events, _ = sub2.Poll()
	if len(events) != 1 {
		t.Fatalf("replay events=%d", len(events))
	}
	row = events[0].PayloadMap()["sessions"].([]any)[0].(map[string]any)
	if _, ok := row["metrics"]; ok {
		t.Fatalf("без подписчиков ожидалась лёгкая строка: %v", row)
	}
}
