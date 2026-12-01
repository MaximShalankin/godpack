package main

// Тесты, оставшиеся в main после волны internal/automation:
// сохранение конфига, withConfigUpdate и defer-решение воркера (зависит от
// peak.go). Ядро движка тестируется в internal/automation.
//
// CLAUDE.md rule: anything touching config/state files runs with HOME pointed
// at a tmp dir.

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func timeAutomation(at string, days ...string) Automation {
	return Automation{
		Name:    "test",
		Enabled: true,
		Trigger: AutomationTrigger{Type: "time", At: at, Days: days},
		// Уникальное имя: "s" может совпасть с реальной tmux-сессией
		// claude-s на машине разработчика и сломать busy/paneHasDraft-ветки.
		Action: AutomationAction{Type: "spawn", Session: "__godpack_test_absent__", Prompt: "p", Workdir: "/tmp"},
	}
}

func TestSaveConfigAtomicConcurrent(t *testing.T) {
	home := isolateHome(t)

	// Seed a config file so loadConfig works.
	seed := &Config{BotToken: "t", ChatID: 1, Enabled: true}
	if err := saveConfig(seed); err != nil {
		t.Fatal(err)
	}

	// Hammer concurrent saves; the file must always be valid JSON afterwards
	// (atomic rename) — no truncation windows.
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			saveConfig(&Config{BotToken: "t", ChatID: int64(i), Enabled: true})
		}(i)
	}
	wg.Wait()

	data, err := os.ReadFile(filepath.Join(home, ".godpack.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatalf("config corrupt after concurrent saves: %v\n%s", err, data)
	}

	// Permissions stay 0600.
	fi, _ := os.Stat(filepath.Join(home, ".godpack.json"))
	if fi.Mode().Perm() != 0600 {
		t.Errorf("config perms = %o, want 600", fi.Mode().Perm())
	}
}

func TestWithConfigUpdate(t *testing.T) {
	isolateHome(t)

	if err := saveConfig(&Config{BotToken: "t", ChatID: 1, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	// Serialized read-modify-write.
	if err := withConfigUpdate(func(cfg *Config) error {
		cfg.Automations = append(cfg.Automations, timeAutomation("09:00"))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	cfg, err := loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Automations) != 1 || cfg.Automations[0].Name != "test" {
		t.Errorf("automation not persisted: %+v", cfg.Automations)
	}

	// fn error → nothing is written.
	if err := withConfigUpdate(func(cfg *Config) error {
		cfg.ChatID = 999
		return fmt.Errorf("boom")
	}); err == nil {
		t.Fatal("expected error")
	}
	cfg, _ = loadConfig()
	if cfg.ChatID != 1 {
		t.Errorf("failed update leaked into config: chat_id=%d", cfg.ChatID)
	}
}

// --- Phase 2: defer-решение воркера ---

func TestAutomationDeferReason(t *testing.T) {
	// No tmux session exists in unit tests → busy branch is skipped for
	// spawn/inject; peak branch is exercised with a window covering now.
	peakNow := time.Now().In(mskLocation())
	start := peakNow.Add(-time.Hour)
	end := peakNow.Add(time.Hour)
	// PeakWindow times are UTC; convert MSK wall times back to UTC.
	toUTC := func(t time.Time) string { return t.UTC().Format("15:04") }

	cfg := &Config{
		DefaultBackend: "gpu",
		Backends:       map[string]map[string]string{"gpu": {"X": "1"}},
		PeakWindows: map[string][]PeakWindow{
			"gpu": {{Start: toUTC(start), End: toUTC(end)}},
		},
	}

	a := timeAutomation("09:00")
	a.Action.AvoidPeak = true
	if got := automationDeferReason(cfg, a); got != "peak" {
		t.Errorf("avoid_peak inside window → %q, want peak", got)
	}

	a.Action.AvoidPeak = false
	if got := automationDeferReason(cfg, a); got != "" {
		t.Errorf("avoid_peak off → %q, want \"\"", got)
	}
}
