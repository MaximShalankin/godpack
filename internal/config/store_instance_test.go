package config

import "testing"

func TestSnapshotIsolationInstanceActionFields(t *testing.T) {
	mt := int64(1000)
	keep := true
	days := 7
	age := 24
	runs := 5
	force := false
	cfg := &Config{
		Enabled: true,
		Automations: []Automation{{
			Name: "inst",
			Action: AutomationAction{
				Type: "instance", Session: "p", Prompt: "x",
				Import: []string{"vault"}, MaxTokens: &mt,
				KeepOnFailure: &keep, RetentionDays: &days,
				MaxAgeHours: &age, MaxReuseRuns: &runs, ResetForce: &force,
			},
		}},
	}
	s := NewStore(cfg)
	s1 := s.Snapshot()
	s1.Automations[0].Action.Import[0] = "tickets"
	*s1.Automations[0].Action.MaxTokens = 1
	*s1.Automations[0].Action.KeepOnFailure = false
	*s1.Automations[0].Action.RetentionDays = 0
	*s1.Automations[0].Action.MaxAgeHours = 0
	*s1.Automations[0].Action.MaxReuseRuns = 0
	*s1.Automations[0].Action.ResetForce = true

	s2 := s.Snapshot()
	a := s2.Automations[0].Action
	if a.Import[0] != "vault" || *a.MaxTokens != 1000 || !*a.KeepOnFailure ||
		*a.RetentionDays != 7 || *a.MaxAgeHours != 24 || *a.MaxReuseRuns != 5 || *a.ResetForce {
		t.Fatalf("instance fields leaked through snapshot: %+v", a)
	}
}
