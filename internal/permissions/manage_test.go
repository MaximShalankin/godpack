package permissions

// manage_test.go — изменения политики: set_agent,
// grant/revoke/deny/allow, audit.

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/MaximShalankin/godpack/internal/config"
)

func TestApplyPolicyChanges(t *testing.T) {
	var cfg config.PermissionsConfig
	if err := Apply(&cfg, ActionSetAgent, "demo", "", "", AutonomyGated, 300); err != nil {
		t.Fatal(err)
	}
	if p := cfg.Projects["demo"]; p.Agent.Autonomy != AutonomyGated || p.Agent.TimeoutS != 300 {
		t.Fatalf("set_agent: %+v", p)
	}
	if err := Apply(&cfg, ActionSetAgent, "demo", "demo--i001", "", AutonomyFull, 0); err != nil {
		t.Fatal(err)
	}
	if p := cfg.Projects["demo"].Sessions["demo--i001"]; p.Agent.Autonomy != AutonomyFull {
		t.Fatalf("session set_agent: %+v", p)
	}

	if err := Apply(&cfg, ActionGrant, "demo", "", "out.shell.exec", "", 0); err != nil {
		t.Fatal(err)
	}
	if got := cfg.Projects["demo"].Pins.Dangerous; len(got) != 1 || got[0] != "out.shell.exec" {
		t.Fatalf("grant: %v", got)
	}
	if err := Apply(&cfg, ActionDeny, "demo", "", "out.session.send", "", 0); err != nil {
		t.Fatal(err)
	}
	if got := cfg.Projects["demo"].Pins.Deny; len(got) != 1 || got[0] != "out.session.send" {
		t.Fatalf("deny: %v", got)
	}
	if err := Apply(&cfg, ActionAllow, "demo", "", "out.session.send", "", 0); err != nil {
		t.Fatal(err)
	}
	if got := cfg.Projects["demo"].Pins.Deny; len(got) != 0 {
		t.Fatalf("allow не убрал deny: %v", got)
	}
	if err := Apply(&cfg, ActionRevoke, "demo", "", "out.shell.exec", "", 0); err != nil {
		t.Fatal(err)
	}
	if got := cfg.Projects["demo"].Pins.Dangerous; len(got) != 0 {
		t.Fatalf("revoke не убрал грант: %v", got)
	}
	// Сессионные гранты.
	if err := Apply(&cfg, ActionGrant, "demo", "demo--i001", "out.http.request", "", 0); err != nil {
		t.Fatal(err)
	}
	if got := cfg.Projects["demo"].Sessions["demo--i001"].Pins.Dangerous; len(got) != 1 {
		t.Fatalf("session grant: %v", got)
	}
}

func TestApplyValidation(t *testing.T) {
	var cfg config.PermissionsConfig
	cases := []struct {
		action, project, session, pin, autonomy string
	}{
		{"", "demo", "", "", ""},
		{ActionSetAgent, "", "", "", AutonomyFull},
		{ActionSetAgent, "demo", "", "", "gate"},
		{ActionGrant, "demo", "", "notify", ""},
		{ActionDeny, "demo", "", "out.shell", ""},
	}
	for _, tc := range cases {
		if err := Apply(&cfg, tc.action, tc.project, tc.session, tc.pin, tc.autonomy, 0); err == nil {
			t.Errorf("%+v: ожидалась ошибка", tc)
		}
	}
}

func TestAppendAccessAudit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "logs", "access.jsonl")
	rec := AccessRecord{Actor: "cli", Action: ActionGrant, Project: "demo", Pin: "out.shell.exec", OK: true}
	if err := AppendAccessAudit(path, rec); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	if !sc.Scan() {
		t.Fatal("нет строки audit")
	}
	var got AccessRecord
	if err := json.Unmarshal(sc.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Actor != "cli" || got.Action != ActionGrant || got.Project != "demo" || !got.OK || got.TS.IsZero() {
		t.Fatalf("audit: %+v", got)
	}
	fi, _ := os.Stat(path)
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("perms=%o", fi.Mode().Perm())
	}
}
