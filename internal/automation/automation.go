// Package automation — automation engine core: persistent state,
// pure due-checks for time triggers, warn-only validation, the busy-marker
// (which tells the scheduler whether a live Claude is mid-work) and schedule
// formatting/edits (schedule.go).
//
// Design decisions baked in here (see «Подводные камни»):
// - state lives in ~/.godpack-automation-state.json, NOT in ~/.godpack.json
// (config-protection rule, CLAUDE.md);
// - state records last_outcome, so skipped windows (max_late / peak / busy)
// are marked as handled — otherwise every 30s tick would re-notify;
// - mark-then-run: the worker records last_run BEFORE executing the action,
// so a crash mid-run can lose a run but never duplicate it (the worker
// lives in main: it needs sendNotify/runAutomationAction);
// - state writes are atomic (tmp + rename) and the worker is the only writer.
package automation

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	tconfig "github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/paths"
	"github.com/MaximShalankin/godpack/internal/tmuxx"
)

const (
	// DefaultMaxLateMin bounds how long after the scheduled time a missed
	// window may still fire (sleep catch-up). Beyond it the run is reported
	// as skipped instead of executed.
	DefaultMaxLateMin = 120
	// DefaultHeadlessMaxTurns bounds unsupervised `claude -p` runs.
	DefaultHeadlessMaxTurns = 15

	OutcomeExecuted     = "executed"
	OutcomeSkippedLate  = "skipped_late"
	OutcomeSkippedPeak  = "skipped_peak"
	OutcomeDeferredBusy = "deferred_busy"
	OutcomeDeferredPeak = "deferred_peak"
	OutcomeError        = "error"
)

// dayNames maps config day abbreviations to time.Weekday. Отдельная копия от
// peak.go намеренно: пакет не может импортировать main, а вынос peak-логики —
// отдельная волна Р1.
var dayNames = map[string]time.Weekday{
	"mon": time.Monday,
	"tue": time.Tuesday,
	"wed": time.Wednesday,
	"thu": time.Thursday,
	"fri": time.Friday,
	"sat": time.Saturday,
	"sun": time.Sunday,
}

// parseHHMM parses "HH:MM" into minutes since midnight (та же семантика, что
// у peak.go).
func parseHHMM(s string) (int, error) {
	parts := strings.Split(s, ":")
	if len(parts) != 2 {
		return 0, fmt.Errorf("bad time %q (want HH:MM)", s)
	}
	h, errH := strconv.Atoi(parts[0])
	m, errM := strconv.Atoi(parts[1])
	if errH != nil || errM != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, fmt.Errorf("bad time %q (want HH:MM)", s)
	}
	return h*60 + m, nil
}

// State is the per-automation persistent state (камень п.2).
// LastOutcome/NotifiedAt make skip-paths idempotent: a skipped window is
// marked handled and notified once, not every tick.
type State struct {
	LastRun     int64  `json:"last_run,omitempty"`     // unix ts of last EXECUTED (or marked) window
	LastDue     int64  `json:"last_due,omitempty"`     // unix ts of the window that produced LastOutcome
	LastOutcome string `json:"last_outcome,omitempty"` // executed|skipped_*|deferred_*|error
	NotifiedAt  int64  `json:"notified_at,omitempty"`  // unix ts of the last user notification
}

// StateFile is the on-disk map: automation name -> state.
type StateFile map[string]State

// StatePath returns the state file location (data root, not the config).
func StatePath() string {
	return paths.File(".godpack-automation-state.json") // Р3.2
}

// LegacyStatePath returns the pre-rename state file (read-only fallback,
// ).
func LegacyStatePath() string {
	return paths.LegacyFile(".tgtmux-automation-state.json")
}

// LoadState reads the state file; a missing/corrupt file yields an empty map
// (automations simply see last_run=0).
func LoadState() StateFile {
	st := StateFile{}
	data, err := os.ReadFile(StatePath())
	if err != nil {
		if old, lerr := os.ReadFile(LegacyStatePath()); lerr == nil {
			data, err = old, nil
		}
	}
	if err != nil {
		return st
	}
	if err := json.Unmarshal(data, &st); err != nil {
		fmt.Printf("[automation] WARNING: corrupt state file %s: %v (starting fresh)\n", StatePath(), err)
		return StateFile{}
	}
	return st
}

// SaveState writes state atomically (tmp + rename). Only the automation
// worker calls this.
func SaveState(st StateFile) error {
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	path := StatePath()
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

// MaxLate returns the effective late-window for the automation.
func MaxLate(a tconfig.Automation) time.Duration {
	if a.Action.MaxLateMin > 0 {
		return time.Duration(a.Action.MaxLateMin) * time.Minute
	}
	return DefaultMaxLateMin * time.Minute
}

// DayApplies reports whether the automation's Days filter includes the given
// weekday. Empty Days = every day.
func DayApplies(a tconfig.Automation, day time.Weekday) bool {
	if len(a.Trigger.Days) == 0 {
		return true
	}
	for _, d := range a.Trigger.Days {
		if wd, ok := dayNames[d]; ok && wd == day {
			return true
		}
	}
	return false
}

// DueNow is the pure due-check for time triggers.
// It returns the window the automation should fire for, if any.
//
// Both TODAY's and YESTERDAY's windows are considered: a tick shortly after
// midnight must still catch yesterday's 23:59 window (камень п.10). A window
// fires when: the day filter matched at the window's due time, the window was
// not handled yet (st.LastRun < due), and now is within [due, due+maxLate).
func DueNow(a tconfig.Automation, st State, now time.Time) (time.Time, bool) {
	if a.Trigger.Type != "time" {
		return time.Time{}, false
	}
	atMin, err := parseHHMM(a.Trigger.At)
	if err != nil {
		return time.Time{}, false // warn-only validation already reported it
	}

	late := MaxLate(a)
	// Candidates: today's and yesterday's window, newest first.
	for dayOffset := 0; dayOffset <= 1; dayOffset++ {
		day := now.AddDate(0, 0, -dayOffset)
		due := time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, now.Location()).
			Add(time.Duration(atMin) * time.Minute)
		if now.Before(due) {
			continue // window hasn't started (today's future window)
		}
		if !now.Before(due.Add(late)) {
			continue // window is too old — skipped_late, not executed
		}
		if !DayApplies(a, day.Weekday()) {
			continue
		}
		if st.LastRun >= due.Unix() {
			continue // already handled
		}
		return due, true
	}
	return time.Time{}, false
}

// MissedWindow reports an expired-but-unhandled window (due+maxLate already
// passed). Mirrors DueNow's today/yesterday scan, with one exception: for a
// never-yet-run automation (LastRun == 0) yesterday's window is NOT reported —
// otherwise a freshly added automation would immediately nag about a window
// that predates its existence (found by TestAutomationMissedWindow,
// 2026-09-18).
func MissedWindow(a tconfig.Automation, st State, now time.Time) (time.Time, bool) {
	atMin, err := parseHHMM(a.Trigger.At)
	if err != nil {
		return time.Time{}, false
	}
	late := MaxLate(a)
	for dayOffset := 0; dayOffset <= 1; dayOffset++ {
		if dayOffset == 1 && st.LastRun == 0 {
			break // never ran → yesterday's window predates the automation
		}
		day := now.AddDate(0, 0, -dayOffset)
		due := time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, now.Location()).
			Add(time.Duration(atMin) * time.Minute)
		if now.Before(due.Add(late)) {
			continue // still open (DueNow's job) or in the future
		}
		if !DayApplies(a, day.Weekday()) {
			continue
		}
		if st.LastRun >= due.Unix() {
			continue // handled (executed or already marked skipped)
		}
		return due, true
	}
	return time.Time{}, false
}

// Problems returns all validation problems of one automation.
// Shared by the warn-only loadConfig path (Validate) and the JSON import,
// which needs error TEXTS for the chat reply.
func Problems(cfg *tconfig.Config, a *tconfig.Automation) []string {
	var probs []string
	add := func(format string, args ...interface{}) {
		probs = append(probs, fmt.Sprintf(format, args...))
	}

	if a.Name == "" {
		add("пустое name")
	}
	switch strings.TrimSpace(a.Scope) {
	case tconfig.AutomationScopeProject:
		if strings.TrimSpace(a.Project) == "" {
			add("scope=project: пустой project (или action.session)")
		}
	case tconfig.AutomationScopePersonal:
		if strings.TrimSpace(a.Project) != "" {
			add("scope=personal: project должен быть пустым")
		}
	case "":
		add("scope не задан (project|personal)")
	default:
		add("неизвестный scope %q (project|personal)", a.Scope)
	}
	switch a.Trigger.Type {
	case "time":
		if _, err := parseHHMM(a.Trigger.At); err != nil {
			add("trigger.at: %v", err)
		}
		for _, d := range a.Trigger.Days {
			if _, ok := dayNames[d]; !ok {
				add("trigger.days: неизвестный день %q (mon..sun)", d)
			}
		}
		if a.Trigger.Event != "" || len(a.Trigger.Kinds) > 0 {
			add("trigger.event/kinds имеют смысл только для type=event")
		}
	case "event":
		if a.Trigger.At != "" || len(a.Trigger.Days) > 0 {
			add("trigger.event не использует at/days")
		}
		pin := EffectiveEventPin(a)
		if !strings.HasPrefix(pin, "in.") {
			add("trigger.event %q должен быть входным пином in.*", pin)
		}
		if pin != DefaultEventPin {
			add("trigger.event пока поддерживает только %q", DefaultEventPin)
		}
		for _, k := range a.Trigger.Kinds {
			if !InstanceEventKinds[strings.TrimSpace(k)] {
				add("trigger.kinds: неизвестный kind %q (created|failed|finished|merged)", k)
			}
		}
		if a.Action.Type == "instance" {
			add("event-triggered automation не может иметь action.type=instance (риск петли)")
		}
	case "file", "http":
		add("trigger.type %q not implemented yet", a.Trigger.Type)
	default:
		add("неизвестный trigger.type %q (нужно \"time\" или \"event\")", a.Trigger.Type)
	}

	switch a.Action.Type {
	case "spawn", "headless":
		if a.Action.Workdir == "" {
			add("action.workdir обязателен для %s", a.Action.Type)
		}
	case "inject":
		if a.Action.IfMissing != "" && a.Action.IfMissing != "spawn" && a.Action.IfMissing != "skip" {
			add("action.if_missing должен быть \"spawn\" или \"skip\", получено %q", a.Action.IfMissing)
		}
	case "instance":
		probs = append(probs, instanceProblems(&a.Action)...)
	case "recipe":
		if strings.TrimSpace(a.Action.Recipe) == "" {
			add("action.recipe обязателен для type=recipe")
		}
		// workdir опционален: проект резолвится из пути сессии в рантайме
	case "":
		add("action.type не задан (spawn|inject|headless|instance|recipe)")
	default:
		add("неизвестный action.type %q (spawn|inject|headless|instance|recipe)", a.Action.Type)
	}
	if a.Action.Session == "" {
		add("action.session обязателен")
	}
	if a.Action.Prompt == "" && a.Action.Type != "recipe" {
		add("action.prompt пустой") // recipe собирает промпт из протокола рецепта
	}
	if a.Action.Backend != "" {
		//: адрес может быть градацией "qwen/flash".
		if !tconfig.BackendKnown(cfg, a.Action.Backend) {
			add("action.backend %q отсутствует в backends", a.Action.Backend)
		}
	}
	if a.Action.MaxLateMin < 0 {
		add("action.max_late_min должен быть >= 0")
	}
	if a.Action.MaxTurns < 0 {
		add("action.max_turns должен быть >= 0")
	}
	if a.Action.Workdir != "" && (a.Action.Type == "spawn" || a.Action.Type == "headless") {
		if info, err := os.Stat(a.Action.Workdir); err != nil || !info.IsDir() {
			add("action.workdir %q не существует (spawn не сможет создать сессию)", a.Action.Workdir)
		}
	}
	return probs
}

// Validate performs warn-only validation of Config.Automations (pattern:
// /027/030) and disables invalid entries IN MEMORY ONLY — the config
// file is never rewritten from here (CLAUDE.md config-protection rule).
// Returns warning texts (without the "[config] WARNING:" prefix); the caller
// prints them.
func Validate(cfg *tconfig.Config) []string {
	if len(cfg.Automations) == 0 {
		return nil
	}
	var warns []string
	seen := make(map[string]bool, len(cfg.Automations))
	for i := range cfg.Automations {
		a := &cfg.Automations[i]
		if !a.Enabled {
			continue // disabled entries are inert; no need to nag about their fields
		}
		if a.Name != "" && seen[a.Name] {
			warns = append(warns, fmt.Sprintf("automation %q: duplicate name — disabled in memory", a.Name))
			a.Enabled = false
			continue
		}
		seen[a.Name] = true
		if probs := Problems(cfg, a); len(probs) > 0 {
			warns = append(warns, fmt.Sprintf("automation %q: %s — disabled in memory", a.Name, strings.Join(probs, "; ")))
			a.Enabled = false
		}
	}
	return warns
}

// --- busy marker (камень п.1, решение этапа 0) ---

// BusyMarkerTTL is generous on purpose: a long thinking stretch without tool
// calls must not look idle mid-work. PostToolUse/PermissionRequest hooks touch
// the marker, so tool-heavy runs keep it fresh indefinitely. Stale = idle =
// crash-safe (a killed claude never leaves a permanent busy flag).
const BusyMarkerTTL = 2 * time.Hour

// BusyMarkerPath — per-session marker location (in /tmp, not the data root:
// it is ephemeral process state).
func BusyMarkerPath(session string) string {
	return filepath.Join("/tmp", "tgtmux-busy-"+session)
}

// MarkBusy (re)writes the busy marker; called from UserPromptSubmit and
// used to refresh from PostToolUse/PermissionRequest hooks.
func MarkBusy(session string) {
	if session == "" {
		return
	}
	os.WriteFile(BusyMarkerPath(session), []byte(fmt.Sprintf("%d", time.Now().Unix())), 0600)
}

// TouchBusyIfExists refreshes the marker only if it already exists —
// PostToolUse/PermissionRequest must not create phantom markers for sessions
// whose UserPromptSubmit hook never ran.
func TouchBusyIfExists(session string) {
	if session == "" {
		return
	}
	if _, err := os.Stat(BusyMarkerPath(session)); err == nil {
		MarkBusy(session)
	}
}

// ClearBusy removes the marker; called unconditionally at the top of the Stop
// hook (local and reliable — no network involved).
func ClearBusy(session string) {
	if session == "" {
		return
	}
	os.Remove(BusyMarkerPath(session))
}

// IsBusy reports whether the session's Claude is mid-work (generating,
// tool-calling, or waiting on a permission/question answer). Unparseable
// marker content counts as busy — the conservative side (spawn must not kill
// a session on a corrupt marker).
func IsBusy(session string) bool {
	data, err := os.ReadFile(BusyMarkerPath(session))
	if err != nil {
		return false
	}
	ts, err := strconv.ParseInt(strings.TrimSpace(string(data)), 10, 64)
	if err != nil {
		return true // corrupt marker → assume busy (safe side)
	}
	return time.Since(time.Unix(ts, 0)) < BusyMarkerTTL
}

// PaneHasDraft reports whether the session's input line has unsubmitted text
// (камень п.7б): hooks cannot see a draft, so spawn checks the pane
// before killing the session. Heuristic: last visible ❯-line with non-empty
// content after the prompt glyph.
func PaneHasDraft(tmuxSession string) bool {
	out, err := exec.Command(tmuxx.Bin(), "capture-pane", "-t", tmuxSession, "-p").Output()
	if err != nil {
		return true // can't look → assume draft (safe side: don't kill)
	}
	lines := strings.Split(string(out), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := lines[i]
		idx := strings.Index(line, "❯")
		if idx < 0 {
			continue
		}
		return strings.TrimSpace(line[idx+len("❯"):]) != ""
	}
	return false
}
