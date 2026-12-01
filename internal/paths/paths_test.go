package paths

import (
	"os"
	"path/filepath"
	"testing"
)

// Р3.2 /: GODPACK_HOME переопределяет корень всех дата-файлов.
func TestGODPACKHomeOverride(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("GODPACK_HOME", tmp)
	t.Setenv("TGTMUX_HOME", "")

	if got := Home(); got != tmp {
		t.Errorf("Home() = %q, want %q", got, tmp)
	}
	if got, want := File(".godpack.json"), filepath.Join(tmp, ".godpack.json"); got != want {
		t.Errorf("File() = %q, want %q", got, want)
	}
	if got, want := LogsJoin("events"), filepath.Join(tmp, ".godpack-logs", "events"); got != want {
		t.Errorf("LogsJoin() = %q, want %q", got, want)
	}
}

// Старый TGTMUX_HOME ещё работает как fallback на время миграции.
func TestLegacyTGTMUXHomeFallback(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("GODPACK_HOME", "")
	t.Setenv("TGTMUX_HOME", tmp)

	if got := Home(); got != tmp {
		t.Errorf("Home() = %q, want legacy %q", got, tmp)
	}
}

// GODPACK_HOME приоритетнее legacy-переменной.
func TestGODPACKHomeWinsOverLegacy(t *testing.T) {
	newHome := t.TempDir()
	oldHome := t.TempDir()
	t.Setenv("GODPACK_HOME", newHome)
	t.Setenv("TGTMUX_HOME", oldHome)

	if got := Home(); got != newHome {
		t.Errorf("Home() = %q, want %q", got, newHome)
	}
}

// Без переменных корень — домашний каталог пользователя.
func TestDefaultHome(t *testing.T) {
	t.Setenv("GODPACK_HOME", "")
	t.Setenv("TGTMUX_HOME", "")
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("no home dir")
	}
	if got := Home(); got != home {
		t.Errorf("Home() = %q, want %q", got, home)
	}
}

// /071: изолированность детектируется по переопределённому корню.
func TestIsolated(t *testing.T) {
	t.Setenv("GODPACK_HOME", "")
	t.Setenv("TGTMUX_HOME", "")
	if Isolated() {
		t.Error("Isolated() = true without overrides")
	}
	t.Setenv("GODPACK_HOME", t.TempDir())
	if !Isolated() {
		t.Error("Isolated() = false with GODPACK_HOME")
	}
	t.Setenv("GODPACK_HOME", "")
	t.Setenv("TGTMUX_HOME", t.TempDir())
	if !Isolated() {
		t.Error("Isolated() = false with legacy TGTMUX_HOME")
	}
}

// : дебаг-лог изолированного прогона живёт в его корне, не в /tmp.
func TestDebugLogPath(t *testing.T) {
	t.Setenv("GODPACK_HOME", "")
	t.Setenv("TGTMUX_HOME", "")
	if got := DebugLog(); got != "/tmp/godpack-hook-debug.log" {
		t.Errorf("DebugLog() = %q, want legacy /tmp path", got)
	}
	tmp := t.TempDir()
	t.Setenv("GODPACK_HOME", tmp)
	if got, want := DebugLog(), filepath.Join(tmp, "godpack-hook-debug.log"); got != want {
		t.Errorf("DebugLog() = %q, want %q", got, want)
	}
}
