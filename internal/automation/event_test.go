package automation

import (
	"testing"

	tconfig "github.com/MaximShalankin/godpack/internal/config"
)

func eventAutomation() tconfig.Automation {
	return tconfig.Automation{
		Name:    "on-child-fail",
		Enabled: true,
		Scope:   "personal",
		Trigger: tconfig.AutomationTrigger{Type: "event", Kinds: []string{"failed"}},
		Action:  tconfig.AutomationAction{Type: "inject", Session: "parent", Prompt: "разбери падение"},
	}
}

func TestEventTriggerValid(t *testing.T) {
	a := eventAutomation()
	cfg := &tconfig.Config{Automations: []tconfig.Automation{a}}
	if warns := Validate(cfg); len(warns) != 0 {
		t.Fatalf("valid event automation warns: %v", warns)
	}
	if !cfg.Automations[0].Enabled {
		t.Fatal("valid event automation was disabled")
	}
	if got := EffectiveEventPin(&cfg.Automations[0]); got != DefaultEventPin {
		t.Errorf("event pin = %q", got)
	}
}

func TestEventTriggerValidation(t *testing.T) {
	cases := []struct {
		name string
		mut  func(*tconfig.Automation)
	}{
		{"event with at", func(a *tconfig.Automation) { a.Trigger.At = "09:00" }},
		{"event unknown kind", func(a *tconfig.Automation) { a.Trigger.Kinds = []string{"exploded"} }},
		{"event wrong pin", func(a *tconfig.Automation) { a.Trigger.Event = "in.agent.event" }},
		{"event with instance action", func(a *tconfig.Automation) {
			a.Action.Type = "instance"
			a.Action.MaxTokens = int64Ptr(1000)
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			a := eventAutomation()
			c.mut(&a)
			cfg := &tconfig.Config{Automations: []tconfig.Automation{a}}
			Validate(cfg)
			if cfg.Automations[0].Enabled {
				t.Fatalf("invalid event automation stayed enabled: %+v", cfg.Automations[0])
			}
		})
	}
}

func TestEventKindAllowed(t *testing.T) {
	if !EventKindAllowed(nil, "failed") {
		t.Fatal("empty kinds must allow any")
	}
	if !EventKindAllowed([]string{"failed", "merged"}, "merged") {
		t.Fatal("merged must match")
	}
	if EventKindAllowed([]string{"failed"}, "created") {
		t.Fatal("created must not match")
	}
	if EventKindAllowed([]string{"failed"}, "") {
		t.Fatal("empty kind must not match a non-empty filter")
	}
}

func int64Ptr(v int64) *int64 { return &v }
