package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/MaximShalankin/godpack/internal/instances"
	"github.com/MaximShalankin/godpack/internal/paths"
)

func TestActionInstanceCreateWorktree(t *testing.T) {
	isolateHome(t)

	base := t.TempDir()
	repo := filepath.Join(base, "repo")
	runGitTest(t, "init", "-q", repo)
	runGitTest(t, "-C", repo, "config", "user.email", "test@example.com")
	runGitTest(t, "-C", repo, "config", "user.name", "Test")
	for _, p := range []string{"README.md", "inbox/parent.md", "tickets/parent.md", "memory/parent.md", "telegram_out/parent.md", "PAPERCUTS.md"} {
		full := filepath.Join(repo, p)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(p+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	//: проектный vault v2 должен пережить создание инстанса.
	for p, content := range map[string]string{
		"vault/00_System/vault_schema.json": `{"version":2,"types":{"note":{},"result":{},"insight":{}}}`,
		"vault/00_System/STATE.md":          "# STATE — repo\n\nupdated: 2026-01-02\n\n## Сейчас\nparent\n",
		"vault/10_Notes/20260101-note-x.md": "note\n",
	} {
		full := filepath.Join(repo, p)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	runGitTest(t, "-C", repo, "add", ".")
	runGitTest(t, "-C", repo, "commit", "-qm", "init")

	oldTopic, oldStart, oldAlive, oldScaffold := instanceCreateTopic, instanceStartTmux, instanceTmuxAlive, instanceScaffold
	oldSend := instanceSendText
	t.Cleanup(func() {
		instanceCreateTopic = oldTopic
		instanceStartTmux = oldStart
		instanceTmuxAlive = oldAlive
		instanceScaffold = oldScaffold
		instanceSendText = oldSend
	})
	instanceSendText = func(string, string) error { return nil }
	instanceCreateTopic = func(_ *Config, name string) (int64, error) {
		if name != "repo--alpha" {
			t.Fatalf("topic name = %q, want repo--alpha", name)
		}
		return 777, nil
	}
	var startedName, startedDir string
	tmuxStarted := false
	instanceStartTmux = func(name, _ string, dir string, _ bool) error {
		startedName, startedDir = name, dir
		tmuxStarted = true
		return nil
	}
	instanceTmuxAlive = func(string) bool { return tmuxStarted }
	instanceScaffold = func(string) {}

	cfg := &Config{
		GroupID: 1,
		Sessions: map[string]*SessionInfo{
			"repo": {Path: repo, TopicID: 1, Backend: "ds"},
		},
	}
	io := &fakeActionIO{}
	ctx := &ActionContext{Config: cfg, Session: "repo", IO: io}

	if err := actionInstanceCreate(ctx, "alpha", "HEAD"); err != nil {
		t.Fatalf("actionInstanceCreate: %v", err)
	}

	root := strings.TrimSpace(runGitTest(t, "-C", repo, "rev-parse", "--show-toplevel"))
	dest := filepath.Join(filepath.Dir(root), "instances", "repo--alpha")
	if fi, err := os.Stat(dest); err != nil || !fi.IsDir() {
		t.Fatalf("worktree %s: %v", dest, err)
	}
	if branch := strings.TrimSpace(runGitTest(t, "-C", dest, "rev-parse", "--abbrev-ref", "HEAD")); branch != "inst/alpha" {
		t.Fatalf("branch = %q, want inst/alpha", branch)
	}
	//: schema v2 и заметки из base-коммита, STATE экземплярный.
	schema, err := os.ReadFile(filepath.Join(dest, "vault/00_System/vault_schema.json"))
	if err != nil || !strings.Contains(string(schema), `"result"`) {
		t.Fatalf("instance must inherit v2 schema: %v\n%s", err, schema)
	}
	if _, err := os.Stat(filepath.Join(dest, "vault/10_Notes/20260101-note-x.md")); err != nil {
		t.Fatalf("instance must inherit vault notes: %v", err)
	}
	state, err := os.ReadFile(filepath.Join(dest, "vault/00_System/STATE.md"))
	if err != nil {
		t.Fatalf("instance STATE: %v", err)
	}
	if !strings.Contains(string(state), "# STATE — repo--alpha") || !strings.Contains(string(state), "updated: "+time.Now().Format("2006-01-02")) {
		t.Fatalf("instance STATE must be named and dated:\n%s", state)
	}
	hooksPath := strings.TrimSpace(runGitTest(t, "-C", dest, "config", "--worktree", "--get", "core.hooksPath"))
	if !strings.Contains(hooksPath, "godpack-hooks") {
		t.Fatalf("hooksPath = %q", hooksPath)
	}
	info := cfg.Sessions["repo--alpha"]
	if info == nil {
		t.Fatal("child session not registered")
	}
	if info.TopicID != 777 || info.Path != dest || info.Backend != "ds" {
		t.Fatalf("child session = %+v", info)
	}
	if startedName != "claude-repo--alpha" || startedDir != dest {
		t.Fatalf("started tmux = %q in %q", startedName, startedDir)
	}
	manifestData, err := os.ReadFile(filepath.Join(dest, ".godpack-instance.json"))
	if err != nil {
		t.Fatalf("instance manifest: %v", err)
	}
	if !strings.Contains(string(manifestData), `"cross_session": "off"`) {
		t.Fatalf("default cross-session must be off:\n%s", manifestData)
	}
	for _, p := range []string{"inbox", "tickets", "memory", "telegram_out", "PAPERCUTS.md"} {
		if _, err := os.Stat(filepath.Join(dest, p)); !os.IsNotExist(err) {
			t.Fatalf("child worktree must not contain local-state %s (err=%v)", p, err)
		}
		if out := strings.TrimSpace(runGitTest(t, "-C", repo, "ls-files", "--", p)); out == "" {
			t.Fatalf("parent lost %s", p)
		}
	}
	// v2: никакого setup-коммита удаления local-state в дочерней ветке.
	if base, child := strings.TrimSpace(runGitTest(t, "-C", repo, "rev-list", "--count", "HEAD")),
		strings.TrimSpace(runGitTest(t, "-C", dest, "rev-list", "--count", "HEAD")); base != child {
		t.Fatalf("child branch must not add setup commits: parent=%s child=%s", base, child)
	}
	// Новые local-state файлы не попадают в git status (skip-worktree/ignore).
	if err := os.MkdirAll(filepath.Join(dest, "inbox"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dest, "inbox", "child.md"), []byte("local\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if out := strings.TrimSpace(runGitTest(t, "-C", dest, "status", "--porcelain")); out != "" {
		t.Fatalf("child local-state must stay out of git: %s", out)
	}
}

func TestActionInstanceCreateResumes(t *testing.T) {
	isolateHome(t)
	base := t.TempDir()
	repo := filepath.Join(base, "repo")
	runGitTest(t, "init", "-q", repo)
	runGitTest(t, "-C", repo, "config", "user.email", "test@example.com")
	runGitTest(t, "-C", repo, "config", "user.name", "Test")
	for _, p := range []string{"README.md", "inbox/parent.md", "tickets/parent.md", "memory/parent.md", "telegram_out/parent.md", "PAPERCUTS.md"} {
		full := filepath.Join(repo, p)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(p+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	runGitTest(t, "-C", repo, "add", ".")
	runGitTest(t, "-C", repo, "commit", "-qm", "init")

	oldTopic, oldStart, oldAlive, oldScaffold := instanceCreateTopic, instanceStartTmux, instanceTmuxAlive, instanceScaffold
	oldSend := instanceSendText
	t.Cleanup(func() {
		instanceCreateTopic = oldTopic
		instanceStartTmux = oldStart
		instanceTmuxAlive = oldAlive
		instanceScaffold = oldScaffold
		instanceSendText = oldSend
	})
	sendCalls := 0
	instanceSendText = func(string, string) error {
		sendCalls++
		return nil
	}
	topicCalls, startCalls := 0, 0
	started := false
	instanceCreateTopic = func(_ *Config, _ string) (int64, error) {
		topicCalls++
		return 555, nil
	}
	instanceStartTmux = func(_, _, _ string, _ bool) error {
		startCalls++
		started = true
		return nil
	}
	instanceTmuxAlive = func(string) bool { return started }
	instanceScaffold = func(string) {}

	cfg := &Config{GroupID: 1, Sessions: map[string]*SessionInfo{"repo": {Path: repo, TopicID: 1, Backend: "ds"}}}
	ctx := &ActionContext{Config: cfg, Session: "repo", IO: &fakeActionIO{}}
	if err := actionInstanceCreate(ctx, "alpha", "HEAD"); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(base, "instances", "repo--alpha")
	if err := os.MkdirAll(filepath.Join(dest, "inbox"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dest, "inbox", "keep.md"), []byte("keep\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := actionInstanceCreate(ctx, "alpha", "HEAD"); err != nil {
		t.Fatalf("resume: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(dest, "inbox", "keep.md")); err != nil || string(got) != "keep\n" {
		t.Fatalf("resume must keep local-state: %v %q", err, got)
	}
	if topicCalls != 1 {
		t.Fatalf("topic calls = %d, want 1", topicCalls)
	}
	if startCalls != 1 {
		t.Fatalf("start calls = %d, want 1", startCalls)
	}
	if sendCalls != 1 {
		t.Fatalf("bootstrap sends = %d, want 1", sendCalls)
	}
	if _, err := os.Stat(filepath.Join(base, "instances", "repo--alpha", ".godpack", "bootstrap.done")); err != nil {
		t.Fatalf("bootstrap marker: %v", err)
	}
	if cfg.Sessions["repo--alpha"] == nil {
		t.Fatal("child session missing")
	}
}

// : если topic не создался (Telegram 429), созданный worktree и
// ветка не должны остаться на диске, а сессия — в реестре.
func TestActionInstanceCreateCleansUpOnTopicFailure(t *testing.T) {
	isolateHome(t)
	base := t.TempDir()
	repo := filepath.Join(base, "repo")
	runGitTest(t, "init", "-q", repo)
	runGitTest(t, "-C", repo, "config", "user.email", "test@example.com")
	runGitTest(t, "-C", repo, "config", "user.name", "Test")
	for _, p := range []string{"README.md", "inbox/parent.md"} {
		full := filepath.Join(repo, p)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(p+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	runGitTest(t, "-C", repo, "add", ".")
	runGitTest(t, "-C", repo, "commit", "-qm", "init")

	oldTopic, oldStart, oldAlive, oldScaffold := instanceCreateTopic, instanceStartTmux, instanceTmuxAlive, instanceScaffold
	t.Cleanup(func() {
		instanceCreateTopic = oldTopic
		instanceStartTmux = oldStart
		instanceTmuxAlive = oldAlive
		instanceScaffold = oldScaffold
	})
	instanceCreateTopic = func(*Config, string) (int64, error) {
		return 0, fmt.Errorf("failed to create topic: Too Many Requests: retry after 29")
	}
	instanceStartTmux = func(_, _, _ string, _ bool) error {
		t.Fatal("tmux must not start when the topic failed")
		return nil
	}
	instanceTmuxAlive = func(string) bool { return false }
	instanceScaffold = func(string) {}

	cfg := &Config{GroupID: 1, Sessions: map[string]*SessionInfo{"repo": {Path: repo, TopicID: 1, Backend: "ds"}}}
	ctx := &ActionContext{Config: cfg, Session: "repo", IO: &fakeActionIO{}}
	if err := actionInstanceCreate(ctx, "alpha", "HEAD"); err == nil {
		t.Fatal("topic failure must surface an error")
	}

	dest := filepath.Join(base, "instances", "repo--alpha")
	if _, err := os.Stat(dest); !os.IsNotExist(err) {
		t.Fatalf("orphan worktree left at %s (stat err=%v)", dest, err)
	}
	if out, err := exec.Command("git", "-C", repo, "rev-parse", "--verify", "refs/heads/inst/alpha").CombinedOutput(); err == nil {
		t.Fatalf("orphan branch inst/alpha left: %s", out)
	}
	if cfg.Sessions["repo--alpha"] != nil {
		t.Fatal("failed spawn must not register a session")
	}
	if out := runGitTest(t, "-C", repo, "worktree", "list", "--porcelain"); strings.Contains(out, dest) {
		t.Fatalf("worktree metadata still references %s:\n%s", dest, out)
	}
}

func TestActionInstanceNewIncrements(t *testing.T) {
	isolateHome(t)
	base := t.TempDir()
	repo := filepath.Join(base, "repo")
	runGitTest(t, "init", "-q", repo)
	runGitTest(t, "-C", repo, "config", "user.email", "test@example.com")
	runGitTest(t, "-C", repo, "config", "user.name", "Test")
	for _, p := range []string{"README.md", "inbox/parent.md", "tickets/parent.md", "memory/parent.md", "telegram_out/parent.md", "PAPERCUTS.md"} {
		full := filepath.Join(repo, p)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(p+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	runGitTest(t, "-C", repo, "add", ".")
	runGitTest(t, "-C", repo, "commit", "-qm", "init")

	oldTopic, oldStart, oldAlive, oldScaffold := instanceCreateTopic, instanceStartTmux, instanceTmuxAlive, instanceScaffold
	oldSend := instanceSendText
	t.Cleanup(func() {
		instanceCreateTopic = oldTopic
		instanceStartTmux = oldStart
		instanceTmuxAlive = oldAlive
		instanceScaffold = oldScaffold
		instanceSendText = oldSend
	})
	instanceSendText = func(string, string) error { return nil }
	var topicSeq int64 = 100
	instanceCreateTopic = func(_ *Config, _ string) (int64, error) {
		topicSeq++
		return topicSeq, nil
	}
	instanceStartTmux = func(_, _, _ string, _ bool) error { return nil }
	instanceTmuxAlive = func(string) bool { return true }
	instanceScaffold = func(string) {}

	cfg := &Config{GroupID: 1, Sessions: map[string]*SessionInfo{"repo": {Path: repo, TopicID: 1}}}
	ctx := &ActionContext{Config: cfg, Session: "repo", IO: &fakeActionIO{}}
	for i := 0; i < 2; i++ {
		if err := actionInstanceNew(ctx, "HEAD"); err != nil {
			t.Fatalf("actionInstanceNew #%d: %v", i+1, err)
		}
	}
	for _, id := range []string{"i001", "i002"} {
		child := "repo--" + id
		if cfg.Sessions[child] == nil {
			t.Fatalf("session %s not registered", child)
		}
	}
	st, err := instances.NewService(paths.Home()).List("repo")
	if err != nil {
		t.Fatal(err)
	}
	if st.Next != 3 {
		t.Fatalf("next = %d, want 3", st.Next)
	}
	if len(st.Instances) != 2 {
		t.Fatalf("instances = %+v", st.Instances)
	}
	for _, id := range []string{"i001", "i002"} {
		if in := st.Instances[id]; in == nil || in.Status != instances.StatusActive {
			t.Fatalf("instance %s = %+v", id, in)
		}
	}
}

func TestInstanceBootstrapPrompt(t *testing.T) {
	ctx := &ActionContext{Session: "mother"}
	p := instanceBootstrapPrompt(ctx, "p--i001", "/tmp/repo", "p", "inst/i001", "HEAD", "abc123", "do the thing", "claudecode")
	for _, want := range []string{"sub-harness", "mother", "Задача: do the thing", "не создавай", "Приступай", "inbox/", "kind: request", "status: actual", "receipt/info", "просыпается на любой новый файл"} {
		if !strings.Contains(p, want) {
			t.Fatalf("missing %q in:\n%s", want, p)
		}
	}
	if strings.Contains(p, "/screen") {
		t.Fatalf("claudecode bootstrap must not carry the generic /screen note:\n%s", p)
	}
	p = instanceBootstrapPrompt(ctx, "p--i002", "/tmp/repo", "p", "inst/i002", "HEAD", "abc123", "manual /instance", "claudecode")
	if !strings.Contains(p, "Задача не задана") {
		t.Fatalf("generic task must wait:\n%s", p)
	}
	// п4: non-claude ребёнок — честная пометка T0/T1.
	pg := instanceBootstrapPrompt(ctx, "p--i003", "/tmp/repo", "p", "inst/i003", "HEAD", "abc123", "task", "generic")
	if !strings.Contains(pg, "/screen") || !strings.Contains(pg, "T0/T1") {
		t.Fatalf("generic bootstrap must mark T0/T1 + /screen:\n%s", pg)
	}
}

func TestActionInstanceNewWithZonesCreatesClaimAndBlocksCollision(t *testing.T) {
	isolateHome(t)
	base := t.TempDir()
	repo := filepath.Join(base, "repo")
	runGitTest(t, "init", "-q", repo)
	runGitTest(t, "-C", repo, "config", "user.email", "test@example.com")
	runGitTest(t, "-C", repo, "config", "user.name", "Test")
	if err := os.MkdirAll(filepath.Join(repo, "projects", "073"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "projects", "073", "context.md"), []byte("x\n"), 0o644); err != nil {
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
	instanceSendText = func(string, string) error { return nil }

	cfg := &Config{GroupID: 1, Instance: InstanceConfig{Mode: "guarded"}, Sessions: map[string]*SessionInfo{"repo": {Path: repo, TopicID: 1}}}
	ctx := &ActionContext{Config: cfg, Session: "repo", IO: &fakeActionIO{}}
	zones := instances.Zones{Write: []string{"projects/073"}, Read: []string{"src"}}
	if _, err := instanceNewWithZones(ctx, "HEAD", "test", "deck 073", "", zones); err != nil {
		t.Fatal(err)
	}
	root, _ := gitOutput(repo, "rev-parse", "--show-toplevel")
	claim, ok, err := instances.NewClaimStore(root).Get("repo--i001")
	if err != nil || !ok {
		t.Fatalf("claim: ok=%v err=%v", ok, err)
	}
	if claim.Status != instances.ClaimActive || len(claim.Zones.Write) != 1 || claim.Zones.Write[0] != "projects/073" {
		t.Fatalf("claim = %+v", claim)
	}
	if _, err := instanceNewWithZones(ctx, "HEAD", "test", "competing", "", zones); err == nil || !strings.Contains(err.Error(), "collision") {
		t.Fatalf("competing claim must fail, got %v", err)
	}
}

func TestSparseCheckoutFromZones(t *testing.T) {
	isolateHome(t)
	base := t.TempDir()
	repo := filepath.Join(base, "repo")
	runGitTest(t, "init", "-q", repo)
	runGitTest(t, "-C", repo, "config", "user.email", "test@example.com")
	runGitTest(t, "-C", repo, "config", "user.name", "Test")
	for _, p := range []string{
		"src/harness.txt", "projects/073/context.md", "projects/074/context.md",
		"video_maps/heavy.bin", "deliverables/heavy.bin",
		"inbox/parent.md", "tickets/parent.md", "memory/parent.md",
		"telegram_out/parent.md", "PAPERCUTS.md", "README.md",
	} {
		full := filepath.Join(repo, p)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(p+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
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
	instanceSendText = func(string, string) error { return nil }

	cfg := &Config{GroupID: 1, Instance: InstanceConfig{Mode: "guarded"}, Sessions: map[string]*SessionInfo{"repo": {Path: repo, TopicID: 1}}}
	ctx := &ActionContext{Config: cfg, Session: "repo", IO: &fakeActionIO{}}
	if _, err := instanceNewWithZones(ctx, "HEAD", "test", "sparse", "", instances.Zones{Write: []string{"projects/073"}}); err != nil {
		t.Fatal(err)
	}
	root, _ := gitOutput(repo, "rev-parse", "--show-toplevel")
	dest := filepath.Join(filepath.Dir(root), "instances", "repo--i001")
	for _, p := range []string{"src/harness.txt", "projects/073/context.md"} {
		if _, err := os.Stat(filepath.Join(dest, p)); err != nil {
			t.Fatalf("sparse child must contain %s: %v", p, err)
		}
	}
	for _, p := range []string{"projects/074/context.md", "video_maps/heavy.bin", "deliverables/heavy.bin", "inbox/parent.md"} {
		if _, err := os.Stat(filepath.Join(dest, p)); err == nil {
			t.Fatalf("sparse child must not contain %s", p)
		}
	}
	for _, p := range []string{"inbox", "tickets", "memory", "telegram_out", "vault", "PAPERCUTS.md"} {
		if out := strings.TrimSpace(runGitTest(t, "-C", dest, "ls-files", "--", p)); out != "" {
			t.Fatalf("sparse child index still tracks %s: %s", p, out)
		}
	}
}

func TestActionInstanceOpenNoZone(t *testing.T) {
	isolateHome(t)
	base := t.TempDir()
	repo := filepath.Join(base, "repo")
	runGitTest(t, "init", "-q", repo)
	runGitTest(t, "-C", repo, "config", "user.email", "test@example.com")
	runGitTest(t, "-C", repo, "config", "user.name", "Test")
	for _, p := range []string{"src/harness.txt", "projects/073/context.md", "projects/074/context.md", "README.md"} {
		full := filepath.Join(repo, p)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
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
	instanceSendText = func(string, string) error { return nil }

	cfg := &Config{GroupID: 1, Sessions: map[string]*SessionInfo{"repo": {Path: repo, TopicID: 1}}}
	ctx := &ActionContext{Config: cfg, Session: "repo", IO: &fakeActionIO{}}
	if err := actionInstanceNew(ctx, "HEAD"); err != nil {
		t.Fatal(err)
	}
	root, _ := gitOutput(repo, "rev-parse", "--show-toplevel")
	claim, ok, err := instances.NewClaimStore(root).Get("repo--i001")
	if err != nil || !ok {
		t.Fatalf("claim: ok=%v err=%v", ok, err)
	}
	if !claim.Advisory || len(claim.Zones.Write) != 0 {
		t.Fatalf("open claim = %+v", claim)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(root), "instances", "repo--i001", "projects/074/context.md")); err != nil {
		t.Fatalf("open mode must be full checkout: %v", err)
	}
}

func TestParseInstanceFlagsCrossSession(t *testing.T) {
	_, _, zones, err := parseInstanceFlags("task --cross-session inbound")
	if err != nil || zones.CrossSession != instances.CrossSessionInbound {
		t.Fatalf("zones=%+v err=%v", zones, err)
	}
	_, _, zones, err = parseInstanceFlags("task --cross-session bogus")
	if err != nil || zones.CrossSession != instances.CrossSessionOff {
		t.Fatalf("bogus must normalize to off: %+v err=%v", zones, err)
	}
}

func TestActionInstanceGuardedRequiresZone(t *testing.T) {
	cfg := &Config{GroupID: 1, Instance: InstanceConfig{Mode: "guarded"}, Sessions: map[string]*SessionInfo{"repo": {Path: "/tmp"}}}
	ctx := &ActionContext{Config: cfg, Session: "repo", IO: &fakeActionIO{}}
	if err := actionInstance(ctx, "just a task"); err == nil {
		t.Fatal("guarded mode must require --zone")
	}
}

func TestActionInstanceRejectsMotherPaths(t *testing.T) {
	isolateHome(t)
	base := t.TempDir()
	repo := filepath.Join(base, "repo")
	runGitTest(t, "init", "-q", repo)
	runGitTest(t, "-C", repo, "config", "user.email", "test@example.com")
	runGitTest(t, "-C", repo, "config", "user.name", "Test")
	root := strings.TrimSpace(runGitTest(t, "-C", repo, "rev-parse", "--show-toplevel"))
	cfgJSON := `{"mcpServers":{"x":{"command":"` + root + `/bin/x"}}}`
	if err := os.WriteFile(filepath.Join(repo, ".mcp.json"), []byte(cfgJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitTest(t, "-C", repo, "add", ".")
	runGitTest(t, "-C", repo, "commit", "-qm", "init")

	cfg := &Config{GroupID: 1, Sessions: map[string]*SessionInfo{"repo": {Path: repo}}}
	ctx := &ActionContext{Config: cfg, Session: "repo", IO: &fakeActionIO{}}
	err := actionInstanceCreate(ctx, "alpha", "HEAD")
	if err == nil || !strings.Contains(err.Error(), "absolute mother paths") {
		t.Fatalf("want mother-path refusal, got %v", err)
	}
}

func TestActionInstanceRejectsNestedOrBadName(t *testing.T) {
	ctx := &ActionContext{Config: &Config{}, Session: "repo--alpha", IO: &fakeActionIO{}}
	if err := actionInstanceCreate(ctx, "beta", "HEAD"); err == nil {
		t.Fatal("want error for instance-of-instance")
	}
	ctx.Session = "repo"
	ctx.Config.Sessions = map[string]*SessionInfo{"repo": {Path: "/tmp"}}
	if err := actionInstanceCreate(ctx, "bad/name", "HEAD"); err == nil {
		t.Fatal("want error for bad name")
	}
}

func runGitTest(t *testing.T, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}
