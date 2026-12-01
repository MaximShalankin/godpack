package main

// logdebug_test.go —: дебаг-лог хуков под изолированным
// GODPACK_HOME пишется в корень прогона, а не в общий /tmp.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLogDebugWritesToIsolatedHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GODPACK_HOME", home)
	t.Setenv("TGTMUX_HOME", home)

	oldCtr := inContainerFn
	inContainerFn = func() bool { return false }
	t.Cleanup(func() { inContainerFn = oldCtr })

	logDebug("isotest %s", "marker-042")

	data, err := os.ReadFile(filepath.Join(home, "godpack-hook-debug.log"))
	if err != nil {
		t.Fatalf("isolated debug log not written: %v", err)
	}
	if !strings.Contains(string(data), "isotest marker-042") {
		t.Fatalf("debug log missing entry: %q", data)
	}
}
