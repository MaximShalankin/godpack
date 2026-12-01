package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/MaximShalankin/godpack/internal/automation"
	"github.com/MaximShalankin/godpack/internal/eventlog"
	"github.com/MaximShalankin/godpack/internal/instances"
	"github.com/MaximShalankin/godpack/internal/paths"
	"github.com/MaximShalankin/godpack/internal/pins"
)

func reuseRepo(t *testing.T) (base, repo, head string) {
	t.Helper()
	base = t.TempDir()
	repo = filepath.Join(base, "repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	runGitTest(t, "init", "-q", repo)
	runGitTest(t, "-C", repo, "config", "user.email", "t@example.com")
	runGitTest(t, "-C", repo, "config", "user.name", "T")
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitTest(t, "-C", repo, "add", ".")
	runGitTest(t, "-C", repo, "commit", "-qm", "init")
	head = strings.TrimSpace(runGitTest(t, "-C", repo, "rev-parse", "--short", "HEAD"))
	return base, repo, head
}

func reuseInstance(id, child, repo, head, policy, task string) instances.Instance {
	now := time.Now().UTC().Format(time.RFC3339)
	return instances.Instance{
		ID: id, Child: child, Path: repo, Status: instances.StatusActive,
		Automation: "nightly", ReusePolicy: policy, TaskHash: task,
		LastHead: head, FinishState: instances.FinishAwaiting,
		FinishPolicy: automation.InstanceMergeReview,
		BaseCommit:   head, CreatedAt: now, MaxReuseRuns: 2, MaxAgeHours: 24,
	}
}

func TestReuseDeferrable(t *testing.T) {
	in := reuseInstance("i001", "proj--i001", "/tmp/x", "abc", automation.InstanceReuseSameTask, "h")
	if !reuseDeferrable(in) {
		t.Fatal("same-task awaiting child must defer finish")
	}
	in.ReuseRuns = 2
	if reuseDeferrable(in) {
		t.Fatal("max_reuse_runs must stop deferral")
	}
	in = reuseInstance("i001", "proj--i001", "/tmp/x", "abc", automation.InstanceReuseNew, "h")
	if reuseDeferrable(in) {
		t.Fatal("reuse=new must not defer")
	}
}

func TestFinishProviderDefersForReuse(t *testing.T) {
	isolateHome(t)
	_, repo, head := reuseRepo(t)
	svc := instances.NewService(paths.Home())
	if err := svc.RecordCreated("proj", reuseInstance("i001", "proj--i001", repo, head, automation.InstanceReuseSameTask, "h")); err != nil {
		t.Fatal(err)
	}
	oldCfg := pinsLiveConfig
	pinsLiveConfig = func() *Config { return &Config{Enabled: false, Sessions: map[string]*SessionInfo{}} }
	t.Cleanup(func() { pinsLiveConfig = oldCfg })
	old := instanceFinishReview
	instanceFinishReview = func(*ActionContext, bool) error {
		t.Fatal("review must not run for a deferred reuse child")
		return nil
	}
	t.Cleanup(func() { instanceFinishReview = old })

	res, err := instanceFinishProvider(context.Background(), pins.Call{
		Session: "proj--i001", Payload: map[string]any{"session": "proj--i001"},
	})
	if err != nil || !res.OK {
		t.Fatalf("provider: ok=%v err=%v", res.OK, err)
	}
	in, _, _ := svc.Get("proj", "i001")
	if in.FinishState != instances.FinishAwaiting {
		t.Errorf("finish state = %q, want awaiting", in.FinishState)
	}
	if in.LastHead != head {
		t.Errorf("last head = %q, want %q", in.LastHead, head)
	}
}

func TestAutomationReuseSameTask(t *testing.T) {
	isolateHome(t)
	_, repo, head := reuseRepo(t)
	task := automationTaskHash("nightly", "p", "HEAD", "ds")
	svc := instances.NewService(paths.Home())
	if err := svc.RecordCreated("repo", reuseInstance("i001", "repo--i001", repo, head, automation.InstanceReuseSameTask, task)); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{Sessions: map[string]*SessionInfo{"repo": {Path: repo, Backend: "ds"}}}
	a := Automation{Name: "nightly", Action: AutomationAction{
		Type: "instance", Session: "repo", Prompt: "p", Reuse: "same-task",
	}}
	oldTmux, oldBusy, oldDraft := tmuxSessionExists, isClaudeBusy, paneHasDraft
	tmuxSessionExists = func(string) bool { return true }
	isClaudeBusy = func(string) bool { return false }
	paneHasDraft = func(string) bool { return false }
	t.Cleanup(func() { tmuxSessionExists, isClaudeBusy, paneHasDraft = oldTmux, oldBusy, oldDraft })

	oldDeliver := automationReuseDeliver
	called := false
	automationReuseDeliver = func(_ *Config, sess, prompt string, _ eventlog.Source, _ func(string)) (DeliveryResult, error) {
		called = true
		if sess != "repo--i001" || prompt != "p" {
			t.Errorf("deliver = %q %q", sess, prompt)
		}
		return DeliveryResult{}, nil
	}
	t.Cleanup(func() { automationReuseDeliver = oldDeliver })

	handled, err := automationReuseChild(cfg, a, "repo", task)
	if err != nil {
		t.Fatal(err)
	}
	if !handled || !called {
		t.Fatalf("handled=%v called=%v", handled, called)
	}
	in, _, _ := svc.Get("repo", "i001")
	if in.ReuseRuns != 1 {
		t.Errorf("reuse runs = %d, want 1", in.ReuseRuns)
	}
}

func TestAutomationReuseKill(t *testing.T) {
	isolateHome(t)
	base, repo, head := reuseRepo(t)
	svc := instances.NewService(paths.Home())
	inst := reuseInstance("i001", "repo--i001", repo, head, automation.InstanceReuseKill, "h")
	inst.Path = filepath.Join(base, "instances", "repo--i001")
	if err := svc.RecordCreated("repo", inst); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{Sessions: map[string]*SessionInfo{"repo": {Path: repo}}}
	a := Automation{Name: "nightly", Action: AutomationAction{
		Type: "instance", Session: "repo", Prompt: "p", Reuse: "kill",
	}}
	oldTmux, oldBusy, oldDraft := tmuxSessionExists, isClaudeBusy, paneHasDraft
	tmuxSessionExists = func(string) bool { return true }
	isClaudeBusy = func(string) bool { return false }
	paneHasDraft = func(string) bool { return false }
	t.Cleanup(func() { tmuxSessionExists, isClaudeBusy, paneHasDraft = oldTmux, oldBusy, oldDraft })
	old := automationReuseDiscard
	called := false
	automationReuseDiscard = func(_ *ActionContext, _, _ string, _, _ bool, _ string) error {
		called = true
		return nil
	}
	t.Cleanup(func() { automationReuseDiscard = old })

	handled, err := automationReuseChild(cfg, a, "repo", "h")
	if err != nil {
		t.Fatal(err)
	}
	if handled || !called {
		t.Fatalf("handled=%v called=%v", handled, called)
	}
}

func TestAutomationReuseResetForce(t *testing.T) {
	isolateHome(t)
	_, repo, head := reuseRepo(t)
	// Diverge: a commit beyond the base and an untracked file.
	if err := os.WriteFile(filepath.Join(repo, "work.txt"), []byte("work\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitTest(t, "-C", repo, "add", ".")
	runGitTest(t, "-C", repo, "commit", "-qm", "child work")
	if err := os.WriteFile(filepath.Join(repo, "dirty.txt"), []byte("dirty\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	svc := instances.NewService(paths.Home())
	if err := svc.RecordCreated("repo", reuseInstance("i001", "repo--i001", repo, head, automation.InstanceReuseReset, "h")); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{Sessions: map[string]*SessionInfo{"repo": {Path: repo}}}
	a := Automation{Name: "nightly", Action: AutomationAction{
		Type: "instance", Session: "repo", Prompt: "p", Reuse: "reset", ResetForce: boolPtr(true),
	}}
	oldTmux, oldBusy, oldDraft := tmuxSessionExists, isClaudeBusy, paneHasDraft
	tmuxSessionExists = func(string) bool { return true }
	isClaudeBusy = func(string) bool { return false }
	paneHasDraft = func(string) bool { return false }
	t.Cleanup(func() { tmuxSessionExists, isClaudeBusy, paneHasDraft = oldTmux, oldBusy, oldDraft })

	oldDeliver := automationReuseDeliver
	automationReuseDeliver = func(_ *Config, _, _ string, _ eventlog.Source, _ func(string)) (DeliveryResult, error) {
		return DeliveryResult{}, nil
	}
	t.Cleanup(func() { automationReuseDeliver = oldDeliver })

	handled, err := automationReuseChild(cfg, a, "repo", "h")
	if err != nil {
		t.Fatal(err)
	}
	if !handled {
		t.Fatal("reset reuse not handled")
	}
	got := strings.TrimSpace(runGitTest(t, "-C", repo, "rev-parse", "--short", "HEAD"))
	if got != head {
		t.Errorf("HEAD = %q, want base %q", got, head)
	}
	if refs := runGitTest(t, "-C", repo, "for-each-ref", "--format=%(refname)", "refs/godpack/reuse-backup/"); !strings.Contains(refs, "repo--i001") {
		t.Errorf("backup ref missing:\n%s", refs)
	}
}

func TestAutomationReuseTaskChangedAuto(t *testing.T) {
	isolateHome(t)
	_, repo, head := reuseRepo(t)
	svc := instances.NewService(paths.Home())
	inst := reuseInstance("i001", "repo--i001", repo, head, automation.InstanceReuseSameTask, "old")
	inst.FinishPolicy = automation.InstanceMergeAuto
	if err := svc.RecordCreated("repo", inst); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{Sessions: map[string]*SessionInfo{"repo": {Path: repo}}}
	a := Automation{Name: "nightly", Action: AutomationAction{
		Type: "instance", Session: "repo", Prompt: "new", Reuse: "same-task", Merge: "auto",
	}}
	oldTmux, oldBusy, oldDraft := tmuxSessionExists, isClaudeBusy, paneHasDraft
	tmuxSessionExists = func(string) bool { return true }
	isClaudeBusy = func(string) bool { return false }
	paneHasDraft = func(string) bool { return false }
	t.Cleanup(func() { tmuxSessionExists, isClaudeBusy, paneHasDraft = oldTmux, oldBusy, oldDraft })
	oldAuto := automationReuseAuto
	called := false
	automationReuseAuto = func(*ActionContext, bool, bool) error { called = true; return nil }
	t.Cleanup(func() { automationReuseAuto = oldAuto })

	handled, err := automationReuseChild(cfg, a, "repo", automationTaskHash("nightly", "new", "HEAD", ""))
	if err != nil {
		t.Fatal(err)
	}
	if !handled || !called {
		t.Fatalf("handled=%v auto=%v", handled, called)
	}
	in, _, _ := svc.Get("repo", "i001")
	if in.FinishState != instances.FinishMerging {
		t.Errorf("finish state = %q, want %q", in.FinishState, instances.FinishMerging)
	}
}

func TestAutomationReuseTaskChangedFinishes(t *testing.T) {
	isolateHome(t)
	_, repo, head := reuseRepo(t)
	svc := instances.NewService(paths.Home())
	if err := svc.RecordCreated("repo", reuseInstance("i001", "repo--i001", repo, head, automation.InstanceReuseSameTask, "old")); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{Sessions: map[string]*SessionInfo{"repo": {Path: repo}}}
	a := Automation{Name: "nightly", Action: AutomationAction{
		Type: "instance", Session: "repo", Prompt: "new", Reuse: "same-task",
	}}
	oldTmux, oldBusy, oldDraft := tmuxSessionExists, isClaudeBusy, paneHasDraft
	tmuxSessionExists = func(string) bool { return true }
	isClaudeBusy = func(string) bool { return false }
	paneHasDraft = func(string) bool { return false }
	t.Cleanup(func() { tmuxSessionExists, isClaudeBusy, paneHasDraft = oldTmux, oldBusy, oldDraft })

	oldReview := automationReuseReview
	called := false
	automationReuseReview = func(ctx *ActionContext, _ bool) error {
		called = true
		if ctx.Session != "repo--i001" {
			t.Errorf("ctx = %q", ctx.Session)
		}
		return nil
	}
	t.Cleanup(func() { automationReuseReview = oldReview })

	handled, err := automationReuseChild(cfg, a, "repo", automationTaskHash("nightly", "new", "HEAD", ""))
	if err != nil {
		t.Fatal(err)
	}
	if !handled || !called {
		t.Fatalf("handled=%v called=%v", handled, called)
	}
	in, _, _ := svc.Get("repo", "i001")
	if in.FinishState != instances.FinishReviewRequested {
		t.Errorf("finish state = %q", in.FinishState)
	}
}
