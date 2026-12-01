package tmuxx

import (
	"strings"
	"testing"
)

func TestContainerRunArg(t *testing.T) {
	got := containerRunArg("godpack-proj", "/Users/u/my proj", "/usr/local/bin/godpack", false)
	for _, want := range []string{
		"docker exec -it",
		"-w '/Users/u/my proj'",
		"'godpack-proj'",
		"'/usr/local/bin/godpack' run",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("containerRunArg missing %q: %s", want, got)
		}
	}
	if strings.HasSuffix(got, " -c") {
		t.Errorf("unexpected -c: %s", got)
	}
}

func TestContainerRunArgContinue(t *testing.T) {
	got := containerRunArg("c", "/w", "/g", true)
	if !strings.HasSuffix(got, " run -c") {
		t.Errorf("want run -c suffix: %s", got)
	}
}

func TestContainerCommandRunArg(t *testing.T) {
	got := containerCommandRunArg("godpack-gen", "/w x", []string{"codex", "--oss", "a b"})
	for _, want := range []string{
		"docker exec -it",
		"-w '/w x'",
		"'godpack-gen'",
		"'codex'",
		"'--oss'",
		"'a b'",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("containerCommandRunArg missing %q: %s", want, got)
		}
	}
	if err := CreateContainerCommandSession("", "w", "c", []string{"bin"}); err == nil {
		t.Fatal("want error for empty name")
	}
	if err := CreateContainerCommandSession("n", "w", "c", nil); err == nil {
		t.Fatal("want error for empty argv")
	}
}

func TestCreateContainerSessionEmptyArgs(t *testing.T) {
	if err := CreateContainerSession("", "x", "/w", "c", "/g", false); err == nil {
		t.Fatal("want error for empty args")
	}
	if err := CreateContainerSession("x", "x", "/w", "", "/g", false); err == nil {
		t.Fatal("want error for empty container")
	}
}
