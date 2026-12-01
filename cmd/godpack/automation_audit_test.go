package main

// automation_audit_test.go P1: запуск автоматики пишет
// audit-событие с actor system:scheduler (раньше аудита не было).

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/MaximShalankin/godpack/internal/eventlog"
)

func TestAutomationAuditActor(t *testing.T) {
	home := isolateHome(t)
	a := Automation{
		Name:   "nightly",
		Action: AutomationAction{Type: "spawn", Session: "proj"},
	}
	started := time.Now()
	auditAutomationRun(a, started, nil)
	auditAutomationRun(a, started, errors.New("boom"))

	lg := eventlog.New(filepath.Join(home, ".godpack-logs", "events"))
	rr, err := lg.ReadTail("proj", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(rr.Events) != 2 {
		t.Fatalf("аудит-событий: %d, want 2", len(rr.Events))
	}
	ok := rr.Events[0]
	if ok.Type != eventlog.TypeAction || ok.Source != eventlog.SourceSystem {
		t.Fatalf("неверные type/source: %+v", ok)
	}
	if ok.Meta["action"] != "automation:nightly type:spawn" || ok.Meta["ok"] != true {
		t.Fatalf("meta успеха: %+v", ok.Meta)
	}
	if ok.Meta["actor"] != "system:scheduler" {
		t.Fatalf("actor=%v, want system:scheduler", ok.Meta["actor"])
	}
	failed := rr.Events[1]
	if failed.Meta["ok"] != false || failed.Meta["error"] != "boom" {
		t.Fatalf("meta ошибки: %+v", failed.Meta)
	}
	if failed.Meta["actor"] != "system:scheduler" {
		t.Fatalf("actor ошибки=%v, want system:scheduler", failed.Meta["actor"])
	}
}
