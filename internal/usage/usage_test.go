package usage

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestParseTranscriptLine(t *testing.T) {
	line := []byte(`{"type":"assistant","timestamp":"2026-09-15T05:41:21.123Z","cwd":"/tmp/p","isSidechain":true,"message":{"id":"msg_1","model":"glm-5.1","content":[{"type":"text"},{"type":"tool_use"}],"usage":{"input_tokens":10,"cache_creation_input_tokens":2,"cache_read_input_tokens":3,"output_tokens":4,"output_tokens_details":{"thinking_tokens":5}}}}`)
	p := ParseTranscriptLine(line)
	if p.MsgID != "msg_1" || p.Model != "glm-5.1" || p.Actions != 1 {
		t.Fatalf("parsed=%+v", p)
	}
	if p.CWD != "/tmp/p" || !p.Sidechain {
		t.Fatalf("cwd/sidechain=%+v", p)
	}
	if got := p.Usage.InputTokens + p.Usage.CacheCreationInputTokens + p.Usage.CacheReadInputTokens; got != 15 {
		t.Fatalf("in=%d", got)
	}
	if p.Usage.OutputTokens != 4 || p.Usage.Thinking() != 5 {
		t.Fatalf("out/think=%+v", p.Usage)
	}
	if p.Timestamp.IsZero() || p.Timestamp.UTC().Format(time.RFC3339Nano) != "2026-09-15T05:41:21.123Z" {
		t.Fatalf("ts=%v", p.Timestamp)
	}
}

func TestParseTranscriptLineIgnoresNonAssistant(t *testing.T) {
	if p := ParseTranscriptLine([]byte(`{"type":"user","message":{"id":"x"}}`)); p.MsgID != "" {
		t.Fatalf("user line parsed: %+v", p)
	}
	if p := ParseTranscriptLine([]byte(`not json`)); p.MsgID != "" {
		t.Fatalf("bad line parsed: %+v", p)
	}
}

func TestRecordFromParsedFiltersSyntheticAndZero(t *testing.T) {
	now := time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC)
	if _, ok := RecordFromParsed(ParsedLine{MsgID: "m", Model: SyntheticModel, Usage: &Usage{InputTokens: 1}}, "p", "b", now); ok {
		t.Fatal("synthetic must be skipped")
	}
	if _, ok := RecordFromParsed(ParsedLine{MsgID: "m", Model: "glm", Usage: &Usage{}}, "p", "b", now); ok {
		t.Fatal("zero usage must be skipped")
	}
	rec, ok := RecordFromParsed(ParsedLine{MsgID: "m", Model: "glm", Usage: &Usage{InputTokens: 1}}, "p", "b", now)
	if !ok || rec.TS != now || rec.Project != "p" || rec.Backend != "b" {
		t.Fatalf("rec=%+v ok=%v", rec, ok)
	}
}

func TestAppendAndAggregateDedup(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 11, 10, 12, 0, 0, 0, time.Local)
	rec := Record{TS: now, Project: "a", Backend: "ds", Model: "m", MsgID: "msg_1", In: 10, CacheRead: 20, Out: 5}
	if err := AppendTo(dir, rec); err != nil {
		t.Fatal(err)
	}
	// Повторный проход (бэкфилл/рестарт) не должен удвоить вызов.
	if err := AppendTo(dir, rec); err != nil {
		t.Fatal(err)
	}
	other := rec
	other.MsgID = "msg_2"
	other.In = 1
	other.Project = "b"
	if err := AppendTo(dir, other); err != nil {
		t.Fatal(err)
	}

	aggs, err := AggregateBetween(dir, now.AddDate(0, 0, -1), now)
	if err != nil {
		t.Fatal(err)
	}
	if len(aggs) != 2 {
		t.Fatalf("aggregates=%+v", aggs)
	}
	if aggs[0].Project != "a" || aggs[0].Calls != 1 || aggs[0].In != 10 || aggs[0].CacheRead != 20 || aggs[0].Out != 5 {
		t.Fatalf("a=%+v", aggs[0])
	}
}

func TestAggregateWindowFiltersOldRecords(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 11, 10, 12, 0, 0, 0, time.Local)
	old := Record{TS: now.AddDate(0, 0, -10), Project: "old", Backend: "b", MsgID: "old_1", In: 100}
	cur := Record{TS: now, Project: "cur", Backend: "b", MsgID: "cur_1", In: 1}
	for _, r := range []Record{old, cur} {
		if err := AppendTo(dir, r); err != nil {
			t.Fatal(err)
		}
	}
	since, err := WindowSince("7d", now)
	if err != nil {
		t.Fatal(err)
	}
	aggs, err := AggregateBetween(dir, since, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(aggs) != 1 || aggs[0].Project != "cur" {
		t.Fatalf("7d aggregates=%+v", aggs)
	}
	all, err := AggregateBetween(dir, time.Time{}, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 2 {
		t.Fatalf("all aggregates=%+v", all)
	}
}

func TestWindowSince(t *testing.T) {
	now := time.Date(2026, 11, 10, 15, 30, 0, 0, time.Local)
	cases := map[string]string{
		"":      "2026-11-10",
		"today": "2026-11-10",
		"7d":    "2026-11-04",
		"30d":   "2026-10-12",
	}
	for w, want := range cases {
		got, err := WindowSince(w, now)
		if err != nil {
			t.Fatalf("%q: %v", w, err)
		}
		if got.Format("2006-01-02") != want {
			t.Errorf("%q: got %s want %s", w, got.Format("2006-01-02"), want)
		}
	}
	if _, err := WindowSince("week", now); err == nil {
		t.Fatal("unknown window must fail")
	}
}

func TestCleanup(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 11, 10, 12, 0, 0, 0, time.Local)
	for _, day := range []string{"2026-05-01", "2026-05-14", "2026-05-15", "notes"} {
		name := filepath.Join(dir, day+".jsonl")
		if day == "notes" {
			name = filepath.Join(dir, "notes.txt")
		}
		if err := os.WriteFile(name, []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	removed, err := Cleanup(dir, 180, now)
	if err != nil {
		t.Fatal(err)
	}
	if removed != 1 {
		t.Fatalf("removed=%d", removed)
	}
	if _, err := os.Stat(filepath.Join(dir, "2026-05-01.jsonl")); !os.IsNotExist(err) {
		t.Fatal("old file must be removed")
	}
	if _, err := os.Stat(filepath.Join(dir, "2026-05-14.jsonl")); err != nil {
		t.Fatal("cutoff file must stay")
	}
	if _, err := os.Stat(filepath.Join(dir, "notes.txt")); err != nil {
		t.Fatal("non-jsonl must stay")
	}
}
