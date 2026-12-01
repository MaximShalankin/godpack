// Package features — per-project feature registry (v2).
//
// Знание агента = f(enabled features проекта): включённые фичи приходят
// в контекст на старте сессии (SessionStart-хук claudecode и преамбула
// спавна generic/opencode), выключенные не объявляются и закрываются
// runtime-gate. AGENTS.md при этом не правится — он остаётся
// собственностью проекта.
//
// Источник правды — <project>/godpack.features.json (корень, tracked;
// НЕ .godpack/ — это control path экземпляров). Приоритет:
// project enabled > ~/.godpack.json features.defaults > Feature.Default.
// Отсутствующий/битый файл — fail-open к дефолтам: хук не падает.
package features

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
)

// ProjectFileName — файл настроек фич в корне проекта.
const ProjectFileName = "godpack.features.json"

// SessionHeader — маркер блока в контексте сессии (идемпотентность).
const SessionHeader = "godpack features: "

// Scope — где действует переключатель.
type Scope string

const (
	ScopeProject Scope = "project"
	ScopeGlobal  Scope = "global"
)

// Feature — одна возможность проекта.
type Feature struct {
	ID      string
	Title   string
	Scope   Scope
	Default bool
	// Lines — компактная карточка для SessionStart/преамбулы (1–3 строки,
	// формат "- <id>: …"). Полный текст — в templates/agents-md/ и docs/.
	Lines []string
	// Aliases — regex заголовков, по которым секция узнаётся в уже
	// существующем AGENTS.md (только для startup-check, не для правки).
	Aliases []string
}

var (
	mu       sync.RWMutex
	registry = map[string]Feature{}
)

// Register добавляет фичу в реестр (обычно из init()).
func Register(f Feature) {
	if strings.TrimSpace(f.ID) == "" {
		return
	}
	if f.Scope == "" {
		f.Scope = ScopeProject
	}
	mu.Lock()
	defer mu.Unlock()
	registry[f.ID] = f
}

// All — фичи в детерминированном порядке (по ID).
func All() []Feature {
	mu.RLock()
	out := make([]Feature, 0, len(registry))
	for _, f := range registry {
		out = append(out, f)
	}
	mu.RUnlock()
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// State — разрешённое состояние фич проекта.
type State struct {
	ProjectPath string
	Enabled     map[string]bool
	Source      map[string]string // project|global|default
	Unknown     []string          // ключи проекта, которых нет в реестре
	// UnknownGlobal — ключи ~/.godpack.json features.defaults, которых
	// нет в реестре (-гигиена, находка bookworm 2026-11-24:
	// опечатка в глобальных дефолтах раньше молча игнорировалась).
	UnknownGlobal []string
	ConfigError   string // битый/нечитаемый файл; действуют дефолты
}

type projectToggle struct {
	Enabled *bool `json:"enabled"`
}

type projectFile struct {
	Version  int                      `json:"version"`
	Features map[string]projectToggle `json:"features"`
}

func readProject(projectPath string) (map[string]projectToggle, string) {
	if strings.TrimSpace(projectPath) == "" {
		return nil, ""
	}
	data, err := os.ReadFile(filepath.Join(projectPath, ProjectFileName))
	if err != nil {
		if os.IsNotExist(err) {
			// Подсказка для переезда с v1: .godpack — control path.
			if _, lerr := os.Stat(filepath.Join(projectPath, ".godpack", "features.json")); lerr == nil {
				return nil, "features-конфиг лежит в .godpack/ (control path) — перенесите в " + ProjectFileName
			}
			return nil, ""
		}
		return nil, err.Error()
	}
	var pf projectFile
	if err := json.Unmarshal(data, &pf); err != nil {
		return nil, err.Error()
	}
	return pf.Features, ""
}

// Resolve — состояние фич проекта с учётом глобальных дефолтов.
func Resolve(projectPath string, globalDefaults map[string]bool) State {
	st := State{
		ProjectPath: projectPath,
		Enabled:     map[string]bool{},
		Source:      map[string]string{},
	}
	toggles, cfgErr := readProject(projectPath)
	st.ConfigError = cfgErr

	known := map[string]bool{}
	for _, f := range All() {
		known[f.ID] = true
		if f.Scope != ScopeGlobal {
			if t, ok := toggles[f.ID]; ok && t.Enabled != nil {
				st.Enabled[f.ID] = *t.Enabled
				st.Source[f.ID] = "project"
				continue
			}
		}
		if v, ok := globalDefaults[f.ID]; ok {
			st.Enabled[f.ID] = v
			st.Source[f.ID] = "global"
			continue
		}
		st.Enabled[f.ID] = f.Default
		st.Source[f.ID] = "default"
	}
	for id := range toggles {
		if !known[id] {
			st.Unknown = append(st.Unknown, id)
		}
	}
	sort.Strings(st.Unknown)
	for id := range globalDefaults {
		if !known[id] {
			st.UnknownGlobal = append(st.UnknownGlobal, id)
		}
	}
	sort.Strings(st.UnknownGlobal)
	return st
}

// EnabledIDs — включённые фичи в порядке реестра.
func (st State) EnabledIDs() []string {
	var out []string
	for _, f := range All() {
		if st.Enabled[f.ID] {
			out = append(out, f.ID)
		}
	}
	return out
}

// SessionLines — блок additionalContext: только включённые фичи.
// nil, если включённых фич нет (нечего объявлять).
func SessionLines(st State) []string {
	var ids []string
	var body []string
	for _, f := range All() {
		if !st.Enabled[f.ID] || len(f.Lines) == 0 {
			continue
		}
		ids = append(ids, f.ID)
		body = append(body, f.Lines...)
	}
	if len(ids) == 0 {
		return nil
	}
	return append([]string{SessionHeader + strings.Join(ids, ", ")}, body...)
}

// WithPreamble — преппенд фиче-блока к промпту спавна (generic/opencode,
// где нет SessionStart-хука). Идемпотентен по SessionHeader.
func WithPreamble(prompt, projectPath string, globalDefaults map[string]bool) string {
	prompt = strings.TrimSpace(prompt)
	if prompt == "" || strings.Contains(prompt, SessionHeader) {
		return prompt
	}
	lines := SessionLines(Resolve(projectPath, globalDefaults))
	if len(lines) == 0 {
		return prompt
	}
	return strings.Join(lines, "\n") + "\n\n" + prompt
}

// IssueKind — тип расхождения фич и инструкций.
type IssueKind string

const (
	IssueStaleSection   IssueKind = "stale-section"   // секция есть у выключенной фичи
	IssueMissingSection IssueKind = "missing-section" // секции нет у включённой фичи (info)
	IssueUnknownFeature IssueKind = "unknown-feature"
	IssueConfig         IssueKind = "config"
)

// Issue — одна находка startup-check.
type Issue struct {
	Kind    IssueKind `json:"kind"`
	Feature string    `json:"feature,omitempty"`
	Detail  string    `json:"detail"`
}

// Check — сверка настроек с AGENTS.md (или CLAUDE.md) без записи файлов.
func Check(st State) []Issue {
	var issues []Issue
	if st.ConfigError != "" {
		issues = append(issues, Issue{Kind: IssueConfig, Detail: "config: " + st.ConfigError})
	}
	for _, id := range st.Unknown {
		issues = append(issues, Issue{
			Kind: IssueUnknownFeature, Feature: id,
			Detail: "фича " + id + " не зарегистрирована (опечатка в " + ProjectFileName + "?)",
		})
	}
	for _, id := range st.UnknownGlobal {
		issues = append(issues, Issue{
			Kind: IssueUnknownFeature, Feature: id,
			Detail: "фича " + id + " не зарегистрирована (опечатка в ~/.godpack.json features.defaults?)",
		})
	}
	headings, hasDoc := projectHeadings(st.ProjectPath)
	if !hasDoc {
		return issues
	}
	for _, f := range All() {
		present := matchAny(headings, f.Aliases)
		switch {
		case !st.Enabled[f.ID] && present:
			issues = append(issues, Issue{
				Kind: IssueStaleSection, Feature: f.ID,
				Detail: "секция \"" + f.Title + "\" в инструкциях неактуальна (фича отключена)",
			})
		case st.Enabled[f.ID] && !present:
			issues = append(issues, Issue{
				Kind: IssueMissingSection, Feature: f.ID,
				Detail: "в AGENTS.md нет секции \"" + f.Title + "\" (динамическая инъекция активна)",
			})
		}
	}
	return issues
}

// WarningLine — одна короткая строка противоречий для SessionStart
// (только stale-section: выключенная фича, но секция в файле есть).
func WarningLine(st State) string {
	var parts []string
	for _, iss := range Check(st) {
		if iss.Kind == IssueStaleSection {
			parts = append(parts, iss.Detail)
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return "⚠ godpack: " + strings.Join(parts, "; ")
}

func projectHeadings(projectPath string) ([]string, bool) {
	if strings.TrimSpace(projectPath) == "" {
		return nil, false
	}
	for _, name := range []string{"AGENTS.md", "CLAUDE.md"} {
		data, err := os.ReadFile(filepath.Join(projectPath, name))
		if err != nil {
			continue
		}
		var heads []string
		for _, line := range strings.Split(string(data), "\n") {
			if strings.HasPrefix(line, "## ") {
				heads = append(heads, strings.TrimSpace(line))
			}
		}
		return heads, true
	}
	return nil, false
}

func matchAny(headings []string, aliases []string) bool {
	for _, alias := range aliases {
		re, err := regexp.Compile(alias)
		if err != nil {
			continue
		}
		for _, h := range headings {
			if re.MatchString(h) {
				return true
			}
		}
	}
	return false
}
