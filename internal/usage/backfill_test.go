package usage

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBackfillIdempotentAndDedup(t *testing.T) {
	root := t.TempDir()
	dir := t.TempDir()
	enc := filepath.Join(root, "-tmp-project")
	if err := os.MkdirAll(enc, 0o700); err != nil {
		t.Fatal(err)
	}
	content := strings.Join([]string{
		`{"type":"assistant","timestamp":"2026-11-10T10:00:00Z","cwd":"/tmp/project","message":{"id":"m1","model":"glm","usage":{"input_tokens":10,"output_tokens":2}}}`,
		`{"type":"assistant","timestamp":"2026-11-10T10:00:01Z","cwd":"/tmp/project","message":{"id":"m1","model":"glm","usage":{"input_tokens":10,"output_tokens":2}}}`,
		`{"type":"assistant","timestamp":"2026-11-10T10:00:02Z","cwd":"/tmp/project","message":{"id":"m2","model":"<synthetic>","usage":{}}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(enc, "s.jsonl"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	resolve := func(cwd string) (string, string) {
		if cwd == "/tmp/project" {
			return "proj", "glm"
		}
		return "", ""
	}
	seen, err := LoadSeenIDs(dir)
	if err != nil {
		t.Fatal(err)
	}
	dry, err := Backfill(root, dir, seen, resolve, true, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if dry.Records != 1 || dry.Duplicates != 1 {
		t.Fatalf("dry=%+v", dry)
	}
	if _, err := os.Stat(filepath.Join(dir, "2026-11-10.jsonl")); !os.IsNotExist(err) {
		t.Fatal("dry-run must not write")
	}

	seen, _ = LoadSeenIDs(dir)
	st, err := Backfill(root, dir, seen, resolve, false, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if st.Records != 1 {
		t.Fatalf("stats=%+v", st)
	}
	aggs, err := AggregateBetween(dir, time.Time{}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if len(aggs) != 1 || aggs[0].Project != "proj" || aggs[0].Backend != "glm" || aggs[0].Calls != 1 || aggs[0].In != 10 {
		t.Fatalf("aggregates=%+v", aggs)
	}

	// Повторный прогон — zero новых записей.
	seen, _ = LoadSeenIDs(dir)
	st2, err := Backfill(root, dir, seen, resolve, false, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if st2.Records != 0 || st2.Duplicates != 2 {
		t.Fatalf("second=%+v", st2)
	}
}

func TestFormatReport(t *testing.T) {
	rep := Report{
		Window: "today",
		Until:  time.Date(2026, 11, 10, 12, 0, 0, 0, time.Local),
		Items: []Aggregate{
			{Project: "alpha", Backend: "ds", Calls: 2, In: 1500, CacheRead: 2_000_000, Out: 300},
		},
		Totals: Aggregate{Calls: 2, In: 1500, CacheRead: 2_000_000, Out: 300},
	}
	txt := FormatCompact(rep, 10)
	if !strings.Contains(txt, "alpha · ds: 2 calls") || !strings.Contains(txt, "cr 2.0M") {
		t.Fatalf("compact=%q", txt)
	}
	table := FormatTable(rep)
	if !strings.Contains(table, "PROJECT") || !strings.Contains(table, "alpha") {
		t.Fatalf("table=%q", table)
	}
}
