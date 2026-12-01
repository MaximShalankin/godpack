package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// п1: деплой обновляет скиллы без ручных шагов. Механизм —
// `godpack install --skills-only`: только скиллы, без хуков и сервиса.
func TestRunInstallSkillsOnly(t *testing.T) {
	oldHook, oldSkill, oldService := installHookFn, installSkillFn, installServiceFn
	t.Cleanup(func() {
		installHookFn, installSkillFn, installServiceFn = oldHook, oldSkill, oldService
	})

	hookCalled, skillCalled, serviceCalled := false, false, false
	installHookFn = func() error { hookCalled = true; return nil }
	installSkillFn = func() error { skillCalled = true; return nil }
	installServiceFn = func() error { serviceCalled = true; return nil }

	if err := runInstallSkillsOnly(); err != nil {
		t.Fatalf("runInstallSkillsOnly: %v", err)
	}
	if !skillCalled {
		t.Error("skills step must run")
	}
	if hookCalled {
		t.Error("hooks must not be touched by --skills-only")
	}
	if serviceCalled {
		t.Error("service must not be touched by --skills-only")
	}
}

// Деплой-путь вызывает установку скиллов после копирования бинаря и до
// рестарта listener'а — контракт на scripts/deploy.sh (шов: текст скрипта).
func TestDeployScriptInstallsSkills(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "scripts", "deploy.sh"))
	if err != nil {
		t.Skipf("deploy.sh not readable: %v", err)
	}
	script := string(data)
	skillCall := strings.Index(script, "install --skills-only")
	if skillCall < 0 {
		t.Fatal("deploy.sh must call `install --skills-only`")
	}
	binaryCopy := strings.LastIndex(script[:skillCall], "install_binary \"$TMP\"")
	if binaryCopy < 0 {
		t.Fatal("skills install must come after install_binary \"$TMP\"")
	}
	restart := strings.Index(script[skillCall:], "restart_listener")
	if restart < 0 {
		t.Fatal("skills install must come before restart_listener (cheap step first, service untouched on failure)")
	}
}
