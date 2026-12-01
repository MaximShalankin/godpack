package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MaximShalankin/godpack/internal/instances"
	"github.com/MaximShalankin/godpack/internal/paths"
)

func setupLifecycle(t *testing.T) (string, *Config, *ActionContext) {
	t.Helper()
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

	cfg := &Config{GroupID: 1, Sessions: map[string]*SessionInfo{"repo": {Path: repo, TopicID: 1}}}
	ctx := &ActionContext{Config: cfg, Session: "repo", IO: &fakeActionIO{}}
	return repo, cfg, ctx
}

func createLifecycleInstance(t *testing.T, ctx *ActionContext) {
	t.Helper()
	if _, err := instanceNewWithZones(ctx, "HEAD", "test", "lifecycle", "", instances.Zones{Write: []string{"projects/073"}}); err != nil {
		t.Fatal(err)
	}
}

func TestFinishInstanceHarvestsLocalState(t *testing.T) {
	repo, _, ctx := setupLifecycle(t)
	createLifecycleInstance(t, ctx)
	dest := filepath.Join(filepath.Dir(repo), "instances", "repo--i001")
	if err := os.MkdirAll(filepath.Join(dest, "inbox"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dest, "inbox", "msg.md"), []byte("keep me\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := finishInstance(ctx, "i001", instances.ClaimMerged, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dest); !os.IsNotExist(err) {
		t.Fatalf("worktree must be removed: %v", err)
	}
	archived := filepath.Join(repo, "harvest", "repo--i001", "local-state", "inbox", "msg.md")
	body, err := os.ReadFile(archived)
	if err != nil || string(body) != "keep me\n" {
		t.Fatalf("local-state must be archived before removal: %v %q", err, body)
	}
	if _, err := os.Stat(filepath.Join(repo, "harvest", "repo--i001", "harvest-report.md")); err != nil {
		t.Fatalf("harvest report: %v", err)
	}
}

func TestFinishInstance(t *testing.T) {
	repo, _, ctx := setupLifecycle(t)
	createLifecycleInstance(t, ctx)
	dest := filepath.Join(filepath.Dir(repo), "instances", "repo--i001")
	if _, err := os.Stat(dest); err != nil {
		t.Fatalf("child worktree: %v", err)
	}
	if err := finishInstance(ctx, "i001", instances.ClaimMerged, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dest); !os.IsNotExist(err) {
		t.Fatalf("worktree must be removed: %v", err)
	}
	if _, err := gitOutput(repo, "rev-parse", "--verify", "--quiet", "refs/tags/archive/inst/i001"); err != nil {
		t.Fatalf("archive tag: %v", err)
	}
	st, err := instances.NewService(paths.Home()).List("repo")
	if err != nil {
		t.Fatal(err)
	}
	if in := st.Instances["i001"]; in == nil || in.Status != instances.StatusMerged {
		t.Fatalf("registry = %+v", st.Instances)
	}
	if cfg, err := loadConfig(); err == nil {
		if cfg.Sessions["repo--i001"] != nil {
			t.Fatal("child session must be removed from config")
		}
	}
}

func TestMergeGuardReflogAction(t *testing.T) {
	t.Setenv("GIT_REFLOG_ACTION", "merge inst/i001")
	if br := mergeGuardBranch(t.TempDir()); br != "inst/i001" {
		t.Fatalf("reflog branch = %q", br)
	}
	t.Setenv("GIT_REFLOG_ACTION", "merge feature/x")
	if br := mergeGuardBranch(t.TempDir()); br != "" {
		t.Fatalf("non-inst merge must pass, got %q", br)
	}
}

func TestMergeGuardBranchAndHook(t *testing.T) {
	repo, _, _ := setupLifecycle(t)
	orig := strings.TrimSpace(runGitTest(t, "-C", repo, "symbolic-ref", "--short", "HEAD"))
	runGitTest(t, "-C", repo, "branch", "inst/i001")
	runGitTest(t, "-C", repo, "checkout", "-q", "inst/i001")
	if err := os.WriteFile(filepath.Join(repo, "child.txt"), []byte("child\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitTest(t, "-C", repo, "add", ".")
	runGitTest(t, "-C", repo, "commit", "-qm", "child work")
	runGitTest(t, "-C", repo, "checkout", "-q", orig)
	if br := mergeGuardBranch(repo); br != "" {
		t.Fatalf("no merge in progress, got %q", br)
	}
	runGitTest(t, "-C", repo, "merge", "--no-commit", "--no-ff", "inst/i001")
	if br := mergeGuardBranch(repo); br != "inst/i001" {
		t.Fatalf("merge guard branch = %q", br)
	}
	runGitTest(t, "-C", repo, "merge", "--abort")
	if err := ensureMotherMergeGuard(repo); err != nil {
		t.Fatal(err)
	}
	common, _ := gitOutput(repo, "rev-parse", "--git-common-dir")
	if !filepath.IsAbs(common) {
		common = filepath.Join(repo, common)
	}
	if _, err := os.Stat(filepath.Join(common, "hooks", "pre-merge-commit")); err != nil {
		t.Fatalf("pre-merge-commit hook: %v", err)
	}
}

func TestWholeBranchMergeAudit(t *testing.T) {
	repo, _, _ := setupLifecycle(t)
	orig := strings.TrimSpace(runGitTest(t, "-C", repo, "symbolic-ref", "--short", "HEAD"))
	runGitTest(t, "-C", repo, "branch", "inst/i001")
	runGitTest(t, "-C", repo, "checkout", "-q", "inst/i001")
	if err := os.WriteFile(filepath.Join(repo, "child.txt"), []byte("child\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitTest(t, "-C", repo, "add", ".")
	runGitTest(t, "-C", repo, "commit", "-qm", "child work")
	runGitTest(t, "-C", repo, "checkout", "-q", orig)
	runGitTest(t, "-C", repo, "merge", "--no-ff", "-m", "merge inst/i001", "inst/i001")
	lines := wholeBranchMergeLines(repo)
	if len(lines) != 1 || !strings.Contains(lines[0], "inst/i001") {
		t.Fatalf("merge audit = %v", lines)
	}
}

func TestReconcileMarksLeaked(t *testing.T) {
	repo, _, ctx := setupLifecycle(t)
	createLifecycleInstance(t, ctx)
	store := instances.NewClaimStore(repo)
	if err := store.SetStatus("repo--i001", instances.ClaimDeleted); err != nil {
		t.Fatal(err)
	}
	lines, err := reconcileInstances(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(lines) != 1 || !strings.Contains(lines[0], "claim deleted") {
		t.Fatalf("lines = %v", lines)
	}
	if _, err := reconcileInstances(ctx, true); err != nil {
		t.Fatal(err)
	}
	st, err := instances.NewService(paths.Home()).List("repo")
	if err != nil {
		t.Fatal(err)
	}
	if in := st.Instances["i001"]; in == nil || in.Status != instances.StatusLeaked {
		t.Fatalf("registry = %+v", st.Instances)
	}
}
