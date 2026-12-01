package main

// pins_automation_test.go — Ф2 срез 12: запуск автоматизации вне
// расписания идёт через out.automation.run[automation]; outcome и ошибка
// доходят до вызывающего.

import (
	"errors"
	"testing"

	"github.com/MaximShalankin/godpack/internal/pins"
)

// activateAutomationTestBus поднимает шину с провайдером out.automation.run.
func activateAutomationTestBus(t *testing.T) {
	t.Helper()
	reg := pins.NewRegistry()
	registerCorePins(reg)
	bus := pins.NewBus(reg, pins.DenyDangerous{}, nil)
	if err := bus.RegisterProvider("out.automation.run", "automation", automationRunProvider); err != nil {
		t.Fatalf("provider automation.run: %v", err)
	}
	oldBus, oldActive := pinsBus, pinsBusActive
	pinsBus, pinsBusActive = bus, true
	t.Cleanup(func() { pinsBus, pinsBusActive = oldBus, oldActive })
}

func TestAutomationRunProviderExecutes(t *testing.T) {
	activateAutomationTestBus(t)

	var got string
	old := automationRunSync
	automationRunSync = func(name string) (string, error) {
		got = name
		return "executed", nil
	}
	t.Cleanup(func() { automationRunSync = old })

	res, err := pinsBus.Call(t.Context(), pins.Call{
		Pin: "out.automation.run", Target: "automation",
		Caller:  pins.Principal{Kind: pins.PrincipalOwner, ID: "core"},
		Payload: map[string]any{"name": "morning"},
	})
	if err != nil || !res.OK {
		t.Fatalf("call: ok=%v err=%v", res.OK, err)
	}
	if got != "morning" {
		t.Fatalf("provider got name %q", got)
	}
	if outcome, _ := res.Results[0].Detail["outcome"].(string); outcome != "executed" {
		t.Fatalf("outcome = %q", outcome)
	}
}

func TestAutomationRunProviderError(t *testing.T) {
	activateAutomationTestBus(t)

	old := automationRunSync
	automationRunSync = func(string) (string, error) { return "error", errors.New("boom") }
	t.Cleanup(func() { automationRunSync = old })

	res, err := pinsBus.Call(t.Context(), pins.Call{
		Pin: "out.automation.run", Target: "automation",
		Caller:  pins.Principal{Kind: pins.PrincipalOwner, ID: "core"},
		Payload: map[string]any{"name": "morning"},
	})
	if err != nil {
		t.Fatalf("call: %v", err)
	}
	if res.OK {
		t.Fatal("ожидался OK=false")
	}
	if len(res.Results) == 0 || res.Results[0].Error != "boom" {
		t.Fatalf("results = %+v", res.Results)
	}
}

func TestAutomationRunRequiresName(t *testing.T) {
	activateAutomationTestBus(t)

	called := false
	old := automationRunSync
	automationRunSync = func(string) (string, error) { called = true; return "executed", nil }
	t.Cleanup(func() { automationRunSync = old })

	if _, err := pinsBus.Call(t.Context(), pins.Call{
		Pin: "out.automation.run", Target: "automation",
		Caller:  pins.Principal{Kind: pins.PrincipalOwner, ID: "core"},
		Payload: map[string]any{},
	}); err == nil {
		t.Fatal("ожидалась ошибка схемы")
	}
	if called {
		t.Fatal("провайдер не должен вызываться без name")
	}
}
