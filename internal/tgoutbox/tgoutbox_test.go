package tgoutbox

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestEnqueueListRemoveKeepsOrder(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	t0 := time.Now()
	for i, text := range []string{"one", "two", "three"} {
		if _, err := s.Enqueue(Entry{
			ChatID: 1, ThreadID: 2, Text: text,
			CreatedAt: t0.Add(time.Duration(i) * time.Millisecond),
		}); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := s.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 3 {
		t.Fatalf("entries = %d, want 3", len(entries))
	}
	for i, want := range []string{"one", "two", "three"} {
		if entries[i].Text != want {
			t.Fatalf("entry %d = %q, want %q", i, entries[i].Text, want)
		}
	}
	if err := s.Remove(entries[0].ID); err != nil {
		t.Fatal(err)
	}
	if entries, _ = s.List(); len(entries) != 2 {
		t.Fatalf("after remove entries = %d, want 2", len(entries))
	}
}

func TestEnqueueRejectsEmptyText(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	if _, err := s.Enqueue(Entry{ChatID: 1, Text: "  "}); err == nil {
		t.Fatal("empty text must be rejected")
	}
}

func TestRunOnceSendsAndMarksDone(t *testing.T) {
	dir := t.TempDir()
	s := Store{Dir: dir}
	for _, text := range []string{"one", "two"} {
		if _, err := s.Enqueue(Entry{ChatID: 1, Text: text, DedupKey: text}); err != nil {
			t.Fatal(err)
		}
	}
	var sent []string
	if _, err := s.RunOnce(func(e Entry) error {
		sent = append(sent, e.Text)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(sent) != 2 {
		t.Fatalf("sent = %v", sent)
	}
	if entries, _ := s.List(); len(entries) != 0 {
		t.Fatalf("queue must be empty, got %d", len(entries))
	}
	if !s.HasDone("one") || !s.HasDone("two") {
		t.Fatal("dedup markers missing")
	}
}

func TestRunOnceSkipsDuplicateDedupKey(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	if _, err := s.Enqueue(Entry{Text: "first", DedupKey: "fp"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Enqueue(Entry{Text: "second", DedupKey: "fp"}); err != nil {
		t.Fatal(err)
	}
	var sent []string
	n, err := s.RunOnce(func(e Entry) error {
		sent = append(sent, e.Text)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(sent) != 1 || sent[0] != "first" {
		t.Fatalf("sent = %v, want only first", sent)
	}
	if n != 2 {
		t.Fatalf("processed = %d, want 2 (send + skipped duplicate)", n)
	}
	if entries, _ := s.List(); len(entries) != 0 {
		t.Fatalf("queue must be empty, got %d", len(entries))
	}
}

func TestRunOnceFailureRetriesThenMovesToFailed(t *testing.T) {
	dir := t.TempDir()
	s := Store{Dir: dir}
	if _, err := s.Enqueue(Entry{Text: "bad"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Enqueue(Entry{Text: "good"}); err != nil {
		t.Fatal(err)
	}
	send := func(e Entry) error {
		if e.Text == "bad" {
			return errors.New("boom")
		}
		return nil
	}
	for i := 0; i < maxAttempts; i++ {
		if _, err := s.RunOnce(send); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := s.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Text != "good" {
		t.Fatalf("queue after failures = %+v, want only good", entries)
	}
	failed, err := os.ReadDir(filepath.Join(dir, "failed"))
	if err != nil || len(failed) != 1 {
		t.Fatalf("failed entries = %v, err=%v", failed, err)
	}
	if _, err := s.RunOnce(send); err != nil {
		t.Fatal(err)
	}
	if entries, _ := s.List(); len(entries) != 0 {
		t.Fatalf("good must be delivered after failed entry moved away, got %d", len(entries))
	}
}
