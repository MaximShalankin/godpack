package main

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/MaximShalankin/godpack/internal/statusfeed"
)

// F3 T1: табличный тест классификатора — каждая строка таблицы 7.2
// (docs/status-feed-v1.md). Приоритет: question > error; busy=1&draft=1 →
// working; tmux мертва → done независимо от остального.
func TestClassifyFeedStateTable(t *testing.T) {
	cases := []struct {
		name string
		sig  statusfeed.Signals
		want statusfeed.State
	}{
		// 1. pending доминирует над всем
		{"question", statusfeed.Signals{TmuxAlive: true, BusyAgeS: 5, Pending: true, Draft: true, APIError: true}, statusfeed.StateQuestion},
		{"question even when tmux dead", statusfeed.Signals{TmuxAlive: false, BusyAgeS: -1, Pending: true}, statusfeed.StateQuestion},
		// 2. свежая ошибка API
		{"error", statusfeed.Signals{TmuxAlive: true, BusyAgeS: 5, APIError: true}, statusfeed.StateError},
		{"error over working", statusfeed.Signals{TmuxAlive: true, BusyAgeS: 1, APIError: true, Draft: true}, statusfeed.StateError},
		// 3. busy fresh → working (draft при busy не перевешивает)
		{"working", statusfeed.Signals{TmuxAlive: true, BusyAgeS: 42}, statusfeed.StateWorking},
		{"working with draft", statusfeed.Signals{TmuxAlive: true, BusyAgeS: 42, Draft: true}, statusfeed.StateWorking},
		{"working boundary 179s", statusfeed.Signals{TmuxAlive: true, BusyAgeS: 179}, statusfeed.StateWorking},
		// 4. busy протух, есть черновик
		{"draft", statusfeed.Signals{TmuxAlive: true, BusyAgeS: 180, Draft: true}, statusfeed.StateDraft},
		{"draft no busy marker", statusfeed.Signals{TmuxAlive: true, BusyAgeS: -1, Draft: true}, statusfeed.StateDraft},
		// 5. жива, ничего нет
		{"idle", statusfeed.Signals{TmuxAlive: true, BusyAgeS: 180}, statusfeed.StateIdle},
		{"idle no markers", statusfeed.Signals{TmuxAlive: true, BusyAgeS: -1}, statusfeed.StateIdle},
		// 6. tmux мертва
		{"done", statusfeed.Signals{TmuxAlive: false, BusyAgeS: 5}, statusfeed.StateDone},
		{"done no markers", statusfeed.Signals{TmuxAlive: false, BusyAgeS: -1}, statusfeed.StateDone},
	}
	for _, c := range cases {
		if got := classifyFeedState(c.sig); got != c.want {
			t.Errorf("%s: classify(%+v) = %s, want %s", c.name, c.sig, got, c.want)
		}
	}
}

// F3 T1: state_since стабилен между тиками без смены состояния и
// перескакивает при смене; done вытесняется через 24 ч (правило полноты).
func TestFeedWriterStateSinceAndEviction(t *testing.T) {
	name := "__feedtest_since__"
	cfg := &Config{Sessions: map[string]*SessionInfo{name: {TopicID: 1}}}
	dir := t.TempDir()
	w := newFeedWriter(filepath.Join(dir, "status.json"))

	t0 := time.Now()
	w.now = func() time.Time { return t0 }
	snap1, _ := w.buildSnapshot(cfg)
	if len(snap1.Sessions) != 1 {
		t.Fatalf("want 1 session, got %d", len(snap1.Sessions))
	}
	// tmux-сессии нет → done.
	if snap1.Sessions[0].State != statusfeed.StateDone {
		t.Fatalf("want done, got %s", snap1.Sessions[0].State)
	}

	// Тик через час без смены состояния — since не дёргается.
	t1 := t0.Add(time.Hour)
	w.now = func() time.Time { return t1 }
	snap2, _ := w.buildSnapshot(cfg)
	if !snap2.Sessions[0].StateSince.Equal(snap1.Sessions[0].StateSince) {
		t.Errorf("state_since must be stable: %v → %v",
			snap1.Sessions[0].StateSince, snap2.Sessions[0].StateSince)
	}

	// done старше 24 ч — сессия вытесняется из снимка (но не из памяти).
	t2 := t0.Add(25 * time.Hour)
	w.now = func() time.Time { return t2 }
	snap3, missing := w.buildSnapshot(cfg)
	if len(snap3.Sessions) != 0 {
		t.Errorf("evicted done must leave snapshot, got %d sessions", len(snap3.Sessions))
	}
	if len(missing) != 0 {
		t.Errorf("legally evicted done must NOT count as missing: %v", missing)
	}
}

// F3 T1: пустой снимок при непустом реестре не публикуется — файл не
// появляется / не перезаписывается.
func TestFeedWriterEmptyGuard(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "status.json")
	w := newFeedWriter(path)

	empty := &statusfeed.Snapshot{SchemaVersion: 1, GeneratedAt: time.Now()}
	if err := w.publish(empty, 86); err == nil {
		t.Fatal("empty snapshot with non-empty registry must not publish")
	}
	if _, err := os.Stat(path); err == nil {
		t.Fatal("file must not appear after rejected publish")
	}

	// Пустой реестр + пустой снимок — легально (флот не настроен).
	if err := w.publish(empty, 0); err != nil {
		t.Fatalf("empty registry: %v", err)
	}
}

// F3 T1: атомарность — читатель в цикле во время 200 публикаций никогда не
// видит частичный/битый JSON.
func TestFeedWriterAtomicRace(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "status.json")
	w := newFeedWriter(path)
	cfg := &Config{Sessions: map[string]*SessionInfo{"__feedtest_race__": {TopicID: 7}}}

	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
			}
			data, err := os.ReadFile(path)
			if err != nil {
				continue // файл ещё не появился — ок
			}
			if _, err := statusfeed.ValidateSnapshot(data); err != nil {
				t.Errorf("reader saw invalid snapshot: %v", err)
				return
			}
		}
	}()

	for i := 0; i < 200; i++ {
		w.tick(cfg)
	}
	close(stop)
	wg.Wait()
}

// F3 T1/T2: полнота — каждая сессия реестра в снимке (set-compare), числа
// сходятся; расхождение состава → один алерт на смену, без спама.
func TestFeedWriterCompleteness(t *testing.T) {
	dir := t.TempDir()
	w := newFeedWriter(filepath.Join(dir, "status.json"))
	var alerts []string
	w.alert = func(text string) { alerts = append(alerts, text) }

	cfg := &Config{Sessions: map[string]*SessionInfo{
		"__feedtest_a__": {TopicID: 1},
		"__feedtest_b__": {TopicID: 2},
	}}
	snap, missing := w.buildSnapshot(cfg)
	if len(missing) != 0 {
		t.Fatalf("unexpected missing: %v", missing)
	}
	// Два независимых числа обязаны сойтись.
	if len(snap.Sessions) != len(cfg.Sessions) {
		t.Fatalf("snapshot %d sessions vs registry %d", len(snap.Sessions), len(cfg.Sessions))
	}
	present := map[string]bool{}
	for _, s := range snap.Sessions {
		present[s.SessionID] = true
	}
	for name := range cfg.Sessions {
		if !present[name] {
			t.Errorf("registry session %q absent from snapshot", name)
		}
	}

	// Без расхождения алертов быть не должно — ни на первом, ни на втором тике.
	w.tick(cfg)
	w.tick(cfg)
	if len(alerts) != 0 {
		t.Errorf("no mismatch → no alerts, got: %v", alerts)
	}
}

// Снимок проходит собственный валидатор контракта (F0) — writer и
// валидатор не расходятся.
func TestFeedWriterSnapshotValidates(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "status.json")
	w := newFeedWriter(path)
	cfg := &Config{Sessions: map[string]*SessionInfo{"__feedtest_v__": {TopicID: 3}}}
	w.tick(cfg)

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	snap, err := statusfeed.ValidateSnapshot(data)
	if err != nil {
		t.Fatalf("published snapshot fails contract validation: %v", err)
	}
	if snap.Sessions[0].State != statusfeed.StateDone {
		t.Errorf("nonexistent tmux session must classify as done, got %s", snap.Sessions[0].State)
	}
}

func TestFeedShouldPublishIgnoresTelegramEnabled(t *testing.T) {
	cfg := &Config{Enabled: false, Sessions: map[string]*SessionInfo{"s": {}}}
	if !feedShouldPublish(cfg) {
		t.Fatal("feed must publish when Telegram enabled=false")
	}
	if feedShouldPublish(&Config{Enabled: true}) {
		t.Fatal("empty registry must not publish")
	}
}
