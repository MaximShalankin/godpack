package main

// cmd_install_test.go — install на чистом HOME и пропуск сервиса
//: в контейнере нет systemd/launchd, но хуки и скиллы
// должны ставиться, а install не должен падать.

import (
	"os"
	"path/filepath"
	"testing"
)

func withInstallSeams(t *testing.T, serviceCalls *int, inContainer bool) {
	t.Helper()
	oldSvc, oldCtr := installServiceFn, inContainerFn
	installServiceFn = func() error { *serviceCalls++; return nil }
	inContainerFn = func() bool { return inContainer }
	t.Cleanup(func() { installServiceFn, inContainerFn = oldSvc, oldCtr })
}

func TestRunInstallNoServiceFlag(t *testing.T) {
	home := isolateHome(t)
	calls := 0
	withInstallSeams(t, &calls, false)

	if err := runInstall(true); err != nil {
		t.Fatalf("runInstall: %v", err)
	}
	if calls != 0 {
		t.Fatalf("service installed despite --no-service (calls=%d)", calls)
	}
	if _, err := os.Stat(filepath.Join(home, ".claude", "settings.json")); err != nil {
		t.Fatalf("hooks not installed on fresh HOME: %v", err)
	}
}

func TestRunInstallSkipsServiceInContainer(t *testing.T) {
	isolateHome(t)
	calls := 0
	withInstallSeams(t, &calls, true)

	if err := runInstall(false); err != nil {
		t.Fatalf("runInstall: %v", err)
	}
	if calls != 0 {
		t.Fatalf("service installed inside container (calls=%d)", calls)
	}
}

func TestRunInstallInstallsServiceOnHost(t *testing.T) {
	isolateHome(t)
	calls := 0
	withInstallSeams(t, &calls, false)

	if err := runInstall(false); err != nil {
		t.Fatalf("runInstall: %v", err)
	}
	if calls != 1 {
		t.Fatalf("service calls = %d, want 1", calls)
	}
}
