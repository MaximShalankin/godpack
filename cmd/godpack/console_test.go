package main

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/MaximShalankin/godpack/internal/statusfeed"
)

func consoleTestSnapshot(t *testing.T) *statusfeed.Snapshot {
	t.Helper()
	data, err := os.ReadFile("../../internal/statusfeed/testdata/valid.json")
	if err != nil {
		t.Fatal(err)
	}
	snap, err := statusfeed.ValidateSnapshot(data)
	if err != nil {
		t.Fatal(err)
	}
	return snap
}

// F5 T1: attention-first сортировка — question выше working, working выше
// done, unknown выше working (ранги таблицы 7.2).
func TestConsoleSorting(t *testing.T) {
	rows := buildRows(consoleTestSnapshot(t), time.Now())
	if len(rows) != 4 {
		t.Fatalf("want 4 rows, got %d", len(rows))
	}
	want := []statusfeed.State{
		statusfeed.StateQuestion, statusfeed.StateUnknown,
		statusfeed.StateWorking, statusfeed.StateDone,
	}
	for i, w := range want {
		if rows[i].State != w {
			t.Errorf("row %d: state=%s, want %s", i, rows[i].State, w)
		}
	}
}

// F5 T1: C2 — 15 срочных при 12 видимых строках: счётчик «+3 срочных
// скрыто» в кадре, страницы посчитаны.
func TestConsoleHiddenUrgentCounter(t *testing.T) {
	snap := &statusfeed.Snapshot{SchemaVersion: 1, GeneratedAt: time.Now()}
	for i := 0; i < 15; i++ {
		snap.Sessions = append(snap.Sessions, statusfeed.SessionStatus{
			SessionID:  "s" + strings.Repeat("x", 1) + string(rune('a'+i)),
			State:      statusfeed.StateQuestion,
			StateSince: time.Now(),
		})
	}
	res := statusfeed.ReadResult{Snapshot: snap, Status: statusfeed.ReadOK}
	// height=16 → pageRows=12.
	frame, pages := renderConsole(res, 100, 16, 0, time.Now())
	if pages != 2 {
		t.Errorf("want 2 pages, got %d", pages)
	}
	if !strings.Contains(frame, "+3 срочных скрыто") {
		t.Errorf("hidden urgent counter missing:\n%s", frame)
	}
	if !strings.Contains(frame, "стр 1/2") {
		t.Errorf("page indicator missing:\n%s", frame)
	}
	// Страница 2: видны 3 срочные, 12 — на другой странице, счётчик честно
	// показывает ВСЕ скрытые срочные (C2 — оператор всегда знает итог).
	frame2, _ := renderConsole(res, 100, 16, 1, time.Now())
	if !strings.Contains(frame2, "+12 срочных скрыто") {
		t.Errorf("page 2 must count urgent on other pages:\n%s", frame2)
	}
}

// F5 T1: сводка C1 — счётчики сходятся с числом строк снимка.
func TestConsoleSummaryC1(t *testing.T) {
	snap := consoleTestSnapshot(t)
	line := summaryLine(snap)
	if !strings.Contains(line, "всего 4") {
		t.Errorf("summary must count all snapshot sessions: %s", line)
	}
	if !strings.Contains(line, "question:1") || !strings.Contains(line, "done:1") {
		t.Errorf("summary must break down states: %s", line)
	}
}

// F5 T1/T2: отказ фиды — invalid/dead показывают плашку с причиной, а не
// пустой экран; stale — жёлтая плашка с возрастом, кадр рендерится.
func TestConsoleFeedFailure(t *testing.T) {
	now := time.Now()
	invalid := statusfeed.ReadResult{Status: statusfeed.ReadInvalid, Reason: "фида недоступна: нет файла"}
	frame, _ := renderConsole(invalid, 100, 24, 0, now)
	if !strings.Contains(frame, "ФИДА НЕДОСТУПНА") || !strings.Contains(frame, "нет файла") {
		t.Errorf("invalid must show reason:\n%s", frame)
	}

	snap := consoleTestSnapshot(t)
	dead := statusfeed.ReadResult{Snapshot: snap, Status: statusfeed.ReadDead, Age: 10 * time.Minute}
	frame, _ = renderConsole(dead, 100, 24, 0, now)
	if !strings.Contains(frame, "МЁРТВЫЕ") {
		t.Errorf("dead must show plaque:\n%s", frame)
	}

	stale := statusfeed.ReadResult{Snapshot: snap, Status: statusfeed.ReadStale, Age: 45 * time.Second}
	frame, _ = renderConsole(stale, 100, 24, 0, now)
	if !strings.Contains(frame, "устарели") || !strings.Contains(frame, "45s") {
		t.Errorf("stale must show age:\n%s", frame)
	}
	if !strings.Contains(frame, "chess_sim") {
		t.Errorf("stale frame must still render rows:\n%s", frame)
	}
}

// F5 T1: длинный session_id обрезается, строка не шире терминала
// (грубая проверка: ANSI-коды не считаем, но рун не больше width).
func TestConsoleRowWidth(t *testing.T) {
	if got := cutRunes("home/user/projects/demo", 12); len([]rune(got)) > 12 {
		t.Errorf("cutRunes overflow: %q", got)
	}
	if cutRunes("short", 12) != "short" {
		t.Error("short string must pass through")
	}
}

// F8: replay-кадр помечается в шапке, конец записи — отдельной пометкой.
func TestConsoleReplayPlaque(t *testing.T) {
	snap := consoleTestSnapshot(t)
	now := time.Now()
	res := statusfeed.ReadResult{Snapshot: snap, Status: statusfeed.ReadOK, Replay: true}
	frame, _ := renderConsole(res, 100, 24, 0, now)
	if !strings.Contains(frame, "REPLAY") {
		t.Errorf("replay plaque missing:\n%s", frame)
	}
	res.ReplayEnded = true
	frame, _ = renderConsole(res, 100, 24, 0, now)
	if !strings.Contains(frame, "конец записи") {
		t.Errorf("replay end plaque missing:\n%s", frame)
	}
}

// formatAge: нет событий → «—», секунды/минуты/часы/дни.
func TestFormatAge(t *testing.T) {
	now := time.Now()
	if formatAge(nil, now) != "—" {
		t.Error("nil last_event → —")
	}
	past := now.Add(-90 * time.Second)
	if formatAge(&past, now) != "1m" {
		t.Errorf("90s → %s", formatAge(&past, now))
	}
	past = now.Add(-26 * time.Hour)
	if formatAge(&past, now) != "1d" {
		t.Errorf("26h → %s", formatAge(&past, now))
	}
}
