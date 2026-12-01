package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestProxyCLIFlagsAnywhere(t *testing.T) {
	if got := firstPositional([]string{"litellm", "--force"}); got != "litellm" {
		t.Fatalf("firstPositional = %q", got)
	}
	if got := firstPositional([]string{"--tail", "50", "litellm"}); got != "litellm" {
		t.Fatalf("firstPositional with --tail = %q", got)
	}
	if got := firstPositional([]string{"--tail=50", "litellm"}); got != "litellm" {
		t.Fatalf("firstPositional with --tail= = %q", got)
	}
	if got := firstPositional([]string{"--json", "litellm"}); got != "litellm" {
		t.Fatalf("firstPositional with --json = %q", got)
	}
	if !boolFlag([]string{"litellm", "--force"}, "--force") {
		t.Fatal("boolFlag after positional")
	}
	if v, ok := flagValue([]string{"litellm", "--tail", "42"}, "--tail"); !ok || v != "42" {
		t.Fatalf("flagValue = %q/%v", v, ok)
	}
	if v, ok := flagValue([]string{"litellm", "--tail=42"}, "--tail"); !ok || v != "42" {
		t.Fatalf("flagValue = = %q/%v", v, ok)
	}
}

func TestTailLines(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.log")
	if err := os.WriteFile(path, []byte("a\nb\nc\n"), 0600); err != nil {
		t.Fatal(err)
	}
	lines, err := tailLines(path, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(lines) != 2 || lines[0] != "b" || lines[1] != "c" {
		t.Fatalf("tailLines = %#v", lines)
	}
}
