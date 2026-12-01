package main

// automation_busy_test.go —: busy-маркер пишется хуками под
// short-именем сессии (`automation.MarkBusy(sessionName)`), поэтому
// гарды, которые решают «не убивать занятую сессию», должны читать тем
// же ключом, а не `claude-<session>`.

import (
	"fmt"
	"os"
	"testing"

	"github.com/MaximShalankin/godpack/internal/automation"
)

func TestBusyGuardReadsHookMarkerKey(t *testing.T) {
	name := fmt.Sprintf("__godpack_busy_guard_test_%d__", os.Getpid())
	automation.MarkBusy(name) // ровно то, что делает hook UserPromptSubmit
	t.Cleanup(func() { automation.ClearBusy(name) })

	oldTmux, oldDraft := tmuxSessionExists, paneHasDraft
	tmuxSessionExists = func(string) bool { return true }
	paneHasDraft = func(string) bool { return false }
	t.Cleanup(func() { tmuxSessionExists, paneHasDraft = oldTmux, oldDraft })

	cfg := &Config{DefaultBackend: "x"}
	a := Automation{
		Name:    "busy-guard",
		Enabled: true,
		Action:  AutomationAction{Type: "spawn", Session: name, Prompt: "p", Workdir: "/tmp"},
	}
	if got := automationDeferReason(cfg, a); got != "busy" {
		t.Fatalf("spawn defer reason = %q, want busy (marker key must match hook writers)", got)
	}

	a.Action.Type = "inject"
	if got := automationDeferReason(cfg, a); got != "busy" {
		t.Fatalf("inject defer reason = %q, want busy", got)
	}

	// Маркера нет — сессия idle (контроль, что тест не «всегда busy»).
	automation.ClearBusy(name)
	if got := automationDeferReason(cfg, a); got != "" {
		t.Fatalf("after ClearBusy defer reason = %q, want \"\"", got)
	}
}
