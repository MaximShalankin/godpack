package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/MaximShalankin/godpack/internal/eventlog"
	"github.com/MaximShalankin/godpack/internal/instances"
	"github.com/MaximShalankin/godpack/internal/paths"
)

func TestMergeInstanceFromChild(t *testing.T) {
	repo, cfg, parentCtx := setupLifecycle(t)
	createLifecycleInstance(t, parentCtx)
	dest := filepath.Join(filepath.Dir(repo), "instances", "repo--i001")

	if err := os.WriteFile(filepath.Join(dest, "projects", "073", "merged.txt"), []byte("merged\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitTest(t, "-C", dest, "add", "projects/073/merged.txt")
	runGitTest(t, "-C", dest, "commit", "--no-verify", "-qm", "child change")

	// В тесте HOME изолирован, а hook зовёт ~/bin/godpack; убираем guard.
	_ = os.Remove(filepath.Join(repo, ".git", "hooks", "pre-merge-commit"))
	io := &fakeActionIO{}
	childCtx := &ActionContext{Config: cfg, Session: "repo--i001", IO: io}
	if err := mergeInstance(childCtx, false, true); err != nil {
		t.Fatal(err)
	}
	if len(io.info) == 0 || !strings.Contains(io.info[len(io.info)-1], "✅ FINAL:") ||
		!strings.Contains(io.info[len(io.info)-1], "worktree: removed") ||
		!strings.Contains(io.info[len(io.info)-1], "session config: removed") ||
		!strings.Contains(io.info[len(io.info)-1], "registry: merged") {
		t.Fatalf("last message must be final deletion confirmation:\n%v", io.info)
	}
	// CLI/parent-agent finish: child topic должен получить финальную
	// квитанцию, даже если текущий контекст — parent.
	foundChildFinal := false
	for _, t := range io.topics {
		if strings.Contains(t, "✅ FINAL:") && strings.Contains(t, "worktree: removed") {
			foundChildFinal = true
			break
		}
	}
	if !foundChildFinal {
		t.Fatalf("child topic must receive final deletion confirmation:\n%v", io.topics)
	}
	if _, err := os.Stat(filepath.Join(repo, "projects", "073", "merged.txt")); err != nil {
		t.Fatalf("parent must receive child change: %v", err)
	}
	if _, err := os.Stat(dest); !os.IsNotExist(err) {
		t.Fatalf("child worktree must be removed: %v", err)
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
	if cfg, err := loadConfig(); err == nil && cfg.Sessions["repo--i001"] != nil {
		t.Fatal("child session must be removed")
	}
}

func TestMergeInstanceIgnoresGeneratedMCP(t *testing.T) {
	repo, cfg, parentCtx := setupLifecycle(t)
	if err := os.WriteFile(filepath.Join(repo, ".mcp.json"), []byte(`{"mcpServers":{}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitTest(t, "-C", repo, "add", ".mcp.json")
	runGitTest(t, "-C", repo, "commit", "-qm", "mcp config")
	createLifecycleInstance(t, parentCtx)
	dest := filepath.Join(filepath.Dir(repo), "instances", "repo--i001")
	if err := os.WriteFile(filepath.Join(dest, ".mcp.json"), []byte(`{"mcpServers":{"vault":{}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(filepath.Join(repo, ".git", "hooks", "pre-merge-commit"))
	childCtx := &ActionContext{Config: cfg, Session: "repo--i001", IO: &fakeActionIO{}}
	if err := mergeInstance(childCtx, false, true); err != nil {
		t.Fatalf("generated .mcp.json must not block merge: %v", err)
	}
	if _, err := os.Stat(dest); !os.IsNotExist(err) {
		t.Fatalf("child worktree must be removed: %v", err)
	}
}

func TestMergeInstanceIgnoresHarvestInParent(t *testing.T) {
	repo, cfg, parentCtx := setupLifecycle(t)
	createLifecycleInstance(t, parentCtx)
	dest := filepath.Join(filepath.Dir(repo), "instances", "repo--i001")
	if err := os.WriteFile(filepath.Join(dest, "projects", "073", "merged.txt"), []byte("merged\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitTest(t, "-C", dest, "add", "projects/073/merged.txt")
	runGitTest(t, "-C", dest, "commit", "--no-verify", "-qm", "child change")
	// Архив предыдущего finish — generated-артефакт, не блокирует auto merge.
	if err := os.MkdirAll(filepath.Join(repo, "harvest", "repo--i001"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "harvest", "repo--i001", "report.md"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(filepath.Join(repo, ".git", "hooks", "pre-merge-commit"))
	childCtx := &ActionContext{Config: cfg, Session: "repo--i001", IO: &fakeActionIO{}}
	if err := mergeInstance(childCtx, false, true); err != nil {
		t.Fatalf("untracked harvest/ must not block merge: %v", err)
	}
	if _, err := os.Stat(dest); !os.IsNotExist(err) {
		t.Fatalf("child worktree must be removed: %v", err)
	}
}

func TestMergeInstanceRejectsParent(t *testing.T) {
	_, cfg, parentCtx := setupLifecycle(t)
	parentCtx.Config = cfg
	if err := actionInstanceMerge(parentCtx, ""); err == nil || !strings.Contains(err.Error(), "только из topic ребёнка") {
		t.Fatalf("parent merge must be rejected: %v", err)
	}
}

func TestFilterReviewStatusIgnoresGenerated(t *testing.T) {
	in := []string{
		"?? harvest/repo--i001/report.md",
		"?? .mcp.json",
		"?? .pytest_cache/.gitignore",
		" M projects/073/real.txt",
		"?? notes.md",
	}
	got := filterReviewStatus(in)
	want := []string{" M projects/073/real.txt", "?? notes.md"}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("filtered = %#v, want %#v", got, want)
	}
}

func TestReviewStatusTextFiltersGenerated(t *testing.T) {
	in := "?? harvest/repo--i001/report.md\n?? .mcp.json\n M projects/073/real.txt\n"
	if got := reviewStatusText(in); got != " M projects/073/real.txt" {
		t.Fatalf("reviewStatusText = %q", got)
	}
	if got := reviewStatusText("?? harvest/a\n\n"); got != "" {
		t.Fatalf("harvest-only status must be clean: %q", got)
	}
}

func TestInstanceMergeModeDefaultParent(t *testing.T) {
	var c Config
	if got := c.InstanceMergeMode(); got != "parent" {
		t.Fatalf("default merge mode = %q", got)
	}
	c.Instance.MergeMode = "auto"
	if got := c.InstanceMergeMode(); got != "auto" {
		t.Fatalf("auto merge mode = %q", got)
	}
	c.Instance.MergeMode = "nonsense"
	if got := c.InstanceMergeMode(); got != "parent" {
		t.Fatalf("unknown merge mode must fall back to parent, got %q", got)
	}
}

func TestMergeReviewPromptFromChild(t *testing.T) {
	repo, cfg, parentCtx := setupLifecycle(t)
	createLifecycleInstance(t, parentCtx)
	dest := filepath.Join(filepath.Dir(repo), "instances", "repo--i001")
	if err := os.WriteFile(filepath.Join(dest, "projects", "073", "review.txt"), []byte("review me\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitTest(t, "-C", dest, "add", "projects/073/review.txt")
	runGitTest(t, "-C", dest, "commit", "--no-verify", "-qm", "child review change")

	childCtx := &ActionContext{Config: cfg, Session: "repo--i001", IO: &fakeActionIO{}}
	snap, err := collectMergeReview(childCtx, "repo--i001", "repo")
	if err != nil {
		t.Fatal(err)
	}
	if snap.Ahead != 1 || len(snap.Commits) != 1 || !strings.Contains(snap.Commits[0], "child review change") {
		t.Fatalf("commits snapshot = %+v", snap)
	}
	prompt := formatMergeReviewPrompt(snap)
	for _, want := range []string{
		"Автоматический merge отключён",
		"child branch: inst/i001",
		"git -C '" + repo + "' diff",
		"git -C '" + repo + "' merge --no-ff inst/i001",
		"godpack instance finish i001 --cwd '" + repo + "'",
		"child review change",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("prompt missing %q:\n%s", want, prompt)
		}
	}
}

func TestMergeActionDefaultsToParentReview(t *testing.T) {
	repo, cfg, parentCtx := setupLifecycle(t)
	createLifecycleInstance(t, parentCtx)
	dest := filepath.Join(filepath.Dir(repo), "instances", "repo--i001")
	if err := os.WriteFile(filepath.Join(dest, "projects", "073", "review.txt"), []byte("review me\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitTest(t, "-C", dest, "add", "projects/073/review.txt")
	runGitTest(t, "-C", dest, "commit", "--no-verify", "-qm", "child review change")

	oldDeliver := deliverInstanceReview
	t.Cleanup(func() { deliverInstanceReview = oldDeliver })
	got := make(chan string, 1)
	deliverInstanceReview = func(_ *Config, sess, text string, _ eventlog.Source, _ func(string)) (DeliveryResult, error) {
		if sess != "repo" {
			t.Errorf("review session = %q", sess)
		}
		got <- text
		return DeliveryResult{Kind: DeliverySent}, nil
	}

	childCtx := &ActionContext{Config: cfg, Session: "repo--i001", IO: &fakeActionIO{}}
	if err := actionInstanceMerge(childCtx, ""); err != nil {
		t.Fatal(err)
	}
	select {
	case prompt := <-got:
		if !strings.Contains(prompt, "Merge review: sub-harness repo--i001") {
			t.Fatalf("unexpected prompt:\n%s", prompt)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("parent review was not delivered")
	}
	// Default must not touch git: parent has no file, child worktree survives.
	if _, err := os.Stat(filepath.Join(repo, "projects", "073", "review.txt")); !os.IsNotExist(err) {
		t.Fatalf("default merge must not merge into parent: %v", err)
	}
	if _, err := os.Stat(dest); err != nil {
		t.Fatalf("child worktree must survive parent review: %v", err)
	}
	// Дождаться marker'а, чтобы goroutine не пересёкся с cleanup temp dir.
	marker, _ := mergeRequestMarkerPath(dest)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(marker); err == nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("merge request marker not written: %s", marker)
}
