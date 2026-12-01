package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MaximShalankin/godpack/internal/instances"
)

func TestDetectQACommandPrefersProjectVenv(t *testing.T) {
	dir := t.TempDir()
	if got := detectQACommand(dir); got != "" {
		t.Fatalf("empty dir = %q", got)
	}
	if err := os.WriteFile(filepath.Join(dir, "pyproject.toml"), []byte("[project]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := detectQACommand(dir); got != "pytest -q" {
		t.Fatalf("pyproject = %q", got)
	}
	if err := os.MkdirAll(filepath.Join(dir, ".venv", "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".venv", "bin", "pytest"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := detectQACommand(dir); got != ".venv/bin/pytest -q" {
		t.Fatalf("venv = %q", got)
	}
}

func TestInstanceQAAndFinishGate(t *testing.T) {
	repo, _, ctx := setupLifecycle(t)
	createLifecycleInstance(t, ctx)
	dest := filepath.Join(filepath.Dir(repo), "instances", "repo--i001")

	ctx.Config.Instance.QACommand = "true"
	res, err := runInstanceQA(ctx, "i001")
	if err != nil || !res.Passed {
		t.Fatalf("qa true: %+v err=%v", res, err)
	}
	body, err := os.ReadFile(res.Report)
	if err != nil || !strings.Contains(string(body), "Passed: true") {
		t.Fatalf("qa report: %v %s", err, body)
	}

	ctx.Config.Instance.QACommand = "false"
	if err := finishInstance(ctx, "i001", instances.ClaimMerged, false); err == nil || !strings.Contains(err.Error(), "QA gate") {
		t.Fatalf("finish must be blocked by failing QA, got %v", err)
	}
	if _, err := os.Stat(dest); err != nil {
		t.Fatalf("worktree must survive QA failure: %v", err)
	}

	if err := finishInstance(ctx, "i001", instances.ClaimMerged, true); err != nil {
		t.Fatalf("--force must override QA failure: %v", err)
	}
	if _, err := os.Stat(dest); !os.IsNotExist(err) {
		t.Fatalf("worktree must be removed after forced finish: %v", err)
	}
}
