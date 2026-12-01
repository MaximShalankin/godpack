package main

// cmd_scaffold.go — проверка соответствия per-project фич и инструкций
// (v2, P3). Файлы не правит: AGENTS.md — собственность
// проекта, знание о включённых фичах доставляется SessionStart-хуком.
//
// godpack scaffold check [--cwd DIR] [--json]
//
// Exit: 0 — ок (missing-section допустим: динамическая инъекция),
// 1 — конфликт настроек (stale-section, unknown feature, битый конфиг).

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/MaximShalankin/godpack/internal/features"
)

type scaffoldFeature struct {
	ID      string `json:"id"`
	Enabled bool   `json:"enabled"`
	Source  string `json:"source"`
}

type scaffoldReport struct {
	Project  string            `json:"project"`
	Features []scaffoldFeature `json:"features"`
	Issues   []features.Issue  `json:"issues,omitempty"`
	OK       bool              `json:"ok"`
}

func cmdScaffold(args []string) {
	if len(args) == 0 || args[0] != "check" {
		fmt.Fprintln(os.Stderr, "usage: godpack scaffold check [--cwd DIR] [--json]")
		os.Exit(2)
	}
	project := ""
	asJSON := false
	rest := args[1:]
	for i := 0; i < len(rest); i++ {
		switch rest[i] {
		case "--json":
			asJSON = true
		case "--cwd":
			if i+1 >= len(rest) {
				fmt.Fprintln(os.Stderr, "--cwd требует значение")
				os.Exit(2)
			}
			project = rest[i+1]
			i++
		default:
			fmt.Fprintf(os.Stderr, "unknown flag %q\n", rest[i])
			os.Exit(2)
		}
	}
	if project == "" {
		cwd, err := os.Getwd()
		if err != nil {
			fmt.Fprintf(os.Stderr, "cwd: %v\n", err)
			os.Exit(2)
		}
		project = cwd
	}

	var defaults map[string]bool
	if cfg, err := loadConfigQuiet(); err == nil && cfg != nil {
		defaults = cfg.Features.Defaults
	}
	report := scaffoldCheck(project, defaults)

	if asJSON {
		data, err := json.MarshalIndent(report, "", "  ")
		if err != nil {
			fmt.Fprintf(os.Stderr, "json: %v\n", err)
			os.Exit(1)
		}
		fmt.Println(string(data))
	} else {
		printScaffoldReport(report)
	}
	if !report.OK {
		os.Exit(1)
	}
}

// scaffoldCheck — чистая сборка отчёта (тестируется без os.Exit).
func scaffoldCheck(project string, defaults map[string]bool) scaffoldReport {
	st := features.Resolve(project, defaults)
	issues := features.Check(st)
	report := scaffoldReport{Project: project, Issues: issues, OK: true}
	for _, f := range features.All() {
		report.Features = append(report.Features, scaffoldFeature{
			ID: f.ID, Enabled: st.Enabled[f.ID], Source: st.Source[f.ID],
		})
	}
	for _, iss := range issues {
		if iss.Kind != features.IssueMissingSection {
			report.OK = false
		}
	}
	return report
}

func printScaffoldReport(r scaffoldReport) {
	fmt.Printf("📁 %s\n", r.Project)
	for _, f := range r.Features {
		state := "off"
		if f.Enabled {
			state = "on"
		}
		fmt.Printf("  %-12s %s (%s)\n", f.ID, state, f.Source)
	}
	if len(r.Issues) == 0 {
		fmt.Println("✅ features ↔ AGENTS.md: ок")
		return
	}
	for _, iss := range r.Issues {
		icon := "⚠"
		switch iss.Kind {
		case features.IssueStaleSection, features.IssueUnknownFeature, features.IssueConfig:
			icon = "❌"
		}
		fmt.Printf("%s %s: %s\n", icon, iss.Kind, iss.Detail)
	}
}

// checkProjectFeatures — строка doctor'а для cwd-проекта (exit-код
// doctor не меняется; CI-гейт — `godpack scaffold check`).
func checkProjectFeatures() {
	cwd, err := os.Getwd()
	if err != nil {
		return
	}
	if _, err := os.Stat(filepath.Join(cwd, "AGENTS.md")); err != nil {
		return
	}
	var defaults map[string]bool
	if cfg := currentConfig(); cfg != nil {
		defaults = cfg.Features.Defaults
	}
	st := features.Resolve(cwd, defaults)
	issues := features.Check(st)
	fmt.Print("features........... ")
	bad := 0
	for _, iss := range issues {
		if iss.Kind != features.IssueMissingSection {
			bad++
		}
	}
	if bad == 0 {
		fmt.Printf("✅ %s\n", joinIDs(st.EnabledIDs()))
		return
	}
	for _, iss := range issues {
		if iss.Kind != features.IssueMissingSection {
			fmt.Printf("⚠ %s: %s\n", iss.Kind, iss.Detail)
		}
	}
}

func joinIDs(ids []string) string {
	out := ""
	for i, id := range ids {
		if i > 0 {
			out += ", "
		}
		out += id
	}
	if out == "" {
		return "(none)"
	}
	return out
}
