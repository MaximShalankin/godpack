package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/MaximShalankin/godpack/internal/statusfeed"
)

func boolPtr(v bool) *bool { return &v }

func TestFeedRecordSnapshot(t *testing.T) {
	dir := t.TempDir()
	w := newFeedWriter(filepath.Join(dir, "status.json"))
	w.recordingEnabled = true
	w.recordDir = dir
	t0 := time.Date(2026, 10, 22, 22, 0, 0, 0, time.Local)
	w.now = func() time.Time { return t0 }

	snap1 := &statusfeed.Snapshot{
		SchemaVersion: statusfeed.SchemaVersion,
		GeneratedAt:   t0,
		Sessions: []statusfeed.SessionStatus{{
			SessionID: "one", State: statusfeed.StateWorking, StateSince: t0,
		}},
	}
	w.recordSnapshot(snap1, &Config{Feed: FeedConfig{IntervalS: 1}})
	w.now = func() time.Time { return t0.Add(5 * time.Second) }
	snap2 := &statusfeed.Snapshot{
		SchemaVersion: statusfeed.SchemaVersion,
		GeneratedAt:   t0.Add(5 * time.Second),
		Sessions: []statusfeed.SessionStatus{{
			SessionID: "two", State: statusfeed.StateIdle, StateSince: t0,
		}},
	}
	w.recordSnapshot(snap2, &Config{Feed: FeedConfig{IntervalS: 1}})

	path := filepath.Join(dir, "2026-10-22.jsonl")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 3 {
		t.Fatalf("want header + 2 frames, got %d lines:\n%s", len(lines), data)
	}
	var hdr statusfeed.RecordingHeader
	if err := json.Unmarshal([]byte(lines[0]), &hdr); err != nil {
		t.Fatalf("header: %v", err)
	}
	if hdr.Format != statusfeed.RecordingFormat || hdr.Version != statusfeed.RecordingVersion {
		t.Fatalf("bad header: %+v", hdr)
	}
	for i, want := range []string{"one", "two"} {
		var line statusfeed.RecordingLine
		if err := json.Unmarshal([]byte(lines[i+1]), &line); err != nil {
			t.Fatalf("line %d: %v", i+1, err)
		}
		if line.TS.IsZero() || line.Snapshot == nil {
			t.Fatalf("line %d empty: %+v", i+1, line)
		}
		if got := line.Snapshot.Sessions[0].SessionID; got != want {
			t.Fatalf("line %d session = %s, want %s", i+1, got, want)
		}
	}

	// Recorder → player: файл, записанный feedWriter, читается OpenSource.
	src := statusfeed.OpenSource(path, 1)
	res := src.Read(time.Now())
	if !res.Replay || res.Snapshot == nil {
		t.Fatalf("recorder output is not replayable: %+v", res)
	}
	if got := res.Snapshot.Sessions[0].SessionID; got != "one" {
		t.Fatalf("replay first session = %s, want one", got)
	}
}

func TestFeedRecordDisabled(t *testing.T) {
	dir := t.TempDir()
	w := newFeedWriter(filepath.Join(dir, "status.json"))
	w.recordingEnabled = true
	w.recordDir = dir
	now := time.Now()
	w.now = func() time.Time { return now }
	w.recordSnapshot(&statusfeed.Snapshot{
		SchemaVersion: statusfeed.SchemaVersion, GeneratedAt: now,
	}, &Config{Feed: FeedConfig{Record: boolPtr(false)}})
	if entries, err := os.ReadDir(dir); err != nil {
		t.Fatal(err)
	} else if len(entries) != 0 {
		t.Fatalf("record:false must not write files, got %d", len(entries))
	}
}

func TestFeedRecordInterval(t *testing.T) {
	dir := t.TempDir()
	w := newFeedWriter(filepath.Join(dir, "status.json"))
	w.recordingEnabled = true
	w.recordDir = dir
	t0 := time.Date(2026, 10, 22, 22, 0, 0, 0, time.Local)
	w.now = func() time.Time { return t0 }
	cfg := &Config{Feed: FeedConfig{IntervalS: 15}}
	snap := &statusfeed.Snapshot{
		SchemaVersion: statusfeed.SchemaVersion, GeneratedAt: t0,
	}
	w.recordSnapshot(snap, cfg) // первый — сразу

	w.now = func() time.Time { return t0.Add(5 * time.Second) }
	w.recordSnapshot(snap, cfg) // внутри интервала — пропуск
	w.now = func() time.Time { return t0.Add(16 * time.Second) }
	w.recordSnapshot(snap, cfg) // после интервала — запись

	data, err := os.ReadFile(filepath.Join(dir, "2026-10-22.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(strings.TrimSpace(string(data)), "\n") + 1; got != 3 {
		t.Fatalf("want header + 2 frames, got %d lines:\n%s", got, data)
	}
}

func TestFeedRecordingEnabledDefault(t *testing.T) {
	if !feedRecordingEnabled(&Config{}) {
		t.Fatal("record must default to enabled when key is absent")
	}
	if !feedRecordingEnabled(&Config{Feed: FeedConfig{Record: boolPtr(true)}}) {
		t.Fatal("record:true must be enabled")
	}
	if feedRecordingEnabled(&Config{Feed: FeedConfig{Record: boolPtr(false)}}) {
		t.Fatal("record:false must be disabled")
	}
}

func TestFeedRecordRetention(t *testing.T) {
	dir := t.TempDir()
	old := filepath.Join(dir, "2000-01-01.jsonl")
	fresh := filepath.Join(dir, "2026-10-22.jsonl")
	for _, p := range []string{old, fresh} {
		if err := os.WriteFile(p, []byte("{}\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	w := newFeedWriter(filepath.Join(dir, "status.json"))
	w.recordingEnabled = true
	w.recordDir = dir
	t0 := time.Date(2026, 10, 22, 22, 0, 0, 0, time.Local)
	w.now = func() time.Time { return t0 }
	w.recordSnapshot(&statusfeed.Snapshot{
		SchemaVersion: statusfeed.SchemaVersion, GeneratedAt: t0,
	}, &Config{Feed: FeedConfig{RetentionDays: 7}})
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatalf("old recording must be pruned, stat err=%v", err)
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Fatalf("fresh recording must stay: %v", err)
	}
}
