package hooks

// transcript_pointer_test.go — указатель сессия→транскрипт (C).

import (
	"os"
	"path/filepath"
	"testing"
)

func TestTranscriptPointerRoundtrip(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GODPACK_HOME", home)
	t.Setenv("TGTMUX_HOME", "")

	transcript := filepath.Join(t.TempDir(), "session.jsonl")
	if err := os.WriteFile(transcript, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := WriteTranscriptPointer("sx-alpha", transcript); err != nil {
		t.Fatalf("WriteTranscriptPointer: %v", err)
	}
	if got := ReadTranscriptPointer("sx-alpha"); got != transcript {
		t.Fatalf("ReadTranscriptPointer = %q, want %q", got, transcript)
	}
	// Разные сессии — разные указатели.
	if got := ReadTranscriptPointer("sx-beta"); got != "" {
		t.Fatalf("pointer leaked between sessions: %q", got)
	}
}

func TestTranscriptPointerIgnoresStaleFile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GODPACK_HOME", home)
	t.Setenv("TGTMUX_HOME", "")

	transcript := filepath.Join(t.TempDir(), "gone.jsonl")
	if err := os.WriteFile(transcript, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := WriteTranscriptPointer("sx-alpha", transcript); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(transcript); err != nil {
		t.Fatal(err)
	}
	if got := ReadTranscriptPointer("sx-alpha"); got != "" {
		t.Fatalf("stale pointer returned %q, want empty", got)
	}
}

func TestTranscriptPointerEmptyWritesNoop(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GODPACK_HOME", home)
	t.Setenv("TGTMUX_HOME", "")

	if err := WriteTranscriptPointer("", "/x.jsonl"); err != nil {
		t.Fatal(err)
	}
	if err := WriteTranscriptPointer("sx-alpha", ""); err != nil {
		t.Fatal(err)
	}
	if got := ReadTranscriptPointer("sx-alpha"); got != "" {
		t.Fatalf("empty write created pointer: %q", got)
	}
}
