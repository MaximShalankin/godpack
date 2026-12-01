// Package recipes — сценарии godpack: декларативный протокол
// одного агентного прогона. Рецепт — файл recipes/<name>.json в проекте:
// стадии, ожидаемые артефакты, гейты, лимиты. Прогон (run) — каталог в
// ~/.godpack-runs/<recipe>/<run-id>/ с meta.json и progress.jsonl; агент
// закрывает стадии явными маркерами CLI (`godpack run stage …`), harness
// (watchdog/гейты) приходит в Ф2.
//
// Принципы: один спавн — одна сущность (никаких цепочек
// агентов); протокол инжектится в промпт целиком; наблюдаемость — пины
// (in.run.event). Валидация — warn-only по образцу automation: битый
// синтаксис — ошибка, семантика — предупреждения.
package recipes

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Enforcement — жёсткость гейтов «как с детьми».
type Enforcement string

const (
	EnforcementSoft   Enforcement = "soft"   // warn + nudge + приёмочная страница
	EnforcementGated  Enforcement = "gated"  // + обязательные человеческие гейты
	EnforcementStrict Enforcement = "strict" // + hard-deny выхода за стадию (Ф2)
)

// Gate — контрольная точка стадии.
type Gate struct {
	ID          string `json:"id"`                     // уникален в рамках рецепта
	Check       string `json:"check,omitempty"`        // команда/валидатор, exit 0 = зелёный
	Human       bool   `json:"human,omitempty"`        // кнопки AskUser/страница (Ф2)
	OnFail      string `json:"on_fail,omitempty"`      // nudge|ask|fail (default nudge)
	SummaryFile string `json:"summary_file,omitempty"` // human: дайджест-файл, уходит в чат с кнопками (С2)
}

// Stage — одна стадия прогона.
type Stage struct {
	Name      string   `json:"name"`                // kebab-case, уникален в рецепте
	Goal      string   `json:"goal"`                // что должно быть сделано
	Artifacts []string `json:"artifacts,omitempty"` // ожидаемые относительные пути
	Gates     []Gate   `json:"gates,omitempty"`
}

// Trigger — когда запускать (маппится на автоматизацию; manual — только
// руками/кнопкой).
type Trigger struct {
	Type string   `json:"type"` // time|manual|event
	Days []string `json:"days,omitempty"`
	At   string   `json:"at,omitempty"`
}

// RunPolicy — как спавнится агент прогона: tmux — сессия в каталоге
// проекта (аудиты: видит живое дерево и gitignored-знания); instance —
// child-worktree (изоляция, git-обязательный проект, рецепт в git;
// ledger живёт в worktree — память прогона не переживает discard);
// headless — пока не поддерживается исполнителем.
//
// Адресация и контекст (серая зона «куда идут сообщения прогона»,
// обсуждение с владельцем 2026-11-17): notify — куда уходят пины
// прогона (session — топик сессии, как раньше; own — выделенный топик
// «<title> · <проект>», хранится в meta и переживёт смену сессии);
// context — контекст агента (fresh — панель пересоздаётся, прогон с
// чистого контекста; append — протокол доставляется в существующую
// idle-сессию без пересоздания).
type RunPolicy struct {
	Spawn     string `json:"spawn,omitempty"`      // tmux|headless (default tmux)
	Backend   string `json:"backend,omitempty"`    // дешёвый по умолчанию
	IfRunning string `json:"if_running,omitempty"` // skip|reuse (default skip)
	Session   string `json:"session,omitempty"`    // имя сессии (tmux)
	Notify    string `json:"notify,omitempty"`     // session|own (default session)
	Context   string `json:"context,omitempty"`    // fresh|append (default fresh)
}

// Caps — лимиты прогона (защита от шума и зацикливания).
type Caps struct {
	MaxProblems int `json:"max_problems,omitempty"` // default 30
	MaxAttempts int `json:"max_attempts,omitempty"` // default 3 (Ф2)
}

// Notify — куда уходят итоги.
type Notify struct {
	Done string `json:"done,omitempty"` // none|digest|card
	Fail string `json:"fail,omitempty"` // none|digest|card
}

// Recipe — сценарий целиком (recipes/<name>.json).
type Recipe struct {
	Name           string      `json:"name"`
	Title          string      `json:"title,omitempty"`
	MinCoreVersion string      `json:"min_core_version,omitempty"` //
	Trigger        Trigger     `json:"trigger"`
	Run            RunPolicy   `json:"run"`
	Enforcement    Enforcement `json:"enforcement,omitempty"`
	Caps           Caps        `json:"caps"`
	Stages         []Stage     `json:"stages"`
	Notify         Notify      `json:"notify"`
}

var nameRe = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)

var validDays = map[string]bool{
	"mon": true, "tue": true, "wed": true, "thu": true,
	"fri": true, "sat": true, "sun": true,
}

// RecipesDir — каталог рецептов проекта.
func RecipesDir(project string) string {
	return filepath.Join(project, "recipes")
}

// Path — путь файла рецепта.
func Path(project, name string) string {
	return filepath.Join(RecipesDir(project), name+".json")
}

// Load читает и разбирает recipes/<name>.json. Синтаксис и неизвестные
// поля — ошибка (строгий импорт, как у автоматизаций); семантика — в
// Validate (warn-only).
func Load(project, name string) (Recipe, error) {
	data, err := os.ReadFile(Path(project, name))
	if err != nil {
		return Recipe{}, fmt.Errorf("recipes: %s: %w", name, err)
	}
	return Parse(name, data)
}

// Parse разбирает рецепт из байтов (web-редактор сохраняет через
// валидацию перед записью). Те же правила: строгий импорт.
func Parse(name string, data []byte) (Recipe, error) {
	var r Recipe
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&r); err != nil {
		return r, fmt.Errorf("recipes: %s: %v", name, err)
	}
	if r.Name == "" {
		r.Name = name
	}
	return r, nil
}

// Normalize заполняет пустые опциональные поля дефолтами (после Load).
func (r *Recipe) Normalize() {
	if r.Enforcement == "" {
		r.Enforcement = EnforcementSoft
	}
	if r.Run.Spawn == "" {
		r.Run.Spawn = "tmux"
	}
	if r.Run.IfRunning == "" {
		r.Run.IfRunning = "skip"
	}
	if r.Run.Notify == "" {
		r.Run.Notify = "session"
	}
	if r.Run.Context == "" {
		r.Run.Context = "fresh"
	}
	if r.Caps.MaxProblems <= 0 {
		r.Caps.MaxProblems = 30
	}
	if r.Caps.MaxAttempts <= 0 {
		r.Caps.MaxAttempts = 3
	}
	if r.Trigger.Type == "" {
		r.Trigger.Type = "manual"
	}
	for i := range r.Stages {
		for j := range r.Stages[i].Gates {
			if r.Stages[i].Gates[j].OnFail == "" {
				r.Stages[i].Gates[j].OnFail = "nudge"
			}
		}
	}
	if r.Notify.Done == "" {
		r.Notify.Done = "digest"
	}
	if r.Notify.Fail == "" {
		r.Notify.Fail = "card"
	}
}

// Validate — warn-only семантика (по образцу automation.Validate):
// возвращает предупреждения, не ошибки. Вызывать после Normalize.
func (r Recipe) Validate() []string {
	var w []string
	addw := func(format string, args ...any) {
		w = append(w, fmt.Sprintf(format, args...))
	}

	if !nameRe.MatchString(r.Name) {
		addw("recipes: %s: name должен быть kebab-case", r.Name)
	}
	if strings.TrimSpace(r.Title) == "" {
		addw("recipes: %s: пустой title (в UI будет name)", r.Name)
	}
	switch r.Trigger.Type {
	case "time":
		if r.Trigger.At == "" {
			addw("recipes: %s: trigger.time без at", r.Name)
		} else if !hhmmValid(r.Trigger.At) {
			addw("recipes: %s: trigger.at %q не HH:MM", r.Name, r.Trigger.At)
		}
		for _, d := range r.Trigger.Days {
			if !validDays[d] {
				addw("recipes: %s: неизвестный день %q", r.Name, d)
			}
		}
	case "manual", "event":
	default:
		addw("recipes: %s: неизвестный trigger.type %q (manual|time|event)", r.Name, r.Trigger.Type)
	}

	switch r.Run.Spawn {
	case "tmux", "headless", "instance":
	default:
		addw("recipes: %s: run.spawn %q (tmux|headless|instance)", r.Name, r.Run.Spawn)
	}
	switch r.Run.IfRunning {
	case "skip", "reuse":
	default:
		addw("recipes: %s: run.if_running %q (skip|reuse)", r.Name, r.Run.IfRunning)
	}
	switch r.Run.Notify {
	case "session", "own":
	default:
		addw("recipes: %s: run.notify %q (session|own)", r.Name, r.Run.Notify)
	}
	switch r.Run.Context {
	case "fresh", "append":
	default:
		addw("recipes: %s: run.context %q (fresh|append)", r.Name, r.Run.Context)
	}
	switch r.Enforcement {
	case EnforcementSoft, EnforcementGated, EnforcementStrict:
	default:
		addw("recipes: %s: enforcement %q (soft|gated|strict)", r.Name, r.Enforcement)
	}

	if len(r.Stages) == 0 {
		addw("recipes: %s: нет стадий", r.Name)
	}
	seenStage := map[string]bool{}
	seenGate := map[string]bool{}
	for _, st := range r.Stages {
		if !nameRe.MatchString(st.Name) {
			addw("recipes: %s: стадия %q: name должен быть kebab-case", r.Name, st.Name)
		}
		if seenStage[st.Name] {
			addw("recipes: %s: дубль стадии %q", r.Name, st.Name)
		}
		seenStage[st.Name] = true
		if strings.TrimSpace(st.Goal) == "" {
			addw("recipes: %s: стадия %s: пустой goal", r.Name, st.Name)
		}
		for _, a := range st.Artifacts {
			if filepath.IsAbs(a) {
				addw("recipes: %s: стадия %s: артефакт %q — ожидается относительный путь", r.Name, st.Name, a)
			}
		}
		for _, g := range st.Gates {
			if !nameRe.MatchString(g.ID) {
				addw("recipes: %s: гейт %q: id должен быть kebab-case", r.Name, g.ID)
			}
			if seenGate[g.ID] {
				addw("recipes: %s: дубль гейта %q", r.Name, g.ID)
			}
			seenGate[g.ID] = true
			if g.Check == "" && !g.Human {
				addw("recipes: %s: гейт %s: нужен check или human", r.Name, g.ID)
			}
			switch g.OnFail {
			case "nudge", "ask", "fail":
			default:
				addw("recipes: %s: гейт %s: on_fail %q (nudge|ask|fail)", r.Name, g.ID, g.OnFail)
			}
		}
	}
	switch r.Notify.Done {
	case "none", "digest", "card":
	default:
		addw("recipes: %s: notify.done %q (none|digest|card)", r.Name, r.Notify.Done)
	}
	switch r.Notify.Fail {
	case "none", "digest", "card":
	default:
		addw("recipes: %s: notify.fail %q (none|digest|card)", r.Name, r.Notify.Fail)
	}
	return w
}

func hhmmValid(s string) bool {
	if len(s) != 5 || s[2] != ':' {
		return false
	}
	h, m := s[:2], s[3:]
	for _, part := range []string{h, m} {
		for _, c := range part {
			if c < '0' || c > '9' {
				return false
			}
		}
	}
	return h >= "00" && h <= "23" && m >= "00" && m <= "59"
}
