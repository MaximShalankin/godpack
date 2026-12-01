// cmd_tokens.go — CLI учёта токенов:
//
//	godpack tokens [today|7d|30d|all] [--json]
//	godpack tokens backfill [--dry-run]
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/MaximShalankin/godpack/internal/budget"
	"github.com/MaximShalankin/godpack/internal/sessions"
	"github.com/MaximShalankin/godpack/internal/usage"
)

func cmdTokens(args []string) {
	if len(args) > 0 && args[0] == "backfill" {
		runUsageBackfill(args[1:])
		return
	}
	window := "today"
	asJSON := false
	for _, a := range args {
		switch a {
		case "--json":
			asJSON = true
		case "today", "7d", "30d", "all":
			window = a
		default:
			fmt.Fprintf(os.Stderr, "usage: godpack tokens [today|7d|30d|all] [--json]\n")
			os.Exit(2)
		}
	}
	rep, err := usage.BuildReport(usage.Dir(), window, time.Now())
	if err != nil {
		fmt.Fprintf(os.Stderr, "tokens: %v\n", err)
		os.Exit(1)
	}
	//A: остаток дневных бюджетов (только при budgets.enabled).
	cfg, _ := loadConfigQuiet()
	statuses := budgetStatuses(cfg, window, rep.Items)
	if asJSON {
		out, err := json.MarshalIndent(struct {
			usage.Report
			Budgets []budget.Status `json:"budgets,omitempty"`
		}{rep, statuses}, "", "  ")
		if err != nil {
			fmt.Fprintf(os.Stderr, "tokens: %v\n", err)
			os.Exit(1)
		}
		fmt.Println(string(out))
		return
	}
	fmt.Print(usage.FormatTable(rep))
	if block := budget.FormatStatuses(statuses); block != "" {
		fmt.Println()
		fmt.Println(block)
	}
}

func runUsageBackfill(args []string) {
	dryRun := false
	for _, a := range args {
		switch a {
		case "--dry-run":
			dryRun = true
		default:
			fmt.Fprintf(os.Stderr, "usage: godpack tokens backfill [--dry-run]\n")
			os.Exit(2)
		}
	}
	cfg, _ := loadConfig()
	seen, err := usage.LoadSeenIDs(usage.Dir())
	if err != nil {
		fmt.Fprintf(os.Stderr, "tokens backfill: %v\n", err)
		os.Exit(1)
	}
	home, _ := os.UserHomeDir()
	root := filepath.Join(home, ".claude", "projects")
	if _, err := os.Stat(root); err != nil {
		fmt.Printf("tokens backfill: no Claude transcripts at %s\n", root)
		return
	}
	stats, err := usage.Backfill(root, usage.Dir(), seen, usageResolverFor(cfg), dryRun, time.Now())
	if err != nil {
		fmt.Fprintf(os.Stderr, "tokens backfill: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("tokens backfill: files=%d lines=%d records=%d duplicates=%d skipped=%d dry_run=%v\n",
		stats.Files, stats.Lines, stats.Records, stats.Duplicates, stats.Skipped, stats.DryRun)
}

// usageResolverFor маппит cwd транскрипта в project/backend по конфигу.
// Неизвестные пути возвращают пустой project — Backfill возьмёт имя
// каталога и backend "?" (не терять вызовы).
func usageResolverFor(cfg *Config) usage.Resolver {
	return func(cwd string) (string, string) {
		if cfg == nil || cwd == "" {
			return "", ""
		}
		name, _, ok := sessions.FindByCwd(cfg, cwd)
		if !ok || name == "" {
			return "", ""
		}
		backend := cfg.DefaultBackend
		if info := sessions.Info(cfg, name); info != nil && info.Backend != "" {
			backend = info.Backend
		}
		if backend == "" {
			backend = "?"
		}
		return name, backend
	}
}
