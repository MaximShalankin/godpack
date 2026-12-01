package usage

import (
	"strings"
	"testing"
	"time"
)

func TestBuildReportChildRollups(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	for _, rec := range []Record{
		{TS: now, Project: "proj--i001", Backend: "ds", MsgID: "a", In: 10, Out: 5},
		{TS: now, Project: "proj--i002", Backend: "ds", MsgID: "b", In: 20, Out: 7},
		{TS: now, Project: "other", Backend: "ds", MsgID: "c", In: 1, Out: 1},
	} {
		if err := AppendTo(dir, rec); err != nil {
			t.Fatal(err)
		}
	}
	rep, err := BuildReport(dir, "today", now)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Items) != 3 {
		t.Fatalf("items = %d, want 3", len(rep.Items))
	}
	if len(rep.Rollups) != 1 {
		t.Fatalf("rollups = %+v, want one", rep.Rollups)
	}
	r := rep.Rollups[0]
	if r.Project != "proj" || r.Backend != "ds" || r.Calls != 2 || r.In != 30 || r.Out != 12 {
		t.Fatalf("rollup = %+v", r)
	}
	txt := FormatCompact(rep, 10)
	if !strings.Contains(txt, "↳ proj · ds (дети)") {
		t.Fatalf("compact missing rollup:\n%s", txt)
	}
	table := FormatTable(rep)
	if !strings.Contains(table, "child roll-up:") {
		t.Fatalf("table missing rollup:\n%s", table)
	}
}
