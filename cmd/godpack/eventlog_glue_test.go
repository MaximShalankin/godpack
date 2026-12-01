package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/MaximShalankin/godpack/internal/eventlog"
)

func TestPendingUserSourceRoundTrip(t *testing.T) {
	isolateHome(t)

	if err := markPendingUserSource("s", "hello", eventlog.SourceTelegram); err != nil {
		t.Fatal(err)
	}
	if got := consumePendingUserSource("s", "hello"); got != eventlog.SourceTelegram {
		t.Fatalf("source=%q, want telegram", got)
	}
	// one-shot: второй раз маркера уже нет.
	if got := consumePendingUserSource("s", "hello"); got != "" {
		t.Fatalf("second consume=%q, want empty", got)
	}
}

func TestPendingUserSourceMismatchKeepsMarker(t *testing.T) {
	isolateHome(t)
	if err := markPendingUserSource("s", "hello", eventlog.SourceUI); err != nil {
		t.Fatal(err)
	}
	if got := consumePendingUserSource("s", "other"); got != "" {
		t.Fatalf("mismatch source=%q, want empty", got)
	}
	// Маркер принадлежит своему prompt'у и не должен исчезнуть от чужого.
	if got := consumePendingUserSource("s", "hello"); got != eventlog.SourceUI {
		t.Fatalf("marker lost: %q", got)
	}
	if got := consumePendingUserSource("s", "hello"); got != "" {
		t.Fatalf("marker not one-shot: %q", got)
	}
}

func TestPendingUserSourceTTL(t *testing.T) {
	isolateHome(t)
	path, err := pendingUserPath("s")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(pendingUserMarker{
		Hash:   textSourceHash("hello"),
		Source: eventlog.SourceTelegram,
		TS:     time.Now().Add(-3 * pendingUserSourceTTL),
	})
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if got := consumePendingUserSource("s", "hello"); got != "" {
		t.Fatalf("stale marker consumed: %q", got)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("stale marker not removed: %v", err)
	}
}

func TestPendingUserSourceRejectsHook(t *testing.T) {
	isolateHome(t)
	if err := markPendingUserSource("s", "hello", eventlog.SourceHook); err != nil {
		t.Fatal(err)
	}
	if got := consumePendingUserSource("s", "hello"); got != "" {
		t.Fatalf("hook source must not be a user marker: %q", got)
	}
}

func TestAppendSessionEventUnique(t *testing.T) {
	isolateHome(t)

	appendSessionEvent("s", eventlog.Event{
		Source: eventlog.SourceHook,
		Type:   eventlog.TypeAssistantMessage,
		Text:   "first",
		FP:     "1:abc",
	})
	appendSessionEventUnique("s", eventlog.Event{
		Source: eventlog.SourceHook,
		Type:   eventlog.TypeAssistantMessage,
		Text:   "duplicate",
		FP:     "1:abc",
	})
	appendSessionEventUnique("s", eventlog.Event{
		Source: eventlog.SourceHook,
		Type:   eventlog.TypeAssistantMessage,
		Text:   "second",
		FP:     "2:def",
	})

	l, err := eventlog.Default()
	if err != nil {
		t.Fatal(err)
	}
	res, err := l.ReadTail("s", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Events) != 2 {
		t.Fatalf("events=%d, want 2: %+v", len(res.Events), res.Events)
	}
	if res.Events[0].Text != "first" || res.Events[1].Text != "second" {
		t.Fatalf("unexpected events: %+v", res.Events)
	}
}

func TestLastAssistantSidecarIgnoresBackfill(t *testing.T) {
	isolateHome(t)
	live := time.Date(2026, 10, 26, 12, 0, 0, 0, time.UTC)
	appendSessionEvent("s", eventlog.Event{
		Source: eventlog.SourceHook,
		Type:   eventlog.TypeAssistantMessage,
		Role:   eventlog.RoleAssistant,
		Text:   "live result",
		TS:     live,
		Meta:   map[string]any{"final": true},
	})
	if got, ok := readLastAssistant("s"); !ok || got.Text != "live result" || !got.Final {
		t.Fatalf("sidecar after live: %+v ok=%v", got, ok)
	}

	appendSessionEvent("s", eventlog.Event{
		Source: eventlog.SourceBackfill,
		Type:   eventlog.TypeAssistantMessage,
		Role:   eventlog.RoleAssistant,
		Text:   "old history",
		TS:     live.Add(-48 * time.Hour),
		Meta:   map[string]any{"backfill": true},
	})
	if got, ok := readLastAssistant("s"); !ok || got.Text != "live result" {
		t.Fatalf("backfill overwrote sidecar: %+v ok=%v", got, ok)
	}

	// Промежуточная заметка нового хода не затирает финальный результат.
	appendSessionEvent("s", eventlog.Event{
		Source: eventlog.SourceHook,
		Type:   eventlog.TypeAssistantNote,
		Role:   eventlog.RoleAssistant,
		Text:   "intermediate note",
		TS:     live.Add(time.Minute),
		Meta:   map[string]any{"final": false},
	})
	if got, ok := readLastAssistant("s"); !ok || got.Text != "live result" {
		t.Fatalf("note overwrote final sidecar: %+v ok=%v", got, ok)
	}
}

func TestEventTextPreview(t *testing.T) {
	if got := eventTextPreview("  a\nb  ", 100); got != "a b" {
		t.Fatalf("preview=%q", got)
	}
	if got := eventTextPreview("abcdef", 3); got != "abc…" {
		t.Fatalf("truncated preview=%q", got)
	}
}
