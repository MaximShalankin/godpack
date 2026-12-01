package paths

// rundir_test.go — каталог координации сессии.

import (
	"path/filepath"
	"testing"
)

func TestRunDirAndResolver(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GODPACK_HOME", home)
	t.Setenv("TGTMUX_HOME", "")

	want := filepath.Join(home, ".godpack-run")
	if got := RunDir(); got != want {
		t.Fatalf("RunDir = %q, want %q", got, want)
	}
	if got := RunFile("x"); got != filepath.Join(want, "x") {
		t.Fatalf("RunFile = %q", got)
	}
	if got := RunDirFor("host"); got != want { // resolver nil
		t.Fatalf("RunDirFor without resolver = %q", got)
	}

	old := RunDirResolver
	t.Cleanup(func() { RunDirResolver = old })
	contDir := filepath.Join(home, ".godpack-containers", "cont", "gp-home", ".godpack-run")
	RunDirResolver = func(session string) string {
		if session == "cont" {
			return contDir
		}
		return ""
	}
	if got := RunDirFor("cont"); got != contDir {
		t.Fatalf("RunDirFor(cont) = %q, want %q", got, contDir)
	}
	if got := RunFileFor("cont", "y"); got != filepath.Join(contDir, "y") {
		t.Fatalf("RunFileFor = %q", got)
	}
	if got := RunDirFor("host"); got != want {
		t.Fatalf("RunDirFor(host) = %q, want %q", got, want)
	}
}
