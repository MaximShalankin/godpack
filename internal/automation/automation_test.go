package automation

// Tests for the automation engine core (Phase 1).
// State-file tests run with TGTMUX_HOME pointed at a tmp dir.

import (
	"fmt"
	"os"
	"testing"
	"time"

	tconfig "github.com/MaximShalankin/godpack/internal/config"
)

// dayString is the reverse of dayNames for building test fixtures.
func dayString(wd time.Weekday) string {
	for s, w := range dayNames {
		if w == wd {
			return s
		}
	}
	panic("unknown weekday")
}

func timeAutomation(at string, days ...string) tconfig.Automation {
	return tconfig.Automation{
		Name:    "test",
		Enabled: true,
		Scope:   tconfig.AutomationScopeProject,
		Project: "__godpack_test_absent__",
		Trigger: tconfig.AutomationTrigger{Type: "time", At: at, Days: days},
		// Уникальное имя: "s" может совпасть с реальной tmux-сессией
		// claude-s на машине разработчика и сломать busy/paneHasDraft-ветки.
		Action: tconfig.AutomationAction{Type: "spawn", Session: "__godpack_test_absent__", Prompt: "p", Workdir: "/tmp"},
	}
}

func TestAutomationDueNow(t *testing.T) {
	// Reference moment: 10:00 local on some day.
	now := time.Date(2026, 9, 18, 10, 0, 0, 0, time.Local)
	today := dayString(now.Weekday())

	cases := []struct {
		name    string
		a       tconfig.Automation
		st      State
		now     time.Time
		wantDue bool
	}{
		{
			name:    "due now, never ran",
			a:       timeAutomation("09:00"),
			now:     now,
			wantDue: true,
		},
		{
			name:    "window in the future",
			a:       timeAutomation("11:00"),
			now:     now,
			wantDue: false,
		},
		{
			name:    "already handled today",
			a:       timeAutomation("09:00"),
			st:      State{LastRun: time.Date(2026, 9, 18, 9, 0, 30, 0, time.Local).Unix()},
			now:     now,
			wantDue: false,
		},
		{
			name:    "window missed beyond max_late (default 120m)",
			a:       timeAutomation("07:00"), // due 07:00, now 10:00 > 07:00+2h
			now:     now,
			wantDue: false,
		},
		{
			name: "custom max_late still open",
			a: func() tconfig.Automation {
				a := timeAutomation("07:00")
				a.Action.MaxLateMin = 240 // 07:00+4h = 11:00 > 10:00
				return a
			}(),
			now:     now,
			wantDue: true,
		},
		{
			name:    "day filter matches today",
			a:       timeAutomation("09:00", today),
			now:     now,
			wantDue: true,
		},
		{
			name:    "day filter excludes today",
			a:       timeAutomation("09:00", dayString((now.Weekday()+1)%7)),
			now:     now,
			wantDue: false,
		},
		{
			name: "midnight crossing: yesterday's late window still fires",
			// yesterday 23:59, now 00:15 next day — catch-up must see it
			a:       timeAutomation("23:59"),
			now:     time.Date(2026, 9, 19, 0, 15, 0, 0, time.Local),
			wantDue: true,
		},
		{
			name: "midnight crossing: yesterday's window too old",
			// yesterday 22:00, now 00:30 — 2.5h later, beyond default max_late
			a:       timeAutomation("22:00"),
			now:     time.Date(2026, 9, 19, 0, 30, 0, 0, time.Local),
			wantDue: false,
		},
		{
			name:    "non-time trigger never due",
			a:       tconfig.Automation{Name: "x", Trigger: tconfig.AutomationTrigger{Type: "file"}},
			now:     now,
			wantDue: false,
		},
		{
			name:    "broken At never due (validation warned at load)",
			a:       timeAutomation("25:99"),
			now:     now,
			wantDue: false,
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			due, ok := DueNow(c.a, c.st, c.now)
			if ok != c.wantDue {
				t.Errorf("DueNow() due=%v (at %v), want %v", ok, due, c.wantDue)
			}
		})
	}
}

// TestAutomationDueNowDayFilterMidnight checks the day filter against the
// WINDOW's day, not the current day: a "yesterday-only" automation must fire
// for yesterday's 23:59 window when now is already past midnight.
func TestAutomationDueNowDayFilterMidnight(t *testing.T) {
	yesterday := time.Date(2026, 9, 18, 0, 0, 0, 0, time.Local)
	now := time.Date(2026, 9, 19, 0, 15, 0, 0, time.Local) // 00:15 next day

	a := timeAutomation("23:59", dayString(yesterday.Weekday()))
	if _, ok := DueNow(a, State{}, now); !ok {
		t.Error("yesterday-window with yesterday's day must be due after midnight")
	}

	a = timeAutomation("23:59", dayString(now.Weekday())) // only "today"
	if _, ok := DueNow(a, State{}, now); ok {
		t.Error("yesterday-window must not fire when the filter matches only today")
	}
}

func TestValidateAutomations(t *testing.T) {
	cfg := &tconfig.Config{Backends: map[string]map[string]string{"gpu": {"X": "1"}}}

	valid := timeAutomation("09:00")
	valid.Action.Backend = "gpu"

	cases := []struct {
		name        string
		mutate      func(*tconfig.Automation)
		wantEnabled bool
	}{
		{"valid stays enabled", func(a *tconfig.Automation) {}, true},
		{"bad time", func(a *tconfig.Automation) { a.Trigger.At = "9" }, false},
		{"unknown day", func(a *tconfig.Automation) { a.Trigger.Days = []string{"monday"} }, false},
		{"unknown trigger", func(a *tconfig.Automation) { a.Trigger.Type = "cron" }, false},
		{"file trigger postponed (not implemented)", func(a *tconfig.Automation) { a.Trigger.Type = "file" }, false},
		{"unknown action", func(a *tconfig.Automation) { a.Action.Type = "teleport" }, false},
		{"spawn without workdir", func(a *tconfig.Automation) { a.Action.Workdir = "" }, false},
		{"inject without workdir is fine", func(a *tconfig.Automation) {
			a.Action.Type = "inject"
			a.Action.Workdir = ""
		}, true},
		{"inject bad if_missing", func(a *tconfig.Automation) {
			a.Action.Type = "inject"
			a.Action.Workdir = ""
			a.Action.IfMissing = "explode"
		}, false},
		{"empty prompt", func(a *tconfig.Automation) { a.Action.Prompt = "" }, false},
		{"empty session", func(a *tconfig.Automation) { a.Action.Session = "" }, false},
		{"unknown backend", func(a *tconfig.Automation) { a.Action.Backend = "nope" }, false},
		{"negative max_late", func(a *tconfig.Automation) { a.Action.MaxLateMin = -5 }, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			a := valid
			c.mutate(&a)
			cfg.Automations = []tconfig.Automation{a}
			Validate(cfg)
			if got := cfg.Automations[0].Enabled; got != c.wantEnabled {
				t.Errorf("Enabled = %v, want %v", got, c.wantEnabled)
			}
		})
	}

	t.Run("duplicate names: second disabled", func(t *testing.T) {
		cfg.Automations = []tconfig.Automation{valid, valid}
		warns := Validate(cfg)
		if !cfg.Automations[0].Enabled || cfg.Automations[1].Enabled {
			t.Errorf("duplicate handling wrong: %+v", cfg.Automations)
		}
		if len(warns) != 1 {
			t.Errorf("duplicate must produce one warning, got %v", warns)
		}
	})

	t.Run("disabled entries are not nagged about", func(t *testing.T) {
		a := valid
		a.Enabled = false
		a.Trigger.At = "garbage" // invalid, but the entry is off
		cfg.Automations = []tconfig.Automation{a}
		if warns := Validate(cfg); len(warns) != 0 {
			t.Errorf("disabled entry must not warn, got %v", warns)
		}
		if cfg.Automations[0].Enabled {
			t.Error("disabled entry was re-enabled")
		}
	})
}

func TestAutomationStateRoundtrip(t *testing.T) {
	home := t.TempDir()
	t.Setenv("TGTMUX_HOME", home)  // state lives in the data root
	t.Setenv("GODPACK_HOME", home) // D-2: paths.Home читает GODPACK_HOME первым

	// Missing file → empty state, no error.
	if st := LoadState(); len(st) != 0 {
		t.Fatalf("expected empty state, got %v", st)
	}

	want := StateFile{
		"morning": {LastRun: 1700000000, LastOutcome: OutcomeExecuted, NotifiedAt: 1700000001},
	}
	if err := SaveState(want); err != nil {
		t.Fatalf("SaveState: %v", err)
	}
	got := LoadState()
	if got["morning"] != want["morning"] {
		t.Errorf("roundtrip mismatch: %+v vs %+v", got["morning"], want["morning"])
	}

	// No leftover tmp file.
	if _, err := os.Stat(StatePath() + ".tmp"); !os.IsNotExist(err) {
		t.Error("state .tmp file left behind")
	}

	// Corrupt file → empty state, no panic.
	os.WriteFile(StatePath(), []byte("{broken"), 0600)
	if st := LoadState(); len(st) != 0 {
		t.Errorf("corrupt state should yield empty map, got %v", st)
	}
}

// --- Phase 2: busy marker + missed windows ---

func TestBusyMarkerLifecycle(t *testing.T) {
	name := "zztest-busy-lifecycle"
	defer ClearBusy(name)

	if IsBusy(name) {
		t.Error("no marker → must be idle")
	}
	MarkBusy(name)
	if !IsBusy(name) {
		t.Error("fresh marker → must be busy")
	}
	ClearBusy(name)
	if IsBusy(name) {
		t.Error("cleared marker → must be idle")
	}

	// Stale marker (older than TTL) → idle (crash-safety).
	stale := time.Now().Add(-BusyMarkerTTL - time.Minute).Unix()
	os.WriteFile(BusyMarkerPath(name), []byte(fmt.Sprintf("%d", stale)), 0600)
	if IsBusy(name) {
		t.Error("stale marker → must be idle")
	}

	// Corrupt marker → busy (safe side: spawn must not kill on a corrupt read).
	os.WriteFile(BusyMarkerPath(name), []byte("garbage"), 0600)
	if !IsBusy(name) {
		t.Error("corrupt marker → must be busy (safe side)")
	}
	ClearBusy(name)

	// Touch creates nothing when the marker is absent.
	TouchBusyIfExists(name)
	if IsBusy(name) {
		t.Error("touch must not create a phantom marker")
	}
}

func TestAutomationMissedWindow(t *testing.T) {
	now := time.Date(2026, 9, 18, 12, 0, 0, 0, time.Local) // 12:00 local
	today := dayString(now.Weekday())

	cases := []struct {
		name string
		a    tconfig.Automation
		st   State
		want bool
	}{
		{"missed unhandled", timeAutomation("09:00"), State{}, true},
		{"handled (executed)", timeAutomation("09:00"),
			State{LastRun: time.Date(2026, 9, 18, 9, 0, 0, 0, time.Local).Unix()}, false},
		{"handled (marked skipped)", timeAutomation("09:00"),
			State{LastRun: time.Date(2026, 9, 18, 9, 0, 0, 0, time.Local).Unix(), LastOutcome: OutcomeSkippedLate}, false},
		{"window still open", timeAutomation("11:30"), State{}, false}, // 11:30+2h > 12:00
		{"day filter excludes", timeAutomation("09:00", dayString((now.Weekday()+1)%7)), State{}, false},
		{"day filter includes", timeAutomation("09:00", today), State{}, true},
		{"future window", timeAutomation("13:00"), State{}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if _, ok := MissedWindow(c.a, c.st, now); ok != c.want {
				t.Errorf("missed=%v, want %v", ok, c.want)
			}
		})
	}
}
