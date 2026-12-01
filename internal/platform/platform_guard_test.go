package platform

// platform_guard_test.go — изоляционные гаранды установки сервиса
//: изолированный прогон не грузит launchd/systemd, а
// загруженный job другого контура не подменяется. Все внешние команды
// подменены — тесты не трогают живой launchd/systemd.

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// withRunCmd подменяет шов внешних команд; fatal — непредусмотренный
// вызов (например, unload живого job'а).
func withRunCmd(t *testing.T, fn func(name string, args ...string) ([]byte, error)) {
	t.Helper()
	old := runCmd
	runCmd = fn
	t.Cleanup(func() { runCmd = old })
}

// unsetIsolation — штатный (не изолированный) контур.
func unsetIsolation(t *testing.T, home string) {
	t.Helper()
	t.Setenv("HOME", home)
	t.Setenv("GODPACK_HOME", "")
	t.Setenv("TGTMUX_HOME", "")
}

func TestInstallSkipsServiceWhenIsolated(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GODPACK_HOME", home)
	t.Setenv("TGTMUX_HOME", "")

	var calls []string
	withRunCmd(t, func(name string, args ...string) ([]byte, error) {
		calls = append(calls, name+" "+strings.Join(args, " "))
		return nil, nil
	})

	if err := Install("/bin/true"); err != nil {
		t.Fatalf("isolated Install: %v", err)
	}
	if len(calls) != 0 {
		t.Fatalf("isolated install ran commands: %v", calls)
	}
	if _, err := os.Stat(filepath.Join(home, "Library", "LaunchAgents")); !os.IsNotExist(err) {
		t.Fatalf("isolated install created LaunchAgents (stat err=%v)", err)
	}
}

func TestLaunchdRefusesForeignJob(t *testing.T) {
	if Detect() != Launchd {
		t.Skip("launchd-only")
	}
	home := t.TempDir()
	unsetIsolation(t, home)
	foreign := filepath.Join(t.TempDir(), "Library", "LaunchAgents", "com.godpack.plist")

	var loads int
	withRunCmd(t, func(name string, args ...string) ([]byte, error) {
		if name != "launchctl" {
			t.Fatalf("unexpected command %s %v", name, args)
		}
		switch args[0] {
		case "list":
			return []byte(`{"Label" = "com.godpack";}`), nil
		case "print":
			return []byte(fmt.Sprintf("gui/501/com.godpack = {\n\tpath = %s\n\tstate = running\n}\n", foreign)), nil
		case "load", "unload":
			loads++
			return nil, nil
		}
		t.Fatalf("unexpected launchctl call %v", args)
		return nil, nil
	})

	err := Install("/bin/true")
	if err == nil || !strings.Contains(err.Error(), "refusing to replace") {
		t.Fatalf("foreign job not refused: err=%v", err)
	}
	if loads != 0 {
		t.Fatalf("foreign job was unloaded/loaded (%d calls)", loads)
	}
	if _, err := os.Stat(filepath.Join(home, "Library", "LaunchAgents", "com.godpack.plist")); !os.IsNotExist(err) {
		t.Fatalf("plist written despite refusal (stat err=%v)", err)
	}
}

func TestLaunchdRefusesWhenJobPathUnknown(t *testing.T) {
	if Detect() != Launchd {
		t.Skip("launchd-only")
	}
	home := t.TempDir()
	unsetIsolation(t, home)

	loads := 0
	withRunCmd(t, func(name string, args ...string) ([]byte, error) {
		switch {
		case name == "launchctl" && args[0] == "list":
			return nil, nil
		case name == "launchctl" && args[0] == "print":
			return nil, fmt.Errorf("print failed")
		case name == "launchctl" && (args[0] == "load" || args[0] == "unload"):
			loads++
		}
		return nil, nil
	})

	err := Install("/bin/true")
	if err == nil || !strings.Contains(err.Error(), "refusing to replace") {
		t.Fatalf("unknown-path job not refused: err=%v", err)
	}
	if loads != 0 {
		t.Fatalf("job touched despite refusal (%d calls)", loads)
	}
}

func TestLaunchdTakesOverOwnJob(t *testing.T) {
	if Detect() != Launchd {
		t.Skip("launchd-only")
	}
	home := t.TempDir()
	unsetIsolation(t, home)
	own := filepath.Join(home, "Library", "LaunchAgents", "com.godpack.plist")

	var loaded bool
	withRunCmd(t, func(name string, args ...string) ([]byte, error) {
		if name != "launchctl" {
			t.Fatalf("unexpected command %s %v", name, args)
		}
		switch args[0] {
		case "list":
			return nil, nil
		case "print":
			return []byte("path = " + own + "\n"), nil
		case "unload":
			return nil, nil
		case "load":
			loaded = true
			return nil, nil
		}
		t.Fatalf("unexpected launchctl call %v", args)
		return nil, nil
	})

	if err := Install("/bin/true"); err != nil {
		t.Fatalf("own job install: %v", err)
	}
	if !loaded {
		t.Fatal("own job was not loaded")
	}
	if _, err := os.Stat(own); err != nil {
		t.Fatalf("plist not written: %v", err)
	}
}

func TestInstallSystemdRefusesForeignUnit(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	withRunCmd(t, func(name string, args ...string) ([]byte, error) {
		if name == "systemctl" && len(args) > 1 && args[1] == "show" {
			return []byte("FragmentPath=/etc/systemd/user/godpack.service\n"), nil
		}
		t.Fatalf("unexpected command %s %v", name, args)
		return nil, nil
	})

	err := installSystemd(home, "/bin/true")
	if err == nil || !strings.Contains(err.Error(), "refusing to replace") {
		t.Fatalf("foreign unit not refused: err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(home, ".config", "systemd", "user", "godpack.service")); !os.IsNotExist(err) {
		t.Fatalf("unit written despite refusal (stat err=%v)", err)
	}
}

func TestInstallSystemdTakesOverOwnUnit(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	own := filepath.Join(home, ".config", "systemd", "user", "godpack.service")

	var started bool
	withRunCmd(t, func(name string, args ...string) ([]byte, error) {
		if name != "systemctl" {
			t.Fatalf("unexpected command %s %v", name, args)
		}
		switch args[1] {
		case "show":
			return []byte("FragmentPath=" + own + "\n"), nil
		case "daemon-reload", "enable":
			return nil, nil
		case "start":
			started = true
			return nil, nil
		}
		t.Fatalf("unexpected systemctl call %v", args)
		return nil, nil
	})

	if err := installSystemd(home, "/bin/true"); err != nil {
		t.Fatalf("own unit install: %v", err)
	}
	if !started {
		t.Fatal("own unit was not started")
	}
	if _, err := os.Stat(own); err != nil {
		t.Fatalf("unit not written: %v", err)
	}
}
