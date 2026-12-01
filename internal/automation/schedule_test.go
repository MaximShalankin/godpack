package automation

// Tests for the schedule surface of automations (Phase 3):
// next-run calculation and card rendering.

import (
	"strings"
	"testing"
	"time"

	tconfig "github.com/MaximShalankin/godpack/internal/config"
)

func TestNextAutomationRun(t *testing.T) {
	now := time.Date(2026, 9, 18, 10, 0, 0, 0, time.Local) // Friday 10:00

	// daily 11:00 → today 11:00
	a := timeAutomation("11:00")
	if got := NextRun(a, now); got.Format("15:04") != "11:00" || got.Day() != now.Day() {
		t.Errorf("daily later today → %v", got)
	}

	// daily 09:00 → tomorrow 09:00
	a = timeAutomation("09:00")
	if got := NextRun(a, now); got.Day() != now.AddDate(0, 0, 1).Day() {
		t.Errorf("daily earlier today → %v (want tomorrow)", got)
	}

	// weekdays 09:00 on Friday 10:00 → Monday
	a = timeAutomation("09:00", "mon", "tue", "wed", "thu", "fri")
	got := NextRun(a, now)
	if got.Weekday() != time.Monday {
		t.Errorf("weekdays on Fri evening → %v (%s), want Monday", got, got.Weekday())
	}

	// broken At → zero
	a = timeAutomation("25:99")
	if got := NextRun(a, now); !got.IsZero() {
		t.Errorf("broken At → %v, want zero", got)
	}
}

func TestFormatAutomationCard(t *testing.T) {
	now := time.Date(2026, 9, 18, 10, 0, 0, 0, time.Local)
	cfg := &tconfig.Config{DefaultBackend: "gpu"}

	a := timeAutomation("09:00")
	a.Name = "morning"
	a.Project = "morning-ritual"
	a.Action.Session = "morning-ritual"
	a.Action.AvoidPeak = true

	st := State{
		LastDue:     time.Date(2026, 9, 17, 9, 0, 0, 0, time.Local).Unix(),
		LastOutcome: OutcomeExecuted,
	}
	card := FormatCard(cfg, a, st, now)
	for _, want := range []string{"[проект morning-ritual]", "morning", "daily 09:00", "spawn morning-ritual", "backend: gpu", "avoid_peak", "✅", "завтра 09:00"} {
		if !strings.Contains(card, want) {
			t.Errorf("card missing %q:\n%s", want, card)
		}
	}

	// Disabled automation shows the marker and no next run.
	a.Enabled = false
	card = FormatCard(cfg, a, State{}, now)
	if !strings.Contains(card, "⏸ выключена") {
		t.Errorf("disabled marker missing:\n%s", card)
	}
	if strings.Contains(card, "следующий") {
		t.Errorf("disabled automation must not advertise next run:\n%s", card)
	}
}
