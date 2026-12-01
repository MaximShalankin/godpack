package main

// cmd_tickets.go — CLI мигратора легаси-статусов (порция 2):
// godpack tickets migrate — dry-run: diff по проектам
// godpack tickets migrate --apply — точечная запись (только строка Status)
// godpack tickets migrate --project=X — ограничить одним проектом
//
// Перед --apply по каждому затрагиваемому проекту предупреждаем о
// грязном git-дереве (риски тикета), но не блокируем.

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strings"
	"time"

	"github.com/MaximShalankin/godpack/internal/addons/tickets"
)

func cmdTickets(args []string) {
	if len(args) == 0 || (args[0] != "migrate" && args[0] != "classify") {
		fmt.Println("Usage: godpack tickets migrate [--apply] [--project=<name>]")
		fmt.Println(" godpack tickets classify — эвристики по бесшапочным (без записи)")
		os.Exit(1)
	}
	if args[0] == "classify" {
		cmdTicketsClassify(args[1:])
		return
	}
	apply := false
	only := ""
	decisions := ""
	for _, a := range args[1:] {
		switch {
		case a == "--apply":
			apply = true
		case strings.HasPrefix(a, "--project="):
			only = strings.TrimPrefix(a, "--project=")
		case strings.HasPrefix(a, "--decisions="):
			decisions = strings.TrimPrefix(a, "--decisions=")
		default:
			fmt.Fprintf(os.Stderr, "unknown flag: %s\n", a)
			os.Exit(1)
		}
	}
	if decisions != "" {
		cmdTicketsApplyDecisions(decisions, apply)
		return
	}
	cfg, err := loadConfig()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	plan := tickets.PlanMigrations(cfg, nil)
	if only != "" {
		plan = filterPlan(plan, only)
	}
	printPlan(plan, apply)
	if !apply || len(plan.Migrations) == 0 {
		return
	}
	warnDirtyTrees(plan)
	failed := 0
	tickets.ApplyMigrations(plan, func(m tickets.Migration, err error) {
		if err != nil {
			failed++
			fmt.Printf("  ✗ %s/%s: %v\n", m.Project, m.File, err)
		}
	})
	fmt.Printf("\nПрименено: %d/%d\n", len(plan.Migrations)-failed, len(plan.Migrations))
	if failed > 0 {
		os.Exit(1)
	}
}

// cmdTicketsApplyDecisions — вставка Status бесшапочным по карте
// решений classify (порция 3). Без --apply — dry-run список.
func cmdTicketsApplyDecisions(path string, apply bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	var df decisionsFile
	if err := json.Unmarshal(data, &df); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	cfg, err := loadConfig()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	// Пути — только из реестра (карта могла быть подправлена вручную).
	var items []tickets.Classification
	for _, e := range df.Decided {
		si := cfg.Sessions[e.Project]
		if si == nil || si.Path == "" {
			fmt.Printf("  ✗ %s/%s: проект вне реестра\n", e.Project, e.File)
			continue
		}
		items = append(items, tickets.Classification{
			Migration: tickets.Migration{
				Project: e.Project, File: e.File,
				Path: si.Path + string(os.PathSeparator) + "tickets" + string(os.PathSeparator) + e.File,
			},
			Reason: e.Reason,
		})
		items[len(items)-1].To = e.Status
	}
	mode := "DRY-RUN"
	if apply {
		mode = "APPLY"
	}
	fmt.Printf("Вставка Status по карте решений (%s) — %s, файлов: %d\n", path, mode, len(items))
	byStatus := map[string]int{}
	for _, c := range items {
		byStatus[c.To]++
	}
	for _, s := range sortedKeys(byStatus) {
		fmt.Printf("  %-12s %d\n", s, byStatus[s])
	}
	if !apply {
		return
	}
	failed := 0
	tickets.ApplyInsertions(items, func(c tickets.Classification, err error) {
		if err != nil {
			failed++
			fmt.Printf("  ✗ %s/%s: %v\n", c.Project, c.File, err)
		}
	})
	fmt.Printf("\nПрименено: %d/%d\n", len(items)-failed, len(items))
	if failed > 0 {
		os.Exit(1)
	}
}

func filterPlan(p tickets.MigrationPlan, project string) tickets.MigrationPlan {
	keep := func(m tickets.Migration) bool { return m.Project == project }
	out := tickets.MigrationPlan{}
	for _, m := range p.Migrations {
		if keep(m) {
			out.Migrations = append(out.Migrations, m)
		}
	}
	for _, m := range p.Manual {
		if keep(m) {
			out.Manual = append(out.Manual, m)
		}
	}
	for _, m := range p.NoStatus {
		if keep(m) {
			out.NoStatus = append(out.NoStatus, m)
		}
	}
	return out
}

func printPlan(plan tickets.MigrationPlan, apply bool) {
	mode := "DRY-RUN (без записи; --apply для применения)"
	if apply {
		mode = "APPLY"
	}
	fmt.Printf("Миграция легаси-статусов — %s\n\n", mode)
	byProject := map[string][]tickets.Migration{}
	var order []string
	for _, m := range plan.Migrations {
		if _, ok := byProject[m.Project]; !ok {
			order = append(order, m.Project)
		}
		byProject[m.Project] = append(byProject[m.Project], m)
	}
	for _, p := range order {
		fmt.Printf("%s:\n", p)
		for _, m := range byProject[p] {
			fmt.Printf("  %s: %s → %s\n", m.File, m.From, m.To)
		}
	}
	if len(plan.Manual) > 0 {
		fmt.Printf("\nРучная сверка (не трогаем): %d\n", len(plan.Manual))
		for _, m := range plan.Manual {
			fmt.Printf("  %s/%s: %s\n", m.Project, m.File, m.From)
		}
	}
	fmt.Printf("\nИтого: мигрировать %d, ручная сверка %d, без строки Status %d\n",
		len(plan.Migrations), len(plan.Manual), len(plan.NoStatus))
}

// cmdTicketsClassify —: без флагов — эвристический отчёт
// (порция 1); --ollama — полный проход: эвристики + LLM-разметка
// остатка, карта решений в --out (JSON) для последующего
// `tickets migrate --decisions`. Записи в тикеты НЕТ.
func cmdTicketsClassify(args []string) {
	cfg, err := loadConfig()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	var opts tickets.LLMOptions
	useOllama := false
	out := ""
	for _, a := range args {
		switch {
		case a == "--ollama":
			useOllama = true
		case strings.HasPrefix(a, "--limit="):
			fmt.Sscanf(a, "--limit=%d", &opts.Limit)
		case strings.HasPrefix(a, "--model="):
			opts.Model = strings.TrimPrefix(a, "--model=")
		case strings.HasPrefix(a, "--out="):
			out = strings.TrimPrefix(a, "--out=")
		default:
			fmt.Fprintf(os.Stderr, "unknown flag: %s\n", a)
			os.Exit(1)
		}
	}
	heur, rest := tickets.ClassifyNoStatus(cfg)
	printClassifyReport(heur, len(rest))
	if !useOllama {
		return
	}
	fmt.Printf("\nLLM-разметка остатка (%d файлов)…\n", len(rest))
	started := time.Now()
	decided, unsure, errs := tickets.LLMClassify(cfg, rest, opts)
	fmt.Printf("готово за %s: уверенные %d, спорные %d, ошибок %d\n",
		time.Since(started).Round(time.Second), len(decided), len(unsure), len(errs))

	all := append(append([]tickets.Classification{}, heur...), decided...)
	if out == "" {
		out = "tickets/-decisions.json"
	}
	writeDecisions(out, all, unsure, errs)
	printSample(all, 15)
	if len(unsure) > 0 {
		fmt.Printf("\nСпорные (llm:low/parse-error), первые 20 из %d:\n", len(unsure))
		for i, u := range unsure {
			if i >= 20 {
				break
			}
			fmt.Printf("  %s/%s → %s (%s)\n", u.Project, u.File, u.To, u.Reason)
		}
	}
}

func printClassifyReport(heur []tickets.Classification, restCount int) {
	byReason := map[string]int{}
	byProject := map[string]int{}
	for _, h := range heur {
		byReason[h.Reason]++
		byProject[h.Project]++
	}
	fmt.Printf("Эвристики — без записи\n\nПо правилам:\n")
	for _, r := range sortedKeys(byReason) {
		fmt.Printf("  %-22s %d\n", r, byReason[r])
	}
	fmt.Printf("\nПо проектам (покрыто эвристиками):\n")
	for _, p := range sortedKeys(byProject) {
		fmt.Printf("  %-30s %d\n", p, byProject[p])
	}
	fmt.Printf("\nИтого: эвристики %d, остаток на LLM %d (всего бесшапочных %d)\n",
		len(heur), restCount, len(heur)+restCount)
}

// decisionsFile — JSON-карта решений для migrate --decisions.
type decisionsFile struct {
	GeneratedAt string          `json:"generated_at"`
	Decided     []decisionEntry `json:"decided"` // применяется мигратором
	Unsure      []decisionEntry `json:"unsure"`  // только для глаз
	Errors      []string        `json:"errors,omitempty"`
}

type decisionEntry struct {
	Project string `json:"project"`
	File    string `json:"file"`
	Status  string `json:"status"`
	Reason  string `json:"reason"`
}

func writeDecisions(path string, decided, unsure []tickets.Classification, errs []string) {
	toEntries := func(cs []tickets.Classification) []decisionEntry {
		out := make([]decisionEntry, 0, len(cs))
		for _, c := range cs {
			out = append(out, decisionEntry{c.Project, c.File, c.To, c.Reason})
		}
		return out
	}
	data, err := json.MarshalIndent(decisionsFile{
		GeneratedAt: time.Now().Format(time.RFC3339),
		Decided:     toEntries(decided),
		Unsure:      toEntries(unsure),
		Errors:      errs,
	}, "", "  ")
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("Карта решений: %s (%d к применению, %d спорных)\n", path, len(decided), len(unsure))
}

func printSample(all []tickets.Classification, n int) {
	if len(all) == 0 {
		return
	}
	fmt.Printf("\nВыборка решений (%d из %d):\n", n, len(all))
	step := len(all) / n
	if step < 1 {
		step = 1
	}
	for i := 0; i < len(all) && n > 0; i += step {
		c := all[i]
		fmt.Printf("  %-45s → %-11s (%s)\n", c.Project+"/"+c.File, c.To, c.Reason)
		n--
	}
}

func sortedKeys(m map[string]int) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if m[keys[i]] != m[keys[j]] {
			return m[keys[i]] > m[keys[j]]
		}
		return keys[i] < keys[j]
	})
	return keys
}

// warnDirtyTrees — предупреждение о грязном git-дереве затрагиваемых
// проектов (риск из тикета: правим чужие репозитории).
func warnDirtyTrees(plan tickets.MigrationPlan) {
	seen := map[string]bool{}
	for _, m := range plan.Migrations {
		if seen[m.Project] {
			continue
		}
		seen[m.Project] = true
		dir := strings.TrimSuffix(m.Path, string(os.PathSeparator)+"tickets"+string(os.PathSeparator)+m.File)
		out, err := exec.Command("git", "-C", dir, "status", "--porcelain").Output()
		if err != nil {
			continue // не git-репозиторий — нечего проверять
		}
		if len(strings.TrimSpace(string(out))) > 0 {
			fmt.Printf("⚠️  %s: git-дерево грязное (%s) — правки лягут поверх\n", m.Project, dir)
		}
	}
}
