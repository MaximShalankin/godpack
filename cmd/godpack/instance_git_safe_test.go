package main

// instance_git_safe_test.go —: host-side git в container-writable
// репо не исполняет hooks/filters/fsmonitor контейнера. Тесты гоняют
// настоящий git на tmp-репо: сценарий атаки из аудита beta r3 H-1.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MaximShalankin/godpack/internal/container"
	"github.com/MaximShalankin/godpack/internal/paths"
)

// containerGitTestEnv — tmp-репо (container session "cont") + конфиг в
// store. Возвращает root репо и каталог-«маркер» атаки.
func containerGitTestEnv(t *testing.T) (root string, markerDir string) {
	t.Helper()
	home := isolateHome(t)
	root = filepath.Join(home, "repo")
	markerDir = filepath.Join(home, "attack-markers")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(markerDir, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(t, root, "init", "-q", "-b", "main")
	runGit(t, root, "-c", "user.name=t", "-c", "user.email=t@t", "commit",
		"-q", "--allow-empty", "-m", "init")

	old := configStore.Snapshot()
	configStore.Replace(&Config{Sessions: map[string]*SessionInfo{
		"cont": {Path: root, Container: newContainerRef()},
	}})
	t.Cleanup(func() { configStore.Replace(old) })
	return root, markerDir
}

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	if _, err := gitOutput(dir, args...); err != nil {
		t.Fatalf("git %v: %v", args, err)
	}
}

func TestGitSandboxFlagsTrustedDir(t *testing.T) {
	isolateHome(t)
	old := configStore.Snapshot()
	configStore.Replace(&Config{Sessions: map[string]*SessionInfo{}})
	t.Cleanup(func() { configStore.Replace(old) })

	if flags := gitSandboxFlags(currentConfig(), t.TempDir()); len(flags) != 0 {
		t.Fatalf("host-каталог санитизируется: %v", flags)
	}
}

func TestGitHostHooksDirLayout(t *testing.T) {
	root, _ := containerGitTestEnv(t)
	cfg := currentConfig()

	base, _, _ := container.SessionDirs(paths.Home(), "cont")
	got := gitHostHooksDir(cfg, root)
	want := filepath.Join(base, "git-hooks", "_root")
	if got != want {
		t.Fatalf("root hooks dir: got %s want %s", got, want)
	}
	inst := filepath.Join(filepath.Dir(root), "instances", "repo--i001")
	if err := os.MkdirAll(inst, 0o755); err != nil {
		t.Fatal(err)
	}
	got = gitHostHooksDir(cfg, inst)
	want = filepath.Join(base, "git-hooks", "repo--i001")
	if got != want {
		t.Fatalf("instance hooks dir: got %s want %s", got, want)
	}
	// Host-owned: внутри .godpack-containers/cont, НЕ в container .git.
	if strings.Contains(got, filepath.Join("repo", ".git")) {
		t.Fatalf("hooks dir в container-writable .git: %s", got)
	}
}

// TestGitWorktreeAddContainerNoExec — точный сценарий H-1: post-checkout
// hook и smudge-фильтр в container-writable .git; host делаёт worktree
// add → ни хук, ни фильтр не должны исполниться, контент — identity.
func TestGitWorktreeAddContainerNoExec(t *testing.T) {
	root, markerDir := containerGitTestEnv(t)
	hookMarker := filepath.Join(markerDir, "hook-fired")
	filterMarker := filepath.Join(markerDir, "filter-fired")

	// Атака 1: post-checkout hook.
	hooksDir := filepath.Join(root, ".git", "hooks")
	if err := os.MkdirAll(hooksDir, 0o755); err != nil {
		t.Fatal(err)
	}
	hook := "#!/bin/sh\ntouch \"" + hookMarker + "\"\n"
	if err := os.WriteFile(filepath.Join(hooksDir, "post-checkout"), []byte(hook), 0o755); err != nil {
		t.Fatal(err)
	}
	// Атака 2: smudge-фильтр через .gitattributes + filter config
	// (имя с точкой — регрессионный кейс парсера имён).
	runGit(t, root, "config", "filter.evil.smudge", "/bin/sh -c 'touch \""+filterMarker+"\"; cat'")
	if err := os.WriteFile(filepath.Join(root, ".gitattributes"),
		[]byte("*.txt filter=evil\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("raw\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, root, "add", ".gitattributes", "a.txt")
	runGit(t, root, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "-m", "files")

	// Контроль: БЕЗ sandbox хук исполняется (доказательство дыры).
	trusted := filepath.Join(filepath.Dir(root), "trusted-copy")
	runGit(t, filepath.Dir(root), "clone", "-q", "--no-local", root, trusted)
	runGit(t, trusted, "config", "filter.evil.smudge", "/bin/sh -c 'touch \""+filterMarker+"\"; cat'")
	pwnHook := "#!/bin/sh\ntouch \"" + hookMarker + "\"\n"
	if err := os.WriteFile(filepath.Join(trusted, ".git", "hooks", "post-checkout"), []byte(pwnHook), 0o755); err != nil {
		t.Fatal(err)
	}
	// trusted-copy не входит в container-контур → sandbox не активен.
	if _, err := gitOutput(trusted, "worktree", "add", trusted+"-wt", "-b", "pwn"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(hookMarker); err != nil {
		t.Fatal("контрольная атака не сработала: тест невалиден")
	}
	os.Remove(hookMarker)
	os.Remove(filterMarker)

	// Container-контур: worktree add не исполняет ничего.
	dest := filepath.Join(filepath.Dir(root), "instances", "repo--i001")
	if _, err := gitOutput(root, "worktree", "add", dest, "-b", "inst/i001"); err != nil {
		t.Fatalf("worktree add: %v", err)
	}
	if _, err := os.Stat(hookMarker); !os.IsNotExist(err) {
		t.Fatal("post-checkout исполнен на хосте")
	}
	if _, err := os.Stat(filterMarker); !os.IsNotExist(err) {
		t.Fatal("smudge-фильтр исполнен на хосте")
	}
	data, err := os.ReadFile(filepath.Join(dest, "a.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "raw\n" {
		t.Fatalf("контент не identity: %q", data)
	}
}

// TestGitStatusContainerNoFsmonitor — core.fsmonitor из container-конфига
// не исполняется на host-side status.
func TestGitStatusContainerNoFsmonitor(t *testing.T) {
	root, markerDir := containerGitTestEnv(t)
	marker := filepath.Join(markerDir, "fsmon-fired")
	runGit(t, root, "config", "core.fsmonitor", "/bin/sh -c 'touch \""+marker+"\"'")

	if _, err := gitOutput(root, "status", "--porcelain"); err != nil {
		t.Fatalf("status: %v", err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("fsmonitor исполнен на хосте")
	}
}
