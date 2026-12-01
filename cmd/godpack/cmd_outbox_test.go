package main

import (
	"strings"
	"testing"

	"github.com/MaximShalankin/godpack/internal/tgoutbox"
)

// : `godpack outbox status` показывает очередь и failed с
// причиной (раньше — только debug-лог).
func TestOutboxStatus(t *testing.T) {
	dir := t.TempDir()
	store := tgoutbox.Store{Dir: dir}

	if _, err := store.Enqueue(tgoutbox.Entry{ChatID: 1, ThreadID: 2, Text: "hello"}); err != nil {
		t.Fatal(err)
	}
	failedID, err := store.Enqueue(tgoutbox.Entry{ChatID: 3, Text: "boom"})
	if err != nil {
		t.Fatal(err)
	}
	entries, err := store.List()
	if err != nil {
		t.Fatal(err)
	}
	var target tgoutbox.Entry
	for _, e := range entries {
		if e.ID == failedID {
			target = e
		}
	}
	target.Attempts = 5
	target.LastError = "telegram error: Too Many Requests: retry after 29"
	if err := store.MoveToFailed(target); err != nil {
		t.Fatal(err)
	}

	rep, err := outboxStatus(dir)
	if err != nil {
		t.Fatalf("outboxStatus: %v", err)
	}
	if rep.Dir != dir || rep.Queued != 1 || rep.Failed != 1 {
		t.Fatalf("report = %+v, want dir=%s queued=1 failed=1", rep, dir)
	}
	if len(rep.Queue) != 1 || rep.Queue[0].Text != "hello" {
		t.Fatalf("queue = %+v", rep.Queue)
	}
	if len(rep.FailedEntries) != 1 || !strings.Contains(rep.FailedEntries[0].LastError, "retry after 29") {
		t.Fatalf("failed = %+v, want last_error", rep.FailedEntries)
	}
}

func TestOutboxStatusEmpty(t *testing.T) {
	rep, err := outboxStatus(t.TempDir())
	if err != nil {
		t.Fatalf("outboxStatus: %v", err)
	}
	if rep.Queued != 0 || rep.Failed != 0 || len(rep.Queue) != 0 || len(rep.FailedEntries) != 0 {
		t.Fatalf("empty report = %+v", rep)
	}
}

func TestPreviewOutboxText(t *testing.T) {
	if got := previewOutboxText("  a\nb  "); got != "a b" {
		t.Errorf("preview = %q, want %q", got, "a b")
	}
	long := strings.Repeat("x", 200)
	if got := previewOutboxText(long); len(got) != 123 || !strings.HasSuffix(got, "…") {
		t.Errorf("long preview len=%d, want 123 with ellipsis", len(got))
	}
}
