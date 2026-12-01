package main

// cmd_worktree_test.go — worktree CLI: list/create/remove,
// open через тестовый спавн, не-git проект.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorktreeListNonGit(t *testing.T) {
	dir := t.TempDir()
	if err := worktreeList([]string{"--project", dir}); err == nil {
		t.Fatal("не-git проект должен падать")
	}
}

func TestWorktreeCreateListRemove(t *testing.T) {
	repo := instanceRepoFixture(t)
	wtPath := filepath.Join(t.TempDir(), "wt-one")

	if err := worktreeCreateCmd([]string{"--project", repo, "--branch", "wt/one", wtPath}); err != nil {
		t.Fatalf("create: %v", err)
	}
	if fi, err := os.Stat(wtPath); err != nil || !fi.IsDir() {
		t.Fatalf("worktree не создан: %v", err)
	}
	runGitTest(t, "-C", repo, "rev-parse", "--verify", "refs/heads/wt/one")

	root, err := worktreeRoot(repo)
	if err != nil {
		t.Fatal(err)
	}
	list, err := worktreeRead(root)
	if err != nil {
		t.Fatal(err)
	}
	wt, ok := worktreeFind(list, "wt/one")
	if !ok || !samePath(wt.Path, wtPath) {
		t.Fatalf("worktree не найден: %+v", list)
	}

	if err := worktreeRemoveCmd([]string{"--project", repo, "--force", "wt/one"}); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if _, err := os.Stat(wtPath); !os.IsNotExist(err) {
		t.Fatalf("каталог worktree остался: %v", err)
	}
	// ветка не удаляется
	runGitTest(t, "-C", repo, "rev-parse", "--verify", "refs/heads/wt/one")
}

func TestWorktreeOpenSpawnsSession(t *testing.T) {
	repo := instanceRepoFixture(t)
	wtPath := filepath.Join(t.TempDir(), "wt-open")
	if err := worktreeCreateCmd([]string{"--project", repo, "--branch", "wt/open", wtPath}); err != nil {
		t.Fatal(err)
	}

	origCfg, origSpawn, origTmux := worktreeLoadConfig, worktreeSpawn, tmuxSessionExists
	worktreeLoadConfig = func() (*Config, error) { return &Config{}, nil }
	var got SpawnRequest
	worktreeSpawn = func(_ *Config, req SpawnRequest) (SpawnResult, error) {
		got = req
		return SpawnResult{TopicID: 42}, nil
	}
	tmuxSessionExists = func(string) bool { return false }
	t.Cleanup(func() { worktreeLoadConfig, worktreeSpawn, tmuxSessionExists = origCfg, origSpawn, origTmux })

	if err := worktreeOpenCmd([]string{"--project", repo, "--session", "wt-open", "wt/open"}); err != nil {
		t.Fatalf("open: %v", err)
	}
	if got.Session != "wt-open" || !samePath(got.Workdir, wtPath) {
		t.Fatalf("spawn: %+v", got)
	}
	if got.Harness != "claudecode" {
		t.Fatalf("harness по умолчанию: %q", got.Harness)
	}
}

func TestWorktreeOpenRefusesSessionPathMismatch(t *testing.T) {
	repo := instanceRepoFixture(t)
	wtPath := filepath.Join(t.TempDir(), "wt-mismatch")
	if err := worktreeCreateCmd([]string{"--project", repo, "--branch", "wt/mismatch", wtPath}); err != nil {
		t.Fatal(err)
	}
	origCfg, origSpawn, origTmux := worktreeLoadConfig, worktreeSpawn, tmuxSessionExists
	worktreeLoadConfig = func() (*Config, error) {
		return &Config{Sessions: map[string]*SessionInfo{
			"taken": {Path: "/somewhere/else"},
		}}, nil
	}
	called := false
	worktreeSpawn = func(_ *Config, req SpawnRequest) (SpawnResult, error) {
		called = true
		return SpawnResult{}, nil
	}
	tmuxSessionExists = func(string) bool { return false }
	t.Cleanup(func() { worktreeLoadConfig, worktreeSpawn, tmuxSessionExists = origCfg, origSpawn, origTmux })

	err := worktreeOpenCmd([]string{"--project", repo, "--session", "taken", "wt/mismatch"})
	if err == nil || !strings.Contains(err.Error(), "уже указывает") {
		t.Fatalf("ожидался отказ: %v", err)
	}
	if called {
		t.Fatal("спавн не должен вызываться при конфликте имени")
	}
}

func TestWorktreeName(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"feature/foo bar", "feature-foo-bar"},
		{"", "worktree"},
		{"---", "worktree"},
		{"a_b.c-1", "a_b.c-1"},
	} {
		if got := worktreeName(tc.in); got != tc.want {
			t.Fatalf("worktreeName(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
