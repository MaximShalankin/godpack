package main

// action_diff_test.go — /diff: не-git, нет изменений,
// бинарники, stat/full, выбор сессии.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MaximShalankin/godpack/internal/eventlog"
)

func diffTestCtx(repo string) (*ActionContext, *fakeActionIO) {
	io := &fakeActionIO{}
	return &ActionContext{
		Config:  &Config{Sessions: map[string]*SessionInfo{"repo": {Path: repo}}},
		Session: "repo",
		Source:  eventlog.SourceTelegram,
		IO:      io,
	}, io
}

func TestActionDiffNoGit(t *testing.T) {
	repo := t.TempDir()
	ctx, io := diffTestCtx(repo)
	err := actionDiff(ctx, "")
	if err == nil || !strings.Contains(err.Error(), "не git") {
		t.Fatalf("ожидалась ошибка не-git: %v", err)
	}
	if len(io.errs) == 0 || !strings.Contains(io.errs[0], "не git") {
		t.Fatalf("ошибка не дошла до IO: %#v", io.errs)
	}
}

func TestActionDiffNoChanges(t *testing.T) {
	repo := instanceRepoFixture(t)
	ctx, io := diffTestCtx(repo)
	if err := actionDiff(ctx, ""); err != nil {
		t.Fatal(err)
	}
	if len(io.info) == 0 || !strings.Contains(io.info[len(io.info)-1], "нет изменений") {
		t.Fatalf("ожидалось «нет изменений»: %#v", io.info)
	}
}

func TestActionDiffStatAndFull(t *testing.T) {
	repo := instanceRepoFixture(t)
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("x\nnew line\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, io := diffTestCtx(repo)

	if err := actionDiff(ctx, "--stat"); err != nil {
		t.Fatal(err)
	}
	stat := io.info[len(io.info)-1]
	if !strings.Contains(stat, "README.md") || !strings.Contains(stat, "1 file changed") {
		t.Fatalf("stat: %q", stat)
	}
	if strings.Contains(stat, "```diff") {
		t.Fatalf("--stat не должен печатать diff: %q", stat)
	}

	if err := actionDiff(ctx, "--full"); err != nil {
		t.Fatal(err)
	}
	full := io.info[len(io.info)-1]
	if !strings.Contains(full, "```diff") || !strings.Contains(full, "+new line") {
		t.Fatalf("full diff: %q", full)
	}
}

func TestActionDiffBinary(t *testing.T) {
	repo := instanceRepoFixture(t)
	bin := filepath.Join(repo, "bin.dat")
	if err := os.WriteFile(bin, []byte{0, 1, 2, 3}, 0o644); err != nil {
		t.Fatal(err)
	}
	runGitTest(t, "-C", repo, "add", "bin.dat")
	runGitTest(t, "-C", repo, "commit", "-qm", "binary")
	if err := os.WriteFile(bin, []byte{0, 1, 2, 4}, 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, io := diffTestCtx(repo)
	if err := actionDiff(ctx, "--full"); err != nil {
		t.Fatal(err)
	}
	out := io.info[len(io.info)-1]
	if !strings.Contains(out, "⚠️ есть бинарные файлы") || !strings.Contains(out, "Binary files") {
		t.Fatalf("бинарники должны идти сводкой: %q", out)
	}
}

func TestActionDiffTargetSession(t *testing.T) {
	repo := instanceRepoFixture(t)
	other := instanceRepoFixture(t)
	if err := os.WriteFile(filepath.Join(other, "README.md"), []byte("x\nother\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, io := diffTestCtx(repo)
	ctx.Config.Sessions["other"] = &SessionInfo{Path: other}
	if err := actionDiff(ctx, "--stat other"); err != nil {
		t.Fatal(err)
	}
	out := io.info[len(io.info)-1]
	if !strings.Contains(out, "diff: other") || !strings.Contains(out, "README.md") {
		t.Fatalf("целевая сессия: %q", out)
	}
}

func TestActionDiffUnknownTarget(t *testing.T) {
	repo := instanceRepoFixture(t)
	ctx, _ := diffTestCtx(repo)
	if err := actionDiff(ctx, "missing-session"); err == nil {
		t.Fatal("неизвестная сессия должна падать")
	}
}
