package main

// cmd_migrateagents.go порция 2: унификация instruction-
// файлов по реестру сессий. CLAUDE.md → AGENTS.md (os.Rename), на месте
// CLAUDE.md остаётся однострочный указатель @AGENTS.md (@-импорт
// работает на любой версии CLI; нативная поддержка AGENTS.md у Claude
// появилась между 2.1.241 и 2.1.312 — на mac mini стоит 2.1.241).
//
// --dry-run печатает план без изменений. Конфликты (оба файла «полные»)
// и git-worktree (инстансы: .git — файл) не трогаются — ручной разбор:
// rename в worktree грязнит ветку ребёнка и ломает merge-review.

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// agentsMigrateAction — решение по одному пути реестра.
type agentsMigrateAction string

const (
	agentsActMigrate  agentsMigrateAction = "migrate"  // CLAUDE.md → AGENTS.md + stub
	agentsActStub     agentsMigrateAction = "stub"     // AGENTS.md есть, дописать CLAUDE.md-stub
	agentsActOk       agentsMigrateAction = "ok"       // уже в целевой форме
	agentsActConflict agentsMigrateAction = "conflict" // оба файла полные — вручную
	agentsActWorktree agentsMigrateAction = "worktree" // git-worktree (инстанс) — вручную
	agentsActNone     agentsMigrateAction = "none"     // instruction-файлов нет
	agentsActDup      agentsMigrateAction = "dup"      // путь уже обработан другой сессией
	agentsActExcluded agentsMigrateAction = "excluded" // HOME/корень — не проект
)

// agentsMigrateItem — строка плана.
type agentsMigrateItem struct {
	Session string
	Path    string
	Action  agentsMigrateAction
	Note    string
}

// isGitWorktree — .git в корне пути является файлом (указатель на
// gitdir) — признак worktree инстанса.
func isGitWorktree(path string) bool {
	b, err := os.ReadFile(filepath.Join(path, ".git"))
	if err != nil {
		return false
	}
	return strings.HasPrefix(string(b), "gitdir: ")
}

// planAgentsMigration строит план по реестру: сортировка по имени,
// дедуп по пути (первая сессия владеет путём), excluded-пути и
// worktree-инстансы не мигрируются.
func planAgentsMigration(cfg *Config) []agentsMigrateItem {
	if cfg == nil {
		return nil
	}
	names := make([]string, 0, len(cfg.Sessions))
	for n := range cfg.Sessions {
		names = append(names, n)
	}
	sort.Strings(names)

	seen := map[string]bool{}
	var out []agentsMigrateItem
	for _, n := range names {
		info := cfg.Sessions[n]
		path := ""
		if info != nil {
			path = expandPath(info.Path)
		}
		if path == "" {
			out = append(out, agentsMigrateItem{Session: n, Action: agentsActNone, Note: "нет пути"})
			continue
		}
		if isProjectRootExcluded(path) {
			out = append(out, agentsMigrateItem{Session: n, Path: path, Action: agentsActExcluded})
			continue
		}
		if seen[path] {
			out = append(out, agentsMigrateItem{Session: n, Path: path, Action: agentsActDup})
			continue
		}
		seen[path] = true

		_, agentsErr := os.Stat(filepath.Join(path, "AGENTS.md"))
		_, claudeErr := os.Stat(filepath.Join(path, "CLAUDE.md"))
		hasAgents := agentsErr == nil
		hasClaude := claudeErr == nil

		item := agentsMigrateItem{Session: n, Path: path}
		switch {
		case !hasAgents && !hasClaude:
			item.Action = agentsActNone
		case hasAgents && !hasClaude:
			item.Action = agentsActStub
		case !hasAgents && hasClaude:
			if isGitWorktree(path) {
				item.Action = agentsActWorktree
				item.Note = "инстанс — вручную (rename грязнит ветку)"
			} else {
				item.Action = agentsActMigrate
			}
		default: // оба файла
			if isGitWorktree(path) {
				item.Action = agentsActWorktree
				item.Note = "инстанс — вручную"
				break
			}
			stub, err := os.ReadFile(filepath.Join(path, "CLAUDE.md"))
			if err == nil && strings.TrimSpace(string(stub)) == "@AGENTS.md" {
				item.Action = agentsActOk
			} else {
				item.Action = agentsActConflict
				item.Note = "оба файла полные — вручную"
			}
		}
		out = append(out, item)
	}
	return out
}

// applyAgentsMigration выполняет план (migrate/stub); остальное — no-op.
// Возвращает количество изменённых путей.
func applyAgentsMigration(items []agentsMigrateItem) int {
	changed := 0
	for _, it := range items {
		var err error
		switch it.Action {
		case agentsActMigrate:
			err = os.Rename(filepath.Join(it.Path, "CLAUDE.md"), filepath.Join(it.Path, "AGENTS.md"))
			if err == nil {
				err = os.WriteFile(filepath.Join(it.Path, "CLAUDE.md"), []byte(claudeMdStub), 0644)
			}
		case agentsActStub:
			err = os.WriteFile(filepath.Join(it.Path, "CLAUDE.md"), []byte(claudeMdStub), 0644)
		default:
			continue
		}
		if err != nil {
			fmt.Fprintf(os.Stderr, "migrate-agents: %s: %v\n", it.Session, err)
			continue
		}
		changed++
	}
	return changed
}

// cmdMigrateAgents — CLI: migrate-agents [--dry-run].
func cmdMigrateAgents(args []string) {
	dryRun := false
	for _, a := range args {
		if a == "--dry-run" {
			dryRun = true
			continue
		}
		fmt.Fprintf(os.Stderr, "migrate-agents: неизвестный флаг %q (только --dry-run)\n", a)
		os.Exit(1)
	}
	cfg, err := loadConfig()
	if err != nil {
		fmt.Fprintf(os.Stderr, "migrate-agents: конфиг: %v\n", err)
		os.Exit(1)
	}
	items := planAgentsMigration(cfg)
	counts := map[agentsMigrateAction]int{}
	for _, it := range items {
		counts[it.Action]++
		fmt.Printf("%-28s %-9s %s %s\n", it.Session, it.Action, it.Path, it.Note)
	}
	fmt.Printf("\nитого: %d сессий: migrate=%d stub=%d ok=%d conflict=%d worktree=%d none=%d dup=%d excluded=%d\n",
		len(items), counts[agentsActMigrate], counts[agentsActStub], counts[agentsActOk],
		counts[agentsActConflict], counts[agentsActWorktree], counts[agentsActNone],
		counts[agentsActDup], counts[agentsActExcluded])
	if dryRun {
		fmt.Println("dry-run: изменений нет")
		return
	}
	if n := applyAgentsMigration(items); n > 0 {
		fmt.Printf("мигрировано путей: %d\n", n)
	}
}
