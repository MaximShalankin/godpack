package main

// hook_merge.go — git pre-merge-commit guard: mother не должна
// мержить inst/* целиком; только change units через finish/promote.

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func cmdHookMerge(args []string) {
	if len(args) > 0 && (args[0] == "--help" || args[0] == "-h") {
		fmt.Println("Usage: godpack hook-merge — internal pre-merge-commit guard (no inst/* merges)")
		return
	}
	if err := hookMerge(); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
}

func hookMerge() error {
	cfg := currentConfig()
	root, err := gitOutput(".", "rev-parse", "--show-toplevel")
	if err != nil {
		return nil
	}
	br := mergeGuardBranch(root)
	//: сигнал о merge — до гейта и независимо от режима.
	emitGitHookPin(cfg, root, "pre-merge-commit", map[string]any{"source": br})

	// v2 open: whole-branch merge разрешён (локальный state больше не
	// коммитится ребёнком); конфликты решает git + QA. Guard остаётся для
	// guarded-режима.
	if cfg == nil || cfg.InstanceMode() == "open" {
		return nil
	}
	if br != "" {
		return fmt.Errorf("merge from %s is forbidden: use change-unit promote, not whole-branch merge", br)
	}
	return nil
}

// mergeGuardBranch возвращает inst/* ветку, если идёт merge из неё.
// В pre-merge-commit MERGE_HEAD уже удалён; Git даёт GIT_REFLOG_ACTION
// вида "merge inst/i001". Fallback на MERGE_HEAD — для тестов/--no-commit.
func mergeGuardBranch(root string) string {
	action := os.Getenv("GIT_REFLOG_ACTION")
	if strings.HasPrefix(action, "merge ") {
		for _, f := range strings.Fields(action)[1:] {
			f = strings.TrimRight(f, ":,")
			if strings.HasPrefix(f, "inst/") {
				return f
			}
		}
	}
	mergeHead, err := gitOutput(root, "rev-parse", "MERGE_HEAD")
	if err != nil || mergeHead == "" {
		return ""
	}
	out, err := gitOutput(root, "branch", "--contains", mergeHead, "--list", "inst/*", "--format=%(refname:short)")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// ensureMotherMergeGuard ставит common-hook pre-merge-commit, если его ещё
// нет. Существующий hook не перезаписываем (риск сломать проект).
func ensureMotherMergeGuard(root string) error {
	common, err := gitOutput(root, "rev-parse", "--git-common-dir")
	if err != nil {
		return err
	}
	if !filepath.IsAbs(common) {
		common = filepath.Join(root, common)
	}
	dir := filepath.Join(common, "hooks")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	p := filepath.Join(dir, "pre-merge-commit")
	if _, err := os.Stat(p); err == nil {
		return nil // чужой hook: не трогаем, аудит остаётся через reconcile
	}
	script := "#!/bin/sh\nexec \"$HOME/bin/godpack\" hook-merge\n"
	return os.WriteFile(p, []byte(script), 0o755)
}
