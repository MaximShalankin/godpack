package usage

import (
	"path/filepath"
	"testing"
)

func TestQueueRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "queue.jsonl")
	busy := filepath.Join(t.TempDir(), "queue.busy")
	items := []QueueItem{
		{Session: "a", CWD: "/p", Transcript: "/t1", Event: "PostToolUse"},
		{Session: "b", Transcript: "/t2", Event: "Stop", DueAt: 12345},
	}
	for _, item := range items {
		if err := EnqueueTo(path, item); err != nil {
			t.Fatal(err)
		}
	}
	got := DrainFrom(path, busy)
	if len(got) != 2 {
		t.Fatalf("items=%+v", got)
	}
	if got[0].Transcript != "/t1" || got[1].Transcript != "/t2" || got[1].DueAt != 12345 {
		t.Fatalf("items=%+v", got)
	}
	if again := DrainFrom(path, busy); len(again) != 0 {
		t.Fatalf("second drain=%+v", again)
	}
}
