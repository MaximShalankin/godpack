package pins

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestJournalAppendReplay(t *testing.T) {
	j, err := NewJournal(filepath.Join(t.TempDir(), "ev.jsonl"), 0)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	for _, ev := range []Event{
		{ID: "1", Pin: "in.a", V: 1, TS: now, Payload: map[string]any{"n": "1"}},
		{ID: "2", Pin: "in.b", V: 1, TS: now, Payload: map[string]any{"n": "2"}},
		{ID: "3", Pin: "in.a", V: 1, TS: now, Payload: map[string]any{"n": "3"}},
	} {
		j.Append(ev)
	}

	got := j.Replay("in.a", "", 10)
	if len(got) != 2 || got[0].ID != "1" || got[1].ID != "3" {
		t.Fatalf("replay: %+v", got)
	}
	if got[0].PayloadMap()["n"] != "1" {
		t.Fatalf("payload: %+v", got[0].PayloadMap())
	}

	after := j.Replay("in.a", "1", 10)
	if len(after) != 1 || after[0].ID != "3" {
		t.Fatalf("since: %+v", after)
	}
	if limit := j.Replay("in.a", "", 1); len(limit) != 1 || limit[0].ID != "3" {
		t.Fatalf("limit: %+v", limit)
	}
}

func TestJournalRotates(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ev.jsonl")
	j, err := NewJournal(path, 120) // крошечный порог
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 6; i++ {
		j.Append(Event{
			ID: fmt.Sprint(i), Pin: "in.a", V: 1, TS: time.Now(),
			Payload: map[string]any{"pad": strings.Repeat("x", 40)},
		})
	}
	if _, err := os.Stat(path + ".1"); err != nil {
		t.Fatalf("ротация не сработала: %v", err)
	}
	got := j.Replay("in.a", "", 0)
	if len(got) == 0 {
		t.Fatal("журнал пуст после ротации")
	}
	// Последнее событие обязано быть в хвосте.
	if last := got[len(got)-1]; last.ID != "5" {
		t.Fatalf("последнее=%q", last.ID)
	}
}
