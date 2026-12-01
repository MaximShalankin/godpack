package main

import (
	"os"
	"testing"
	"time"

	"github.com/MaximShalankin/godpack/internal/instances"
	"github.com/MaximShalankin/godpack/internal/paths"
	usagepkg "github.com/MaximShalankin/godpack/internal/usage"
)

func budgetEntry(t *testing.T, max int64, automation string) (*instances.Service, int64) {
	t.Helper()
	now := time.Now().UTC()
	svc := finishTestSetup(t, instances.Instance{
		Automation: automation, FinishPolicy: "review",
		MaxTokens: &max, CreatedAt: now.Format(time.RFC3339),
	})
	if err := usagepkg.AppendTo(usagepkg.Dir(), usagepkg.Record{
		TS: now, Project: "proj--i001", Backend: "ds", MsgID: "m1",
		In: 80, Out: 30,
	}); err != nil {
		t.Fatal(err)
	}
	return svc, max
}

func TestCheckInstanceBudgetStopsChild(t *testing.T) {
	svc, _ := budgetEntry(t, 100, "nightly")
	oldCfg := pinsLiveConfig
	pinsLiveConfig = func() *Config { return &Config{Enabled: false, Sessions: map[string]*SessionInfo{}} }
	t.Cleanup(func() { pinsLiveConfig = oldCfg })

	old := instanceBudgetStop
	called := false
	instanceBudgetStop = func(session string) error {
		called = true
		if session != "proj--i001" {
			t.Errorf("stop session = %q", session)
		}
		return nil
	}
	t.Cleanup(func() { instanceBudgetStop = old })

	checkInstanceBudget(&Config{Enabled: false, Sessions: map[string]*SessionInfo{}}, "proj--i001")
	if !called {
		t.Fatal("budget stop not called")
	}
	in, _, _ := svc.Get("proj", "i001")
	if in.FinishState != instances.FinishFailed {
		t.Errorf("finish state = %q, want %q", in.FinishState, instances.FinishFailed)
	}
	trace := paths.LogsJoin("instances", "proj--i001", "trace.json")
	if _, err := os.Stat(trace); err != nil {
		t.Errorf("trace missing: %v", err)
	}
}

func TestCheckInstanceBudgetBelowLimit(t *testing.T) {
	budgetEntry(t, 1000, "nightly")
	old := instanceBudgetStop
	called := false
	instanceBudgetStop = func(string) error { called = true; return nil }
	t.Cleanup(func() { instanceBudgetStop = old })

	checkInstanceBudget(&Config{Enabled: false, Sessions: map[string]*SessionInfo{}}, "proj--i001")
	if called {
		t.Fatal("budget stop must not run below the limit")
	}
}

func TestCheckInstanceBudgetSkipsManualChild(t *testing.T) {
	budgetEntry(t, 100, "")
	old := instanceBudgetStop
	called := false
	instanceBudgetStop = func(string) error { called = true; return nil }
	t.Cleanup(func() { instanceBudgetStop = old })

	checkInstanceBudget(&Config{Enabled: false, Sessions: map[string]*SessionInfo{}}, "proj--i001")
	if called {
		t.Fatal("manual child must not be stopped by automation budget")
	}
}
