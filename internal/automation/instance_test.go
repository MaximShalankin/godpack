package automation

import (
	"strings"
	"testing"

	tconfig "github.com/MaximShalankin/godpack/internal/config"
)

func instanceBaseAction(maxTokens int64) tconfig.AutomationAction {
	return tconfig.AutomationAction{
		Type:      "instance",
		Session:   "parent",
		Prompt:    "do work",
		MaxTokens: &maxTokens,
	}
}

func instanceTestAutomation(a tconfig.AutomationAction) *tconfig.Automation {
	return &tconfig.Automation{
		Name:    "inst",
		Enabled: true,
		Scope:   tconfig.AutomationScopeProject,
		Project: "parent",
		Trigger: tconfig.AutomationTrigger{Type: "time", At: "09:00"},
		Action:  a,
	}
}

func TestInstanceActionValid(t *testing.T) {
	a := instanceTestAutomation(instanceBaseAction(1000))
	if probs := Problems(&tconfig.Config{}, a); len(probs) != 0 {
		t.Fatalf("problems=%v", probs)
	}
}

func TestInstanceActionValidation(t *testing.T) {
	cases := []struct {
		name string
		mut  func(*tconfig.AutomationAction)
		want string
	}{
		{"missing max tokens", func(a *tconfig.AutomationAction) { a.MaxTokens = nil }, "max_tokens"},
		{"negative max tokens", func(a *tconfig.AutomationAction) { v := int64(-1); a.MaxTokens = &v }, "max_tokens"},
		{"workdir", func(a *tconfig.AutomationAction) { a.Workdir = "/tmp/x" }, "workdir"},
		{"if_missing", func(a *tconfig.AutomationAction) { a.IfMissing = "spawn" }, "if_missing"},
		{"bad merge", func(a *tconfig.AutomationAction) { a.Merge = "later" }, "merge"},
		{"bad topic", func(a *tconfig.AutomationAction) { a.Topic = "always" }, "topic"},
		{"bad stream", func(a *tconfig.AutomationAction) { a.Stream = "full" }, "stream"},
		{"bad notify", func(a *tconfig.AutomationAction) { a.Notify = "email" }, "notify"},
		{"bad permissions", func(a *tconfig.AutomationAction) { a.Permissions = "root" }, "permissions"},
		{"bad reuse", func(a *tconfig.AutomationAction) { a.Reuse = "always" }, "reuse"},
		{"bad if_running", func(a *tconfig.AutomationAction) { a.IfRunning = "block" }, "if_running"},
		{"bad import", func(a *tconfig.AutomationAction) { a.Import = []string{"vault", "db"} }, "import"},
		{"all mixed", func(a *tconfig.AutomationAction) { a.Import = []string{"all", "vault"} }, "all"},
		{"negative retention", func(a *tconfig.AutomationAction) { v := -1; a.RetentionDays = &v }, "retention_days"},
		{"negative max age", func(a *tconfig.AutomationAction) { v := -1; a.MaxAgeHours = &v }, "max_age_hours"},
		{"negative reuse runs", func(a *tconfig.AutomationAction) { v := -1; a.MaxReuseRuns = &v }, "max_reuse_runs"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := instanceTestAutomation(instanceBaseAction(1000))
			tc.mut(&a.Action)
			probs := Problems(&tconfig.Config{}, a)
			joined := strings.Join(probs, "; ")
			if !strings.Contains(joined, tc.want) {
				t.Fatalf("problems=%q, want %q", joined, tc.want)
			}
		})
	}
}

func TestInstanceDefaults(t *testing.T) {
	a := &tconfig.AutomationAction{}
	if EffectiveInstanceMerge(a) != "review" || EffectiveInstanceTopic(a) != "none" ||
		EffectiveInstanceStream(a) != "off" || EffectiveInstanceNotify(a) != "none" ||
		EffectiveInstancePermissions(a) != "gated" || EffectiveInstanceReuse(a) != "new" ||
		EffectiveInstanceIfRunning(a) != "skip" {
		t.Fatal("string defaults mismatch")
	}
	if !EffectiveInstanceKeepOnFailure(a) || EffectiveInstanceResetForce(a) {
		t.Fatal("bool defaults mismatch")
	}
	if EffectiveInstanceRetentionDays(a) != 7 || EffectiveInstanceMaxAgeHours(a) != 24 ||
		EffectiveInstanceMaxReuseRuns(a) != 5 {
		t.Fatal("int defaults mismatch")
	}
	zero := 0
	noKeep := false
	force := true
	a = &tconfig.AutomationAction{
		RetentionDays: &zero, MaxAgeHours: &zero, MaxReuseRuns: &zero,
		KeepOnFailure: &noKeep, ResetForce: &force,
	}
	if EffectiveInstanceRetentionDays(a) != 0 || EffectiveInstanceMaxAgeHours(a) != 0 ||
		EffectiveInstanceMaxReuseRuns(a) != 0 || EffectiveInstanceKeepOnFailure(a) ||
		!EffectiveInstanceResetForce(a) {
		t.Fatal("explicit zero/false overrides mismatch")
	}
}
