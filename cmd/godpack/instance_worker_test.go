package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/MaximShalankin/godpack/internal/instances"
	"github.com/MaximShalankin/godpack/internal/paths"
)

func TestProcessPendingInstanceCreates(t *testing.T) {
	isolateHome(t)
	base := t.TempDir()
	repo := filepath.Join(base, "repo")
	runGitTest(t, "init", "-q", repo)
	runGitTest(t, "-C", repo, "config", "user.email", "test@example.com")
	runGitTest(t, "-C", repo, "config", "user.name", "Test")
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitTest(t, "-C", repo, "add", ".")
	runGitTest(t, "-C", repo, "commit", "-qm", "init")

	oldTopic, oldStart, oldAlive, oldScaffold := instanceCreateTopic, instanceStartTmux, instanceTmuxAlive, instanceScaffold
	oldSend := sendMessage
	oldSendText := instanceSendText
	t.Cleanup(func() {
		instanceCreateTopic = oldTopic
		instanceStartTmux = oldStart
		instanceTmuxAlive = oldAlive
		instanceScaffold = oldScaffold
		sendMessage = oldSend
		instanceSendText = oldSendText
	})
	instanceSendText = func(string, string) error { return nil }
	topicCalls := 0
	instanceCreateTopic = func(_ *Config, _ string) (int64, error) {
		topicCalls++
		return 555, nil
	}
	started := false
	instanceStartTmux = func(_, _, _ string, _ bool) error {
		started = true
		return nil
	}
	instanceTmuxAlive = func(string) bool { return started }
	instanceScaffold = func(string) {}
	sendMessage = func(*Config, int64, int64, string) error { return nil }

	cfg := &Config{Sessions: map[string]*SessionInfo{"repo": {Path: repo}}}
	svc := instances.NewService(paths.Home())
	id, err := svc.Request(instances.Request{
		Project: "repo", Actor: "hook", Reason: "parallel", Ref: "HEAD",
		ParentSession: "repo", ParentPath: repo,
	})
	if err != nil {
		t.Fatal(err)
	}
	pending, err := svc.Pending(10 * time.Minute)
	if err != nil || len(pending) != 1 {
		t.Fatalf("pending=%+v err=%v", pending, err)
	}
	processPendingInstance(svc, cfg, pending[0])

	st, err := svc.List("repo")
	if err != nil {
		t.Fatal(err)
	}
	in := st.Instances[id]
	if in == nil || in.Status != instances.StatusActive {
		t.Fatalf("instance = %+v", in)
	}
	if in.TopicID != 555 || !strings.HasSuffix(in.Path, "repo--"+id) {
		t.Fatalf("instance fields = %+v", in)
	}
	if cfg.Sessions["repo--"+id] == nil {
		t.Fatal("child session not registered")
	}
	if topicCalls != 1 {
		t.Fatalf("topic calls = %d", topicCalls)
	}
	root, _ := gitOutput(repo, "rev-parse", "--show-toplevel")
	if _, err := os.Stat(filepath.Join(filepath.Dir(root), "instances", "repo--"+id)); err != nil {
		t.Fatalf("worktree: %v", err)
	}
}
