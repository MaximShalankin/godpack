package main

// instance_commit.go — git pre-commit gate контракта экземпляров
//: коммит на inst/iNNN (включая auto_commit) не может
// содержать пути вне write-зон claim’а.

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/MaximShalankin/godpack/internal/instances"
)

func cmdHookCommit(args []string) {
	if len(args) > 0 && (args[0] == "--help" || args[0] == "-h") {
		fmt.Println("Usage: godpack hook-commit — internal git pre-commit gate for instance claim zones")
		return
	}
	if err := hookCommit(); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
}

func hookCommit() error {
	cfg := currentConfig()
	cwd, err := os.Getwd()
	if err != nil {
		return nil
	}
	root, err := gitOutput(cwd, "rev-parse", "--show-toplevel")
	if err != nil {
		return nil
	}
	//: сигнал о коммите — до гейтов и независимо от режима.
	staged, stagedErr := gitOutput(root, "diff", "--cached", "--name-only", "-z")
	stagedCount := 0
	for _, p := range strings.Split(staged, "\x00") {
		if strings.TrimSpace(p) != "" {
			stagedCount++
		}
	}
	branch, _ := gitOutput(root, "rev-parse", "--abbrev-ref", "HEAD")
	emitGitHookPin(cfg, root, "pre-commit", map[string]any{
		"branch": branch, "paths": stagedCount,
	})

	// v2 open: зона не ограничивает коммиты; local/control политика
	// проверяется отдельно (preflight/ignore).
	if cfg == nil || cfg.InstanceMode() == "open" {
		return nil
	}
	instance := filepath.Base(root)
	if !strings.Contains(instance, "--") {
		return nil // mother/legacy
	}
	store := instances.NewClaimStore(root)
	claim, ok, err := store.Get(instance)
	if err != nil {
		return fmt.Errorf("instance commit gate: claim: %w", err)
	}
	if !ok {
		return nil // legacy-ребёнок без claim
	}
	if stagedErr != nil {
		return fmt.Errorf("instance commit gate: staged: %w", stagedErr)
	}
	var paths []string
	for _, p := range strings.Split(staged, "\x00") {
		if p = strings.TrimSpace(p); p != "" {
			paths = append(paths, p)
		}
	}
	active, _ := store.Active()
	return validateInstanceCommit(claim, paths, active)
}

func validateInstanceCommit(claim instances.Claim, paths []string, active map[string]instances.Claim) error {
	if claim.Status != instances.ClaimActive && claim.Status != instances.ClaimFinishing {
		return fmt.Errorf("instance %s is %s; commits are disabled", claim.Instance, claim.Status)
	}
	for _, p := range paths {
		if err := instances.ValidatePath(claim, p); err != nil {
			return fmt.Errorf("instance commit gate: %w; update claim via parent (contract v1)", err)
		}
		for id, other := range active {
			if id == claim.Instance {
				continue
			}
			if other.Status != instances.ClaimActive && other.Status != instances.ClaimFinishing {
				continue
			}
			for _, z := range other.Zones.Write {
				if instances.ZoneContains(z, p) {
					return fmt.Errorf("instance commit gate: path %q is in write zone of %s (contract v1)",
						p, other.Instance)
				}
			}
		}
	}
	return nil
}
