package eventlog

// lock_test.go — writer-лок eventlog: O_EXCL вместо
// flock, потому что flock не работает через bind-mount Docker Desktop.

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

func writeOwnerLock(t *testing.T, l *Log, session string, owner writerLockOwner, age time.Duration) string {
	t.Helper()
	path := l.lockPath(session)
	data, err := json.Marshal(owner)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if age > 0 {
		ts := time.Now().Add(-age)
		if err := os.Chtimes(path, ts, ts); err != nil {
			t.Fatal(err)
		}
	}
	return path
}

func TestWriterLockReleased(t *testing.T) {
	l := testLog(t)
	mustAppend(t, l, "s", Event{Type: TypeUserMessage, Text: "x"})
	if _, err := os.Stat(l.lockPath("s")); !os.IsNotExist(err) {
		t.Fatalf("writer lock not released: %v", err)
	}
}

func TestReaderIgnoresWriterLock(t *testing.T) {
	l := testLog(t)
	mustAppend(t, l, "s", Event{Type: TypeUserMessage, Text: "x"})
	writeOwnerLock(t, l, "s", writerLockOwner{
		PID: 999999, Started: time.Now().UnixNano(), Token: "other",
	}, 0)

	done := make(chan error, 1)
	go func() {
		_, err := l.ReadTail("s", 10)
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("ReadTail: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ReadTail blocked on writer lock")
	}
}

func TestStaleWriterLockRecovered(t *testing.T) {
	l := testLog(t)
	writeOwnerLock(t, l, "s", writerLockOwner{
		PID: 4242, Started: time.Now().Add(-time.Hour).UnixNano(), Token: "dead",
	}, time.Hour)

	ev := mustAppend(t, l, "s", Event{Type: TypeUserMessage, Text: "after stale"})
	if ev.Seq != 1 {
		t.Fatalf("seq = %d, want 1", ev.Seq)
	}
	if _, err := os.Stat(l.lockPath("s")); !os.IsNotExist(err) {
		t.Fatalf("stale lock not cleaned: %v", err)
	}
}

func TestLegacyEmptyLockRecovered(t *testing.T) {
	l := testLog(t)
	path := l.lockPath("s")
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	ts := time.Now().Add(-time.Minute)
	if err := os.Chtimes(path, ts, ts); err != nil {
		t.Fatal(err)
	}
	mustAppend(t, l, "s", Event{Type: TypeUserMessage, Text: "legacy ok"})
}

func TestWriterLockTimeoutReturnsError(t *testing.T) {
	l := testLog(t)
	oldTimeout := writerLockTimeout
	writerLockTimeout = 200 * time.Millisecond
	defer func() { writerLockTimeout = oldTimeout }()

	writeOwnerLock(t, l, "s", writerLockOwner{
		PID: 1, Started: time.Now().UnixNano(), Token: "other",
	}, 0)

	_, err := l.Append("s", Event{Type: TypeUserMessage, Text: "x"})
	if err == nil || !strings.Contains(err.Error(), "timeout") {
		t.Fatalf("want timeout error, got %v", err)
	}
}

// Блокер 1 review: живой лок (моложе stale) не угоняется до таймаута —
// stale обязан быть больше timeout.
func TestLiveWriterLockNotStolenBeforeTimeout(t *testing.T) {
	l := testLog(t)
	oldTimeout, oldStale := writerLockTimeout, writerLockStale
	writerLockTimeout, writerLockStale = 300*time.Millisecond, 2*time.Second
	defer func() {
		writerLockTimeout, writerLockStale = oldTimeout, oldStale
	}()

	path := writeOwnerLock(t, l, "s", writerLockOwner{
		PID: 1, Started: time.Now().UnixNano(), Token: "other",
	}, 500*time.Millisecond)

	_, err := l.Append("s", Event{Type: TypeUserMessage, Text: "x"})
	if err == nil || !strings.Contains(err.Error(), "timeout") {
		t.Fatalf("want timeout error, got %v", err)
	}
	data, rerr := os.ReadFile(path)
	if rerr != nil {
		t.Fatalf("live lock disappeared: %v", rerr)
	}
	var owner writerLockOwner
	if json.Unmarshal(data, &owner) != nil || owner.Token != "other" {
		t.Fatalf("live lock was stolen/rewritten: %s", data)
	}
}

// Блокер 2 review: release не трогает пустой/битый/чужой lock.
func TestReleaseKeepsEmptyAndForeignLocks(t *testing.T) {
	l := testLog(t)
	path := l.lockPath("s")

	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	releaseWriterLock(path, "tok")
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("empty lock removed by release: %v", err)
	}

	foreign, _ := json.Marshal(writerLockOwner{PID: 2, Started: 1, Token: "foreign"})
	if err := os.WriteFile(path, foreign, 0600); err != nil {
		t.Fatal(err)
	}
	releaseWriterLock(path, "tok")
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("foreign lock removed by release: %v", err)
	}
}

func TestReleaseRemovesOwnLock(t *testing.T) {
	l := testLog(t)
	path := writeOwnerLock(t, l, "s", writerLockOwner{
		PID: 1, Started: 1, Token: "own",
	}, 0)
	releaseWriterLock(path, "own")
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("own lock not removed: %v", err)
	}
}
