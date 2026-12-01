package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/MaximShalankin/godpack/internal/eventlog"
)

func writeTranscript(t *testing.T, entries ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "transcript.jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(entries, "\n")+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestBackfillFromTranscript(t *testing.T) {
	isolateHome(t)
	path := writeTranscript(t,
		`{"type":"user","timestamp":"2026-10-26T10:00:00Z","message":{"content":[{"type":"text","text":"hi"}]}}`,
		`{"type":"assistant","timestamp":"2026-10-26T10:01:00Z","message":{"content":[{"type":"text","text":"hello"},{"type":"thinking","text":"secret"}]}}`,
		`{"type":"assistant","timestamp":"2026-10-26T10:02:00Z","message":{"content":[{"type":"tool_use","name":"Read","input":{"file_path":"/tmp/x"}}]}}`,
		`{"type":"user","timestamp":"2026-10-26T10:03:00Z","message":{"content":[{"type":"tool_result","content":"big output"}]}}`,
		`{"type":"user","timestamp":"2026-10-26T10:04:00Z","message":{"content":[{"type":"text","text":"<local-command-stdout>noise</local-command-stdout>"}]}}`,
		`{"type":"assistant","timestamp":"2026-10-26T10:05:00Z","message":{"content":[{"type":"text","text":"done"}]}}`,
	)
	if err := backfillSessionFromTranscript("s", path, 200); err != nil {
		t.Fatal(err)
	}

	l, err := eventlog.Default()
	if err != nil {
		t.Fatal(err)
	}
	res, err := l.ReadTail("s", 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Events) != 4 {
		t.Fatalf("events=%d, want 4: %+v", len(res.Events), res.Events)
	}
	want := []struct {
		typ  eventlog.Type
		text string
	}{
		{eventlog.TypeUserMessage, "hi"},
		{eventlog.TypeAssistantMessage, "hello"},
		{eventlog.TypeToolFinished, "Read"},
		{eventlog.TypeAssistantMessage, "done"},
	}
	for i, w := range want {
		ev := res.Events[i]
		if ev.Type != w.typ || ev.Text != w.text {
			t.Errorf("event %d: type=%s text=%q, want %s %q", i, ev.Type, ev.Text, w.typ, w.text)
		}
		if ev.Source != eventlog.SourceBackfill {
			t.Errorf("event %d source=%s", i, ev.Source)
		}
		if v, _ := ev.Meta["backfill"].(bool); !v {
			t.Errorf("event %d missing backfill meta: %+v", i, ev.Meta)
		}
	}
	if final, _ := res.Events[1].Meta["final"].(bool); final {
		t.Errorf("earlier assistant message marked final")
	}
	if final, _ := res.Events[3].Meta["final"].(bool); !final {
		t.Errorf("last assistant message not marked final")
	}
	if tool, _ := res.Events[2].Meta["tool"].(string); tool != "Read" {
		t.Errorf("tool meta=%q", tool)
	}
	if input, _ := res.Events[2].Meta["input"].(string); !strings.Contains(input, "file_path") {
		t.Errorf("tool input meta=%q", input)
	}

	marker, err := backfillMarkerPath("s")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Errorf("marker missing: %v", err)
	}

	// Повторный вызов — no-op.
	if err := backfillSessionFromTranscript("s", path, 200); err != nil {
		t.Fatal(err)
	}
	res2, err := l.ReadTail("s", 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(res2.Events) != len(res.Events) {
		t.Fatalf("backfill repeated: %d -> %d", len(res.Events), len(res2.Events))
	}
}

func TestBackfillOnlyOlderThanLive(t *testing.T) {
	isolateHome(t)
	liveTS := time.Date(2026, 10, 26, 12, 0, 0, 0, time.UTC)
	appendSessionEvent("s", eventlog.Event{
		Source: eventlog.SourceTelegram,
		Type:   eventlog.TypeUserMessage,
		Role:   eventlog.RoleUser,
		Text:   "live",
		TS:     liveTS,
	})

	path := writeTranscript(t,
		`{"type":"user","timestamp":"2026-10-26T10:00:00Z","message":{"content":[{"type":"text","text":"old-1"}]}}`,
		`{"type":"user","timestamp":"2026-10-26T11:00:00Z","message":{"content":[{"type":"text","text":"old-2"}]}}`,
		`{"type":"assistant","timestamp":"2026-10-26T13:00:00Z","message":{"content":[{"type":"text","text":"new"}]}}`,
	)
	if err := backfillSessionFromTranscript("s", path, 200); err != nil {
		t.Fatal(err)
	}

	l, err := eventlog.Default()
	if err != nil {
		t.Fatal(err)
	}
	res, err := l.ReadTail("s", 100)
	if err != nil {
		t.Fatal(err)
	}
	var backfilled []string
	for _, ev := range res.Events {
		if ev.Source == eventlog.SourceBackfill {
			backfilled = append(backfilled, ev.Text)
		}
		if ev.Text == "new" {
			t.Errorf("backfill captured newer-than-live event")
		}
	}
	if len(backfilled) != 2 || backfilled[0] != "old-1" || backfilled[1] != "old-2" {
		t.Fatalf("backfilled=%v, want old-1, old-2", backfilled)
	}
}

func TestBackfillNoTranscript(t *testing.T) {
	isolateHome(t)
	if err := backfillSessionFromTranscript("s", "", 200); err != nil {
		t.Fatal(err)
	}
	l, err := eventlog.Default()
	if err != nil {
		t.Fatal(err)
	}
	res, err := l.ReadTail("s", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Events) != 0 {
		t.Fatalf("events=%d, want 0", len(res.Events))
	}
	if !backfillDone("s") {
		t.Errorf("empty backfill marker missing")
	}
}

func TestParseTranscriptTime(t *testing.T) {
	if got := parseTranscriptTime("2026-10-26T10:00:00Z"); got.IsZero() {
		t.Errorf("RFC3339 not parsed")
	}
	if got := parseTranscriptTime("2026-10-26T10:00:00.123Z"); got.IsZero() {
		t.Errorf("RFC3339Nano not parsed")
	}
	if got := parseTranscriptTime("garbage"); !got.IsZero() {
		t.Errorf("garbage parsed: %v", got)
	}
}

func TestIsSyntheticUserText(t *testing.T) {
	for _, s := range []string{"<local-command-stdout>x</local-command-stdout>", "  <command-name>/context"} {
		if !isSyntheticUserText(s) {
			t.Errorf("not synthetic: %q", s)
		}
	}
	if isSyntheticUserText("обычный текст") {
		t.Errorf("normal text marked synthetic")
	}
}

func TestBackfillFromProjectAllTranscripts(t *testing.T) {
	home := isolateHome(t)
	project := filepath.Join(home, "project")
	if err := os.MkdirAll(project, 0755); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(home, ".claude", "projects", encodeProjectPath(project))
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	oldTr := filepath.Join(dir, "old.jsonl")
	newTr := filepath.Join(dir, "new.jsonl")
	if err := os.WriteFile(oldTr, []byte(strings.Join([]string{
		`{"type":"user","timestamp":"2026-10-26T10:00:00Z","message":{"content":[{"type":"text","text":"old"}]}}`,
		`{"type":"assistant","timestamp":"2026-10-26T10:01:00Z","message":{"content":[{"type":"text","text":"old-answer"}]}}`,
	}, "\n")+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(newTr, []byte(strings.Join([]string{
		`{"type":"user","timestamp":"2026-10-26T11:00:00Z","message":{"content":[{"type":"text","text":"new"}]}}`,
		`{"type":"assistant","timestamp":"2026-10-26T11:01:00Z","message":{"content":[{"type":"text","text":"new-answer"}]}}`,
	}, "\n")+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	oldTime := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(oldTr, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}

	if err := backfillSession("s", &SessionInfo{Path: project}); err != nil {
		t.Fatal(err)
	}
	l, err := eventlog.Default()
	if err != nil {
		t.Fatal(err)
	}
	res, err := l.ReadTail("s", 100)
	if err != nil {
		t.Fatal(err)
	}
	var texts []string
	for _, ev := range res.Events {
		texts = append(texts, ev.Text)
	}
	want := []string{"old", "old-answer", "new", "new-answer"}
	if len(texts) != len(want) {
		t.Fatalf("texts=%v, want %v", texts, want)
	}
	for i, w := range want {
		if texts[i] != w {
			t.Fatalf("texts=%v, want %v", texts, want)
		}
	}
	if final, _ := res.Events[3].Meta["final"].(bool); !final {
		t.Fatalf("last assistant not marked final: %+v", res.Events[3].Meta)
	}
	if !backfillDone("s") {
		t.Fatal("marker not complete after project backfill")
	}

	// Повторный проход — no-op.
	if err := backfillSession("s", &SessionInfo{Path: project}); err != nil {
		t.Fatal(err)
	}
	res2, err := l.ReadTail("s", 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(res2.Events) != len(res.Events) {
		t.Fatalf("backfill repeated: %d -> %d", len(res.Events), len(res2.Events))
	}
}
