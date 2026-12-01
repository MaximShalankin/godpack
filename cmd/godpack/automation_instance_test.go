package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MaximShalankin/godpack/internal/inbox"
	"github.com/MaximShalankin/godpack/internal/instances"
	"github.com/MaximShalankin/godpack/internal/paths"
)

// slice 2: automation.type=instance hands the prompt to a child
// through the same request→claim→create seam as /instance, and creates a
// child topic in slice 2 regardless of the topic policy (headless topic
// suppression is a later slice).
func TestAutomationInstanceCreatesChild(t *testing.T) {
	cfg := &Config{
		GroupID: 1,
		Sessions: map[string]*SessionInfo{
			"parent": {Path: "/tmp/parent", TopicID: 10},
		},
	}
	a := Automation{
		Name:    "nightly",
		Trigger: AutomationTrigger{Type: "time", At: "09:00"},
		Action: AutomationAction{
			Type:    "instance",
			Session: "parent",
			Prompt:  "собери отчёт",
			Ref:     "main",
			Topic:   "child",
			Notify:  "none",
		},
	}

	old := automationInstanceCreate
	t.Cleanup(func() { automationInstanceCreate = old })

	var gotRef, gotActor, gotReason, gotRequestID string
	var gotOpts instanceCreateOptions
	automationInstanceCreate = func(_ *ActionContext, ref, actor, reason, requestID string, _ instances.Zones, opts instanceCreateOptions) (instances.Instance, error) {
		gotRef, gotActor, gotReason, gotRequestID, gotOpts = ref, actor, reason, requestID, opts
		return instances.Instance{
			ID: "i001", Child: "parent--i001", Branch: "inst/i001",
			Path: "/tmp/child", TopicID: 42,
		}, nil
	}

	if err := automationInstance(cfg, a); err != nil {
		t.Fatalf("automationInstance: %v", err)
	}
	if gotRef != "main" {
		t.Errorf("ref = %q, want main", gotRef)
	}
	if gotActor != "automation" {
		t.Errorf("actor = %q, want automation", gotActor)
	}
	if !strings.Contains(gotReason, "nightly") || !strings.Contains(gotReason, "собери отчёт") {
		t.Errorf("reason must carry automation name and prompt: %q", gotReason)
	}
	if gotRequestID == "" {
		t.Error("request id must be non-empty")
	}
	if !gotOpts.CreateTopic {
		t.Error("slice 2 must create a child topic")
	}
}

func TestAutomationInstanceDefaultsRef(t *testing.T) {
	cfg := &Config{
		Sessions: map[string]*SessionInfo{"parent": {Path: "/tmp/parent", TopicID: 10}},
	}
	a := Automation{
		Name: "nightly",
		Action: AutomationAction{
			Type: "instance", Session: "parent", Prompt: "p",
			Topic: "none", Notify: "none",
		},
	}
	old := automationInstanceCreate
	t.Cleanup(func() { automationInstanceCreate = old })
	gotRef := ""
	automationInstanceCreate = func(_ *ActionContext, ref, _, _, _ string, _ instances.Zones, _ instanceCreateOptions) (instances.Instance, error) {
		gotRef = ref
		return instances.Instance{ID: "i001", Child: "parent--i001", Branch: "inst/i001"}, nil
	}
	if err := automationInstance(cfg, a); err != nil {
		t.Fatal(err)
	}
	if gotRef != "HEAD" {
		t.Errorf("ref = %q, want HEAD", gotRef)
	}
}

func TestAutomationInstanceSkipsRunningChild(t *testing.T) {
	isolateHome(t)
	base := t.TempDir()
	repo := filepath.Join(base, "repo")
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

	svc := instances.NewService(paths.Home())
	if err := svc.RecordCreated("repo", instances.Instance{
		ID: "i001", Child: "repo--i001", Status: instances.StatusActive,
		Automation: "nightly", FinishState: instances.FinishAwaiting,
	}); err != nil {
		t.Fatal(err)
	}

	oldTmux, oldBusy, oldDraft := tmuxSessionExists, isClaudeBusy, paneHasDraft
	tmuxSessionExists = func(string) bool { return true }
	isClaudeBusy = func(string) bool { return true }
	paneHasDraft = func(string) bool { return false }
	t.Cleanup(func() {
		tmuxSessionExists, isClaudeBusy, paneHasDraft = oldTmux, oldBusy, oldDraft
	})

	oldCreate := automationInstanceCreate
	called := false
	automationInstanceCreate = func(_ *ActionContext, _, _, _, _ string, _ instances.Zones, _ instanceCreateOptions) (instances.Instance, error) {
		called = true
		return instances.Instance{}, nil
	}
	t.Cleanup(func() { automationInstanceCreate = oldCreate })

	cfg := &Config{GroupID: 1, Sessions: map[string]*SessionInfo{
		"repo": {Path: repo, TopicID: 1},
	}}
	a := Automation{
		Name: "nightly",
		Action: AutomationAction{
			Type: "instance", Session: "repo", Prompt: "p", IfRunning: "skip",
		},
	}
	if err := automationInstance(cfg, a); err != nil {
		t.Fatalf("automationInstance: %v", err)
	}
	if called {
		t.Fatal("a second child must not be created while one is running")
	}
}

// End-to-end acceptance: automation type=instance goes through the real
// request/claim/create path (only tmux/topic/scaffold are stubbed) and the
// registry carries the automation policy used by finish/reuse.
func TestAutomationInstanceCreatesChildEndToEnd(t *testing.T) {
	isolateHome(t)
	base := t.TempDir()
	repo := filepath.Join(base, "repo")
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

	oldTopic, oldStart, oldAlive, oldScaffold, oldSend := instanceCreateTopic, instanceStartTmux, instanceTmuxAlive, instanceScaffold, instanceSendText
	t.Cleanup(func() {
		instanceCreateTopic, instanceStartTmux, instanceTmuxAlive, instanceScaffold, instanceSendText = oldTopic, oldStart, oldAlive, oldScaffold, oldSend
	})
	instanceCreateTopic = func(_ *Config, _ string) (int64, error) { return 777, nil }
	instanceStartTmux = func(_, _, _ string, _ bool) error { return nil }
	instanceTmuxAlive = func(string) bool { return true }
	instanceScaffold = func(string) {}
	var sent string
	instanceSendText = func(_, text string) error { sent = text; return nil }

	maxTokens := int64(1000)
	retention := 3
	cfg := &Config{GroupID: 1, Sessions: map[string]*SessionInfo{
		"repo": {Path: repo, TopicID: 1, Backend: "ds"},
	}}
	a := Automation{
		Name: "nightly", Enabled: true, Scope: "project", Project: "repo",
		Trigger: AutomationTrigger{Type: "time", At: "09:00"},
		Action: AutomationAction{
			Type: "instance", Session: "repo", Prompt: "e2e task",
			Ref: "HEAD", Merge: "review", Import: []string{"vault"},
			Topic: "child", Notify: "none", MaxTokens: &maxTokens,
			RetentionDays: &retention, Reuse: "new",
		},
	}
	if err := automationInstance(cfg, a); err != nil {
		t.Fatalf("automationInstance: %v", err)
	}
	child := cfg.Sessions["repo--i001"]
	if child == nil || child.TopicID != 777 || child.Path == "" {
		t.Fatalf("child session = %+v", child)
	}
	// (владелец): дети создаются с inbox force по умолчанию —
	// задания/квитанции parent'а доставляются немедленно, не ждут lazy.
	if child.InboxMode != inbox.ModeForce {
		t.Fatalf("child inbox_mode = %q, want force", child.InboxMode)
	}
	if !strings.Contains(sent, "e2e task") {
		t.Fatalf("bootstrap missing prompt: %q", sent)
	}
	in, found, err := instances.NewService(paths.Home()).Get("repo", "i001")
	if err != nil || !found {
		t.Fatalf("registry get: found=%v err=%v", found, err)
	}
	if in.Automation != "nightly" || in.FinishPolicy != "review" ||
		in.MaxTokens == nil || *in.MaxTokens != 1000 ||
		in.RetentionDays == nil || *in.RetentionDays != 3 ||
		in.FinishState != instances.FinishAwaiting || in.TaskHash == "" || in.LastHead == "" {
		t.Fatalf("registry automation fields = %+v", in)
	}
}

func TestAutomationInstanceRejectsMissingParent(t *testing.T) {
	cfg := &Config{Sessions: map[string]*SessionInfo{}}
	a := Automation{
		Name:   "x",
		Action: AutomationAction{Type: "instance", Session: "absent", Prompt: "p"},
	}
	if err := automationInstance(cfg, a); err == nil {
		t.Fatal("want error for missing parent session")
	}
}
