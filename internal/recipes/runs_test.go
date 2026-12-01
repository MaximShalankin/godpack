package recipes

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func testHome(t *testing.T) {
	t.Helper()
	t.Setenv("GODPACK_HOME", t.TempDir())
}

var testNow = time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC)

func testRecipe() Recipe {
	return Recipe{Name: "bookworm", Stages: []Stage{
		{Name: "one", Goal: "первая"},
		{Name: "two", Goal: "вторая"},
	}}
}

func TestStartCreatesRun(t *testing.T) {
	testHome(t)
	m, err := Start(testRecipe(), "/tmp/proj", "sess-1", "ds", testNow)
	if err != nil {
		t.Fatal(err)
	}
	if m.Status != RunStatusRunning || m.Project != "/tmp/proj" {
		t.Fatalf("meta: %+v", m)
	}
	if _, err := os.Stat(filepath.Join(RunDir("bookworm", m.RunID), "meta.json")); err != nil {
		t.Fatal(err)
	}
	p, err := ReadProgress("bookworm", m.RunID)
	if err != nil || len(p) != 1 || p[0].Type != ProgressStatus || p[0].Status != RunStatusRunning {
		t.Fatalf("первая запись статуса: %v %+v", err, p)
	}
}

func TestProgressRoundtrip(t *testing.T) {
	testHome(t)
	m, _ := Start(testRecipe(), "/tmp/p", "", "", testNow)
	writes := []Progress{
		{Type: ProgressStage, Stage: "one", Event: "start"},
		{Type: ProgressStage, Stage: "one", Event: "done", Note: "ок"},
		{Type: ProgressArtifact, Stage: "one", Path: "out/report.md"},
		{Type: ProgressProblem, Stage: "one", Text: "нашёл дрейф", Severity: "warn"},
	}
	for _, w := range writes {
		if err := AppendProgress("bookworm", m.RunID, w, testNow); err != nil {
			t.Fatal(err)
		}
	}
	p, err := ReadProgress("bookworm", m.RunID)
	if err != nil {
		t.Fatal(err)
	}
	if len(p) != 1+len(writes) {
		t.Fatalf("ожидалось %d записей, got %d", 1+len(writes), len(p))
	}
	if p[2].Event != "done" || p[2].Stage != "one" || p[2].Note != "ок" {
		t.Fatalf("stage done потерян: %+v", p[2])
	}
	if p[4].Severity != "warn" || p[4].Text != "нашёл дрейф" {
		t.Fatalf("problem потерян: %+v", p[4])
	}
}

func TestSetStatusClosesRun(t *testing.T) {
	testHome(t)
	m, _ := Start(testRecipe(), "/tmp/p", "", "", testNow)
	m2, err := SetStatus("bookworm", m.RunID, RunStatusDone, testNow.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if m2.Status != RunStatusDone || m2.FinishedAt == nil {
		t.Fatalf("meta после close: %+v", m2)
	}
	// повторное закрытие — ошибка
	if _, err := SetStatus("bookworm", m.RunID, RunStatusFailed, testNow); err == nil {
		t.Fatal("повторное закрытие должно падать")
	}
	// неверный статус
	m3, _ := Start(testRecipe(), "/tmp/p", "", "", testNow)
	if _, err := SetStatus("bookworm", m3.RunID, "oops", testNow); err == nil {
		t.Fatal("неизвестный статус должен падать")
	}
}

func TestListAndLastRunning(t *testing.T) {
	testHome(t)
	a, _ := Start(testRecipe(), "/tmp/p", "", "", testNow)
	older, _ := Start(testRecipe(), "/tmp/p", "", "", testNow.Add(-time.Hour))
	_, _ = SetStatus("bookworm", older.RunID, RunStatusDone, testNow)

	runs, err := ListRuns("bookworm")
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 2 || !runs[0].StartedAt.After(runs[1].StartedAt) {
		t.Fatalf("сортировка новые-сверху: %+v", runs)
	}
	lr, ok := LastRunning("bookworm")
	if !ok || lr.RunID != a.RunID {
		t.Fatalf("LastRunning: ok=%v %+v", ok, lr)
	}
	_, _ = SetStatus("bookworm", a.RunID, RunStatusFailed, testNow)
	if _, ok := LastRunning("bookworm"); ok {
		t.Fatal("живых прогонов не осталось")
	}
	// все рецепты
	all, err := ListRuns("")
	if err != nil || len(all) != 2 {
		t.Fatalf("ListRuns(\"\": %v %d", err, len(all))
	}
}

func TestCloseStaleRunning(t *testing.T) {
	testHome(t)
	stale, _ := Start(testRecipe(), "/tmp/p", "", "", testNow.Add(-48*time.Hour))
	fresh, _ := Start(testRecipe(), "/tmp/p", "", "", testNow.Add(-time.Hour))
	closed, _ := Start(testRecipe(), "/tmp/p", "", "", testNow.Add(-48*time.Hour))
	_, _ = SetStatus("bookworm", closed.RunID, RunStatusDone, testNow)

	n := CloseStaleRunning("bookworm", 24*time.Hour, testNow)
	if n != 1 {
		t.Fatalf("ожидался 1 закрытый (stale), got %d", n)
	}
	m, _ := LoadMeta("bookworm", stale.RunID)
	if m.Status != RunStatusFailed || m.FinishedAt == nil {
		t.Fatalf("stale-прогон не закрыт: %+v", m)
	}
	prog, _ := ReadProgress("bookworm", stale.RunID)
	last := prog[len(prog)-1]
	if last.Reason != "stale" {
		t.Fatalf("последняя запись должна нести reason=stale: %+v", last)
	}
	freshMeta, _ := LoadMeta("bookworm", fresh.RunID)
	if freshMeta.Status != RunStatusRunning {
		t.Fatal("свежий прогон не должен быть тронут")
	}
	// повторный вызов — закрывать больше нечего
	if n := CloseStaleRunning("bookworm", 24*time.Hour, testNow); n != 0 {
		t.Fatalf("повторный вызов закрыл %d", n)
	}
}

func TestParkUnparkLifecycle(t *testing.T) {
	testHome(t)
	m, _ := Start(testRecipe(), "/tmp/p", "sess", "", testNow)
	until := testNow.Add(2 * time.Hour)
	parked, err := Park("bookworm", m.RunID, until, testNow)
	if err != nil {
		t.Fatal(err)
	}
	if parked.State != RunStateAwaitingOwner || parked.ParkedUntil == nil || !parked.ParkedUntil.Equal(until) {
		t.Fatalf("park: %+v", parked)
	}
	if !IsParked(parked, testNow.Add(time.Hour)) {
		t.Fatal("должен быть припаркован до срока")
	}
	if IsParked(parked, until.Add(time.Minute)) {
		t.Fatal("после срока парковка не действует")
	}
	prog, _ := ReadProgress("bookworm", m.RunID)
	last := prog[len(prog)-1]
	if last.Type != ProgressParked || last.Status != "parked" || last.Until == nil {
		t.Fatalf("progress parked: %+v", last)
	}

	unparked, err := Unpark("bookworm", m.RunID, "owner answered", testNow.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if unparked.State != "" || unparked.ParkedUntil != nil {
		t.Fatalf("unpark: %+v", unparked)
	}
	// идемпотентность
	if _, err := Unpark("bookworm", m.RunID, "again", testNow); err != nil {
		t.Fatalf("повторный unpark: %v", err)
	}

	// закрытый прогон парковать нельзя
	_, _ = SetStatus("bookworm", m.RunID, RunStatusDone, testNow.Add(3*time.Hour))
	if _, err := Park("bookworm", m.RunID, until, testNow); err == nil {
		t.Fatal("парковка закрытого прогона должна падать")
	}
}

func TestCloseStaleRunningSkipsParked(t *testing.T) {
	testHome(t)
	m, _ := Start(testRecipe(), "/tmp/p", "", "", testNow.Add(-48*time.Hour))
	if _, err := Park("bookworm", m.RunID, testNow.Add(time.Hour), testNow); err != nil {
		t.Fatal(err)
	}
	if n := CloseStaleRunning("bookworm", 24*time.Hour, testNow); n != 0 {
		t.Fatalf("припаркованный прогон закрыт stale-GC: %d", n)
	}
	got, _ := LoadMeta("bookworm", m.RunID)
	if got.Status != RunStatusRunning {
		t.Fatalf("статус после stale-GC: %s", got.Status)
	}
}

func TestSetStatusClearsPark(t *testing.T) {
	testHome(t)
	m, _ := Start(testRecipe(), "/tmp/p", "", "", testNow)
	if _, err := Park("bookworm", m.RunID, testNow.Add(time.Hour), testNow); err != nil {
		t.Fatal(err)
	}
	closed, err := SetStatus("bookworm", m.RunID, RunStatusDone, testNow.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if closed.State != "" || closed.ParkedUntil != nil {
		t.Fatalf("закрытый прогон должен потерять парковку: %+v", closed)
	}
}

func TestNewRunIDShape(t *testing.T) {
	id := NewRunID(testNow)
	if len(id) != len("20060102-150405-xxxxxx") {
		t.Fatalf("формат run-id: %q", id)
	}
	if id[:8] != "20261116" {
		t.Fatalf("run-id должен начинаться с даты: %q", id)
	}
}

// TestSetStartedBy —: инициатор прогона фиксируется в meta,
// повторный вызов не перезаписывает, пустое значение — no-op.
func TestSetStartedBy(t *testing.T) {
	testHome(t)
	m, err := Start(testRecipe(), "/tmp/proj", "sess-1", "ds", testNow)
	if err != nil {
		t.Fatal(err)
	}
	if m.StartedBy != "" {
		t.Fatalf("StartedBy до установки = %q", m.StartedBy)
	}
	if err := SetStartedBy(m.Recipe, m.RunID, ""); err != nil {
		t.Fatal(err)
	}
	if err := SetStartedBy(m.Recipe, m.RunID, "session:tgtmux"); err != nil {
		t.Fatal(err)
	}
	got, err := LoadMeta(m.Recipe, m.RunID)
	if err != nil {
		t.Fatal(err)
	}
	if got.StartedBy != "session:tgtmux" {
		t.Fatalf("StartedBy = %q", got.StartedBy)
	}
	// повтор — первое значение сохраняется
	if err := SetStartedBy(m.Recipe, m.RunID, "pane:%1"); err != nil {
		t.Fatal(err)
	}
	got, _ = LoadMeta(m.Recipe, m.RunID)
	if got.StartedBy != "session:tgtmux" {
		t.Fatalf("StartedBy перезаписан: %q", got.StartedBy)
	}
}
