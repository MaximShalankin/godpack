package statusfeed

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func testSnapshot(t *testing.T, id string, state State, at time.Time) *Snapshot {
	t.Helper()
	return &Snapshot{
		SchemaVersion: SchemaVersion,
		GeneratedAt:   at,
		Writer:        WriterInfo{PID: 1, ListenerStartedAt: at},
		Sessions: []SessionStatus{{
			SessionID:  id,
			State:      state,
			StateSince: at,
		}},
	}
}

func writeRecording(t *testing.T, path string, lines []RecordingLine, header bool) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	enc := json.NewEncoder(f)
	if header {
		if err := enc.Encode(RecordingHeader{
			Format: RecordingFormat, Version: RecordingVersion, StartedAt: time.Now(),
		}); err != nil {
			t.Fatal(err)
		}
	}
	for _, line := range lines {
		if err := enc.Encode(line); err != nil {
			t.Fatal(err)
		}
	}
}

func TestReplayPlaysRecordedSnapshots(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "2026-10-22.jsonl")
	base := time.Now().Add(-time.Minute).Truncate(time.Second)
	lines := []RecordingLine{
		{TS: base, Snapshot: testSnapshot(t, "first", StateQuestion, base)},
		{TS: base.Add(5 * time.Second), Snapshot: testSnapshot(t, "second", StateError, base.Add(5*time.Second))},
		{TS: base.Add(10 * time.Second), Snapshot: testSnapshot(t, "third", StateIdle, base.Add(10*time.Second))},
	}
	writeRecording(t, path, lines, true)

	src := OpenSource(path, 1)
	start := time.Now()
	res := src.Read(start)
	if !res.Replay || res.Status != ReadOK || res.Snapshot == nil {
		t.Fatalf("first frame: %+v", res)
	}
	if got := res.Snapshot.Sessions[0].SessionID; got != "first" {
		t.Fatalf("first frame session = %s, want first", got)
	}
	if res.ReplayEnded {
		t.Fatal("replay must not be ended on first frame")
	}

	res = src.Read(start.Add(6 * time.Second))
	if got := res.Snapshot.Sessions[0].SessionID; got != "second" {
		t.Fatalf("at +6s session = %s, want second", got)
	}
	if res.ReplayEnded {
		t.Fatal("replay ended too early")
	}

	res = src.Read(start.Add(11 * time.Second))
	if got := res.Snapshot.Sessions[0].SessionID; got != "third" {
		t.Fatalf("at +11s session = %s, want third", got)
	}
	if !res.ReplayEnded {
		t.Fatal("replay must be ended at last frame")
	}

	// После конца держим последний кадр.
	res = src.Read(start.Add(30 * time.Second))
	if got := res.Snapshot.Sessions[0].SessionID; got != "third" {
		t.Fatalf("after end session = %s, want third", got)
	}
	if !res.ReplayEnded {
		t.Fatal("replay must stay ended")
	}
}

func TestReplaySpeed(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "fast.jsonl")
	base := time.Now().Add(-time.Minute)
	lines := []RecordingLine{
		{TS: base, Snapshot: testSnapshot(t, "a", StateIdle, base)},
		{TS: base.Add(10 * time.Second), Snapshot: testSnapshot(t, "b", StateWorking, base.Add(10*time.Second))},
	}
	writeRecording(t, path, lines, true)

	src := OpenSource(path, 10)
	start := time.Now()
	src.Read(start) // старт
	res := src.Read(start.Add(time.Second))
	if got := res.Snapshot.Sessions[0].SessionID; got != "b" {
		t.Fatalf("10x at +1s session = %s, want b", got)
	}
	if !res.ReplayEnded {
		t.Fatal("10x must reach the end at +1s")
	}
}

func TestOpenSourceSingleSnapshot(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "status.json")
	snap := testSnapshot(t, "live", StateWorking, time.Now())
	data, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0644); err != nil {
		t.Fatal(err)
	}
	src := OpenSource(path, 1)
	res := src.Read(time.Now())
	if res.Replay {
		t.Fatal("single snapshot must not be treated as replay")
	}
	if res.Status != ReadOK || res.Snapshot == nil {
		t.Fatalf("single snapshot read: %+v", res)
	}
	if got := res.Snapshot.Sessions[0].SessionID; got != "live" {
		t.Fatalf("session = %s, want live", got)
	}
}

func TestOpenSourceRecordingWithoutHeader(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "noheader.jsonl")
	base := time.Now().Add(-time.Minute)
	lines := []RecordingLine{
		{TS: base, Snapshot: testSnapshot(t, "a", StateIdle, base)},
	}
	writeRecording(t, path, lines, false)
	src := OpenSource(path, 1)
	res := src.Read(time.Now())
	if !res.Replay || res.Snapshot == nil {
		t.Fatalf("headerless recording: %+v", res)
	}
}

func TestOpenSourceBrokenRecording(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "broken.jsonl")
	if err := os.WriteFile(path, []byte(`{"format":"tgtmux-feed-recording","version":1}`+"\n"+`{broken`+"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	src := OpenSource(path, 1)
	res := src.Read(time.Now())
	if res.Status != ReadInvalid {
		t.Fatalf("broken recording status = %v, want invalid", res.Status)
	}
	if !strings.Contains(res.Reason, "запись") {
		t.Fatalf("broken recording reason = %q", res.Reason)
	}
}
