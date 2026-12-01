package main

import (
	"testing"

	"github.com/MaximShalankin/godpack/internal/pins"
)

func TestAutomationEventMatches(t *testing.T) {
	a := &Automation{
		Name:    "on-fail",
		Enabled: true,
		Trigger: AutomationTrigger{Type: "event", Kinds: []string{"failed"}},
		Action:  AutomationAction{Type: "inject", Session: "parent", Prompt: "p"},
	}
	evFail := pins.Event{Pin: "in.instance.event", Payload: map[string]any{"kind": "failed"}}
	evCreated := pins.Event{Pin: "in.instance.event", Payload: map[string]any{"kind": "created"}}
	if !automationEventMatches(a, evFail) {
		t.Fatal("failed must match")
	}
	if automationEventMatches(a, evCreated) {
		t.Fatal("created must not match kinds=failed")
	}
	a.Enabled = false
	if automationEventMatches(a, evFail) {
		t.Fatal("disabled automation must not match")
	}
	a.Enabled = true
	a.Trigger.Type = "time"
	if automationEventMatches(a, evFail) {
		t.Fatal("time trigger must not match")
	}
}

func TestHandleAutomationEventDispatch(t *testing.T) {
	cfg := &Config{Automations: []Automation{
		{Name: "a", Enabled: true, Trigger: AutomationTrigger{Type: "event", Kinds: []string{"failed"}}},
		{Name: "b", Enabled: true, Trigger: AutomationTrigger{Type: "event", Kinds: []string{"merged"}}},
		{Name: "c", Enabled: true, Trigger: AutomationTrigger{Type: "time", At: "09:00"}},
	}}
	oldCfg, oldRun := automationEventConfig, automationEventRun
	automationEventConfig = func() *Config { return cfg }
	var ran []string
	automationEventRun = func(name string) { ran = append(ran, name) }
	t.Cleanup(func() { automationEventConfig, automationEventRun = oldCfg, oldRun })

	handleAutomationEvent(pins.Event{
		Pin: "in.instance.event", Payload: map[string]any{"kind": "failed"},
	})
	if len(ran) != 1 || ran[0] != "a" {
		t.Fatalf("ran = %v, want [a]", ran)
	}
}
