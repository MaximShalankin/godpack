// automation.go — automation engine glue: the scheduler tick,
// action execution (spawn/inject/headless), topic provisioning and user
// notifications.
//
// Ядро движка (persistent state, чистые due-check'и, warn-only валидация,
// busy-маркер, карточки/правки расписания и JSON-импорт) живёт в
// internal/automation. Воркер остаётся здесь: ему нужны
// currentConfig/sendNotify/runAutomationAction.
//
// Design decisions baked in here (see «Подводные камни»):
// - state lives in ~/.godpack-automation-state.json, NOT in ~/.godpack.json
// (config-protection rule, AGENTS.md);
// - state records last_outcome, so skipped windows (max_late / peak / busy)
// are marked as handled — otherwise every 30s tick would re-notify;
// - mark-then-run: the worker records last_run BEFORE executing the action,
// so a crash mid-run can lose a run but never duplicate it;
// - state writes are atomic (tmp + rename) and the worker is the only writer.

package main

import (
	"context"
	"fmt"
	"log"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/MaximShalankin/godpack/internal/automation"
	"github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/eventlog"
	"github.com/MaximShalankin/godpack/internal/harness/claudecode"
	"github.com/MaximShalankin/godpack/internal/instances"
	"github.com/MaximShalankin/godpack/internal/paths"
	"github.com/MaximShalankin/godpack/internal/permissions"
	"github.com/MaximShalankin/godpack/internal/pins"
	"github.com/MaximShalankin/godpack/internal/recipes"
)

// validateAutomations performs warn-only validation of Config.Automations
// (pattern:/027/030). Invalid entries are disabled IN MEMORY ONLY —
// the config file is never rewritten from here (AGENTS.md config-protection
// rule). Тексты — в internal/automation, здесь только печать.
func validateAutomations(cfg *Config) {
	for _, w := range automation.Validate(cfg) {
		fmt.Printf("[config] WARNING: %s\n", w)
	}
}

// ============================================================================
// Phase 2 — worker + actions
// ============================================================================

// --- worker ---

const automationTickSec = 30

// Р3.1в: собственный atomic.Value воркера упразднён — воркер
// читает единый configStore через currentConfig() (refresh по флагу/mtime).
// Держать отдельный снапшот больше не нужно: мутации конфига проходят через
// save/withConfigUpdate + requestLiveConfigReload, store подхватывает их.
func getAutomationConfig() *Config {
	return currentConfig()
}

// startAutomationWorker launches the scheduler goroutine. The
// ticker only dispatches; actions run in their own goroutines guarded by
// per-name mutexes (камень п.3 — a 30-min headless run must not stall the
// whole scheduler).
func startAutomationWorker() {
	go automationWorkerLoop()
	startAutomationEventWorker()
}

func automationWorkerLoop() {
	ticker := time.NewTicker(automationTickSec * time.Second)
	defer ticker.Stop()
	for range ticker.C {
		automationTick(time.Now())
	}
}

// automationRunLocks serializes executions of the same automation
// (камень п.4 applies to time triggers too: a re-fired spawn must
// never kill its own still-starting previous run).
// Р2.6: пер-ключевые мьютексы — через keyedLocks (keyed_locks.go).
var automationRunLocks keyedLocks

func automationRunMutex(name string) *sync.Mutex {
	return automationRunLocks.Mutex(name)
}

// automationTick is one scheduler pass: dispatch due automations, mark missed
// windows. State transitions are persisted BEFORE any action runs
// (mark-then-run: a crash may lose a run, never duplicate it).
func automationTick(now time.Time) {
	cfg := getAutomationConfig()
	if cfg == nil || len(cfg.Automations) == 0 {
		return
	}
	st := loadAutomationState()
	for _, a := range cfg.Automations {
		if !a.Enabled || a.Trigger.Type != "time" {
			continue
		}
		s := st[a.Name]

		due, ok := automationDueNow(a, s, now)
		if !ok {
			// Not due — but maybe a window expired unhandled (missed while
			// asleep / deferred past max_late): mark it skipped, notify once
			// (камень п.2 — without this every tick would re-notify).
			if missed, wasMissed := automationMissedWindow(a, s, now); wasMissed {
				outcome := automationOutcomeSkippedLate
				if s.LastOutcome == automationOutcomeDeferredPeak && s.LastDue == missed.Unix() {
					outcome = automationOutcomeSkippedPeak
				}
				s.LastRun = missed.Unix() // marks the window handled
				s.LastDue = missed.Unix()
				s.LastOutcome = outcome
				s.NotifiedAt = now.Unix()
				st[a.Name] = s
				saveAutomationState(st)
				notifyAutomationSkip(cfg, a, missed, now, outcome)
				emitPin(pins.Event{Pin: "in.schedule.tick", Session: a.Action.Session, Source: "automation",
					Payload: map[string]any{"name": a.Name, "outcome": outcome, "session": a.Action.Session}})
			}
			continue
		}

		// Deferral checks BEFORE marking (камень п.2): a deferred window stays
		// unhandled so the next tick retries within max_late.
		if reason := automationDeferReason(cfg, a); reason != "" {
			outcome := automationOutcomeDeferredBusy
			if reason == "peak" {
				outcome = automationOutcomeDeferredPeak
			}
			if s.LastDue != due.Unix() || (s.LastOutcome != automationOutcomeDeferredBusy && s.LastOutcome != automationOutcomeDeferredPeak) {
				s.LastDue = due.Unix()
				s.LastOutcome = outcome
				s.NotifiedAt = now.Unix()
				st[a.Name] = s
				saveAutomationState(st)
				notifyAutomationDefer(cfg, a, due, now, outcome)
				emitPin(pins.Event{Pin: "in.schedule.tick", Session: a.Action.Session, Source: "automation",
					Payload: map[string]any{"name": a.Name, "outcome": outcome, "session": a.Action.Session}})
			}
			continue
		}

		// mark-then-run.
		s.LastRun = due.Unix()
		s.LastDue = due.Unix()
		s.LastOutcome = automationOutcomeExecuted // tentative; runner corrects on error
		st[a.Name] = s
		if err := saveAutomationState(st); err != nil {
			log.Printf("[automation] ERROR saving state before run of %q: %v — skipping (would risk a duplicate run)", a.Name, err)
			continue
		}
		emitPin(pins.Event{Pin: "in.schedule.tick", Session: a.Action.Session, Source: "automation",
			Payload: map[string]any{"name": a.Name, "outcome": automationOutcomeExecuted, "session": a.Action.Session}})
		automationRunAsync(a.Name)
	}
}

// automationDeferReason returns "busy" or "peak" when the action must wait
// for the next tick, "" otherwise.
func automationDeferReason(cfg *Config, a Automation) string {
	tm := sessionName(a.Action.Session)
	switch a.Action.Type {
	case "spawn":
		// Only relevant when a live session would be killed.
		//: busy-маркер пишется хуками под short-именем сессии —
		// читаем тем же ключом (tmux-имя claude-* только для tmux-проверок).
		if tmuxSessionExists(tm) && (isClaudeBusy(a.Action.Session) || paneHasDraft(tm)) {
			return "busy"
		}
	case "recipe":
		//: спавним ту же tmux-сессию, что и spawn — та же защита
		// от убийства живого Claude; плюс if_running по прогонам см. в
		// automationRecipe.: busy — по short-имени.
		if tmuxSessionExists(tm) && (isClaudeBusy(a.Action.Session) || paneHasDraft(tm)) {
			return "busy"
		}
	case "inject":
		if tmuxSessionExists(tm) && isClaudeBusy(a.Action.Session) {
			return "busy"
		}
	}
	if automationInPeak(cfg, a, time.Now()) {
		return "peak"
	}
	return ""
}

// automationInPeak reports whether the automation's backend is inside a peak
// window right now (integration; AvoidPeak flag).
func automationInPeak(cfg *Config, a Automation, now time.Time) bool {
	if !a.Action.AvoidPeak {
		return false
	}
	backend := a.Action.Backend
	if backend == "" {
		backend = cfg.DefaultBackend
	}
	windows := cfg.PeakWindows[backend]
	if len(windows) == 0 {
		return false
	}
	return peakActiveEndSec(windows, now) >= 0
}

// runAutomationAction executes one automation under its per-name mutex and
// records the outcome (executed / error) in the state file.
func runAutomationAction(name string) { _, _ = runAutomationActionSync(name) }

// runAutomationActionSync — те же шаги, но с результатом: провайдер
// out.automation.run[automation] отдаёт outcome вызывающему.
// Автоматика, исчезнувшая из конфига между тиком и исполнением, — ошибка
// для явного вызова; fire-and-forget-обёртка её игнорирует, как раньше.
func runAutomationActionSync(name string) (string, error) {
	lock := automationRunMutex(name)
	lock.Lock()
	defer lock.Unlock()

	cfg := getAutomationConfig()
	if cfg == nil {
		return "", fmt.Errorf("config недоступен")
	}
	var a *Automation
	for i := range cfg.Automations {
		if cfg.Automations[i].Name == name {
			a = &cfg.Automations[i]
			break
		}
	}
	if a == nil {
		return "", fmt.Errorf("автоматика %q не найдена", name)
	}

	started := time.Now()
	err := executeAutomation(cfg, *a)
	auditAutomationRun(*a, started, err)

	st := loadAutomationState()
	s := st[name]
	outcome := automationOutcomeExecuted
	if err != nil {
		outcome = automationOutcomeError
		log.Printf("[automation] %q failed: %v", name, err)
		notifyAutomationError(cfg, *a, err)
		emitPin(pins.Event{Pin: "in.schedule.tick", Session: a.Action.Session, Source: "automation",
			Payload: map[string]any{"name": a.Name, "outcome": automationOutcomeError, "session": a.Action.Session}})
	} else {
		log.Printf("[automation] %q executed (%s)", name, a.Action.Type)
	}
	s.LastOutcome = outcome
	st[name] = s
	saveAutomationState(st)
	return outcome, err
}

// auditAutomationRun — персистентный аудит запуска автоматики (
// P1): actor system:scheduler, тип действия, сессия и итог. Текст
// промпта/аргументов не пишется. Best-effort: сбой аудита не ломает запуск.
func auditAutomationRun(a Automation, started time.Time, runErr error) {
	lg, err := eventlog.Default()
	if err != nil {
		return
	}
	f := eventlog.ActionFields{
		Action:     fmt.Sprintf("automation:%s type:%s", a.Name, a.Action.Type),
		OK:         runErr == nil,
		DurationMS: time.Since(started).Milliseconds(),
		Actor:      eventlog.SystemActor("scheduler"),
	}
	if runErr != nil {
		f.Err = runErr.Error()
		if r := []rune(f.Err); len(r) > 200 {
			f.Err = string(r[:200]) + "…"
		}
	}
	if _, err := lg.AppendAction(eventlog.SourceSystem, a.Action.Session, f); err != nil {
		logDebug("automation: audit append: %v", err)
	}
}

// executeAutomation dispatches the action.
func executeAutomation(cfg *Config, a Automation) error {
	switch a.Action.Type {
	case "spawn":
		return automationSpawn(cfg, a)
	case "inject":
		return automationInject(cfg, a)
	case "headless":
		return automationHeadless(cfg, a)
	case "instance":
		return automationInstance(cfg, a)
	case "recipe":
		return automationRecipe(cfg, a)
	}
	return fmt.Errorf("unknown action type %q", a.Action.Type)
}

// --- actions ---

// automationSpawn пересоздаёт сессию и отправляет промпт.
// Спавн живёт за пином out.session.spawn[harness]; здесь
// остаются сценарные детали автоматизации: проверка занятости до
// уведомления и текст «⏰ запуск» — он должен уйти в топик раньше
// hook-эха 💬 промпта.
// warnGatedAutomation — gated-сессия может встать на разрешении надолго
// ; предупреждаем в event log, чтобы это было видно в
// web/инспекторе, а не только в панели.
func warnGatedAutomation(cfg *Config, name string) {
	if cfg == nil {
		return
	}
	if mode, _ := permissions.FromConfig(cfg).Autonomy(name, name); mode != permissions.AutonomyGated {
		return
	}
	logDebug("automation: %s в gated-режиме — запуск может ждать разрешения", name)
	appendSessionEvent(name, eventlog.Event{
		Source: eventlog.SourceSystem, Type: eventlog.TypeSystem, Role: eventlog.RoleSystem,
		Text: "automation in gated mode: run may wait for permission",
		Meta: map[string]any{"kind": "automation_gated_warning"},
	})
}

func automationSpawn(cfg *Config, a Automation) error {
	name := a.Action.Session
	warnGatedAutomation(cfg, name)
	tm := sessionName(name)
	if tmuxSessionExists(tm) && (isClaudeBusy(name) || paneHasDraft(tm)) {
		return fmt.Errorf("session became busy between tick and execution — will not kill it")
	}

	// Топик обеспечиваем до спавна: уведомление уходит в него сразу, а сам
	// спавн переиспользует тот же топик (ensureTopic идемпотентен).
	topicID, err := ensureTopicForSession(cfg, name)
	if err != nil {
		return fmt.Errorf("topic: %w", err)
	}
	notifyAutomationRun(cfg, a, topicID)

	_, err = spawnSession(cfg, SpawnRequest{
		Session: name,
		Prompt:  a.Action.Prompt,
		Workdir: a.Action.Workdir,
		Backend: a.Action.Backend,
	})
	return err
}

// automationInject sends the prompt into a LIVE session. Missing session →
// if_missing policy: "spawn" creates it, "skip" (default) reports and stops.
// Сам ввод идёт через out.session.send[mode=inject]:
// занятость и живость панели проверяет исполнитель; политика при
// отсутствии сессии остаётся сценарием автоматизации.
func automationInject(cfg *Config, a Automation) error {
	warnGatedAutomation(cfg, a.Action.Session)
	if !tmuxSessionExists(sessionName(a.Action.Session)) {
		if a.Action.IfMissing == "spawn" {
			return automationSpawn(cfg, a)
		}
		return fmt.Errorf("session %q does not exist and if_missing=skip", a.Action.Session)
	}
	return injectSession(a.Action.Session, a.Action.Prompt)
}

// automationHeadless runs a one-shot `claude -p` and posts the output to the
// topic. Камень п.6: hooks FIRE for headless runs — workdir must
// not match any registered session's Path, otherwise hook-echo duplicates the
// output message. The Sessions entry (if created for the topic) keeps
// Path empty for the same reason.
func automationHeadless(cfg *Config, a Automation) error {
	out, err := runClaudeHeadless(cfg, a)

	//: результат headless-прогона виден в web-таймлайне, а не
	// только в Telegram. События пишем до sendMessage — Telegram может быть
	// выключен, а результат нужен локально.
	if out != "" {
		appendSessionEvent(a.Action.Session, eventlog.Event{
			Source: eventlog.SourceSystem,
			Type:   eventlog.TypeAssistantMessage,
			Role:   eventlog.RoleAssistant,
			Text:   out,
			Meta:   map[string]any{"kind": "automation_headless", "automation": a.Name, "final": true},
		})
	}
	if err != nil {
		appendSessionEvent(a.Action.Session, eventlog.Event{
			Source: eventlog.SourceSystem,
			Type:   eventlog.TypeSystem,
			Role:   eventlog.RoleSystem,
			Text:   err.Error(),
			Meta:   map[string]any{"kind": "automation_error", "automation": a.Name},
		})
	}

	topicID, terr := ensureTopicForSession(cfg, a.Action.Session)
	if terr == nil {
		header := fmt.Sprintf("⏰ %s — headless-прогон по расписанию (%s)", a.Name, formatAutomationSchedule(a))
		if err != nil {
			header += "\n\n❌ ошибка: " + err.Error()
		}
		sendNotify(cfg, cfg.GroupID, topicID, header+"\n\n"+out)
	}
	return err
}

// automationRecipe — прогон сценария: action type=recipe.
// Рецепт лежит в <workdir>/recipes/<recipe>.json; прогон регистрируется в
// ~/.godpack-runs, протокол рецепта инжектится в промпт спавна. if_running
// считается по живым прогонам рецепта (не по tmux-сессии); зависшие прогоны
// старше recipeStaleRunAge закрываются как failed. Топик — уведомительный,
// ошибка топика не роняет прогон (в отличие от spawn: результат сценария
// живёт в progress.jsonl/пине, а не в топике).
func automationRecipe(cfg *Config, a Automation) error {
	name := a.Action.Session
	if strings.TrimSpace(a.Action.Recipe) == "" {
		return fmt.Errorf("recipe: action.recipe не задан")
	}
	project := a.Action.Workdir
	if project == "" {
		if s := cfg.Sessions[name]; s != nil && s.Path != "" {
			project = s.Path
		} else {
			return fmt.Errorf("recipe: не задан action.workdir и у сессии %q нет пути", name)
		}
	}
	r, err := recipes.Load(project, a.Action.Recipe)
	if err != nil {
		return err
	}
	r.Normalize()
	for _, w := range r.Validate() {
		log.Printf("[automation] %q: recipe warning: %s", a.Name, w)
	}
	switch r.Run.Spawn {
	case "tmux", "instance":
	case "headless":
		return fmt.Errorf("recipe %s: run.spawn=headless пока не поддерживается (нужны inject-попытки)", r.Name)
	default:
		return fmt.Errorf("recipe %s: неизвестный run.spawn=%q", r.Name, r.Run.Spawn)
	}

	if n := recipes.CloseStaleRunning(r.Name, recipeStaleRunAge, time.Now()); n > 0 {
		log.Printf("[automation] %q: закрыто зависших прогонов рецепта %s: %d", a.Name, r.Name, n)
	}
	if r.Run.IfRunning != "reuse" {
		if m, ok := recipes.LastRunning(r.Name); ok {
			log.Printf("[automation] %q: прогон %s рецепта %s уже идёт (started %s) — skip",
				a.Name, m.RunID, r.Name, m.StartedAt.Local().Format("02.01 15:04"))
			return nil
		}
	}

	if r.Run.Spawn == "tmux" {
		tm := sessionName(name)
		if tmuxSessionExists(tm) && (isClaudeBusy(name) || paneHasDraft(tm)) { //: busy по short-имени
			return fmt.Errorf("recipe: session became busy between tick and execution — will not kill it")
		}
	}
	warnGatedAutomation(cfg, name)

	backend := a.Action.Backend
	if backend == "" {
		backend = r.Run.Backend
	}

	if r.Run.Spawn == "instance" {
		return recipeRunInstance(cfg, r, a, name, project, backend, preamble(a))
	}

	m, err := recipes.Start(r, project, name, backend, time.Now())
	if err != nil {
		return err
	}
	emitRunLifecyclePin(m, recipes.RunStatusRunning)

	// Адресация прогона (run.notify): own — выделенный топик рецепта на
	// проект (живёт в meta, переживает смену сессии; пины несут topic_id);
	// session — топик сессии прогона (прежнее поведение, дефолт).
	if r.Run.Notify == "own" {
		topicID := ensureRecipeTopic(cfg, r, project)
		if topicID != 0 {
			if err := recipes.SetRunTopic(r.Name, m.RunID, topicID); err != nil {
				log.Printf("[automation] %q: topic_id не записан в meta прогона: %v", a.Name, err)
			}
			// Выделенная run.session без собственного топика делит
			// топик прогона (один чат на червя: ввод, вывод и кнопки
			// вместе;: иначе спавн создаёт второй, тихий-дубль
			// топик сессии). Существующий топик не трогаем — основная
			// сессия проекта сохраняет свой.
			bindDedicatedSessionTopic(cfg, name, topicID)
			notifyAutomationRun(cfg, a, topicID)
		} else {
			log.Printf("[automation] %q: свой топик недоступен — уведомления прогона через топик сессии", a.Name)
		}
	} else if topicID, terr := ensureTopicForSession(cfg, name); terr != nil {
		log.Printf("[automation] %q: topic недоступен (%v) — прогон без Telegram-уведомления", a.Name, terr)
	} else {
		notifyAutomationRun(cfg, a, topicID)
	}

	// С1: маркер рецепт-сессии — законный сожитель пути
	// проекта (warning дубля молчит, владелец interproj — сессия без
	// маркера). Только для tmux-спавна: instance-режим не трогает
	// родительскую сессию. Ставится и здесь, и после спавна: выделенная
	// run.session регистрируется только в момент спавна — без повтора
	// её session-вывод уходил бы в топик сессии, а не прогона
	// (live 2026-11-17, выделенный bookworm-воркер).
	if r.Run.Spawn == "tmux" {
		recipeSessionMarker(cfg, name, r.Name)
	}

	prompt := "Выполни сценарий целиком: стадии строго по порядку, каждую закрывай маркером.\n\n"
	if p := strings.TrimSpace(a.Action.Prompt); p != "" {
		prompt = p + "\n\n" + prompt
	}
	prompt += recipes.ProtocolPrompt(r, m.RunID)

	// Контекст агента (run.context): append — протокол доставляется в
	// существующую idle-сессию без пересоздания панели (контекст
	// сохраняется: прогон продолжает разговор сессии); fresh (дефолт) —
	// спавн: панель пересоздаётся, прогон с чистого контекста.
	if r.Run.Spawn == "tmux" && r.Run.Context == "append" && tmuxSessionExists(sessionName(name)) {
		if _, derr := recipeDeliverAppend(cfg, name, prompt, eventlog.Source("automation"), nil); derr != nil {
			if _, serr := recipes.SetStatus(r.Name, m.RunID, recipes.RunStatusFailed, time.Now()); serr != nil {
				log.Printf("[automation] %q: закрытие упавшего прогона %s: %v", a.Name, m.RunID, serr)
			}
			emitRunLifecyclePin(m, recipes.RunStatusFailed)
			return derr
		}
		return nil
	}

	if _, err := automationRecipeSpawn(cfg, SpawnRequest{
		Session: name,
		Prompt:  prompt,
		Workdir: project,
		Backend: backend,
	}); err != nil {
		if _, serr := recipes.SetStatus(r.Name, m.RunID, recipes.RunStatusFailed, time.Now()); serr != nil {
			log.Printf("[automation] %q: закрытие упавшего прогона %s: %v", a.Name, m.RunID, serr)
		}
		emitRunLifecyclePin(m, recipes.RunStatusFailed)
		return err
	}
	if r.Run.Spawn == "tmux" {
		// спавн зарегистрировал сессию только что — маркер повторно
		// (первый вызов выше ещё не видел её в конфиге)
		recipeSessionMarker(cfg, name, r.Name)
	}
	return nil
}

// RunRecipeNow — ручной запуск прогона рецепта (кнопка «Прогнать сейчас»
// на странице прогонов, web-шов). Тот же путь, что у
// автоматизации: загрузка/валидация, if_running, спавн с протоколом.
// Возвращает run-id. Project пуст → путь сессии.
func RunRecipeNow(cfg *Config, recipeName, project, session, preamble string) (string, error) {
	if cfg == nil {
		return "", fmt.Errorf("config недоступен")
	}
	if strings.TrimSpace(recipeName) == "" {
		return "", fmt.Errorf("не задан рецепт")
	}
	if project == "" {
		if s := cfg.Sessions[session]; s != nil && s.Path != "" {
			project = s.Path
		} else {
			return "", fmt.Errorf("не задан каталог проекта (path сессии %q)", session)
		}
	}
	r, err := recipes.Load(project, recipeName)
	if err != nil {
		return "", err
	}
	r.Normalize()
	if m, ok := recipes.LastRunning(r.Name); ok {
		return m.RunID, fmt.Errorf("прогон %s уже идёт (started %s)", m.RunID, m.StartedAt.Local().Format("02.01 15:04"))
	}
	if session == "" {
		session = r.Run.Session
	}
	if session == "" {
		return "", fmt.Errorf("не задана сессия прогона (run.session в рецепте или выбор в форме)")
	}
	a := Automation{
		Name:  "manual:" + r.Name,
		Scope: "personal",
		Action: AutomationAction{
			Type: "recipe", Recipe: recipeName, Session: session,
			Workdir: project, Prompt: preamble, Backend: r.Run.Backend,
		},
	}
	if err := automationRecipe(cfg, a); err != nil {
		return "", err
	}
	if m, ok := recipes.LastRunning(r.Name); ok {
		return m.RunID, nil
	}
	return "", fmt.Errorf("прогон не зарегистрирован (if_running?)")
}

// preamble — преамбула промпта автоматизации (action.prompt).
func preamble(a Automation) string { return strings.TrimSpace(a.Action.Prompt) }

// recipeRunInstance — прогон рецепта в child-worktree (/123,
// run.spawn=instance): изоляция + git-обязательный проект. Рецепт и
// рабочие файлы — только закоммиченные (worktree их и видит); ledger
// живёт в worktree и не переживает discard-финиш — режим для write-heavy
// рецептов с diff-review, не для аудитов с памятью.
func recipeRunInstance(cfg *Config, r recipes.Recipe, a Automation, parent, project, backend, pre string) error {
	if cfg.Sessions[parent] == nil {
		return fmt.Errorf("recipe %s: instance-режим требует существующую родительскую сессию %q", r.Name, parent)
	}
	ctxIA := &ActionContext{
		Config: cfg, Session: parent,
		Source: eventlog.Source("automation"),
		IO:     &instanceWorkerIO{cfg: cfg},
	}
	task := fmt.Sprintf("Прогон рецепта %s — сейчас придёт протокол прогона.", r.Name)
	if pre != "" {
		task = pre + "\n\n" + task
	}
	reason := fmt.Sprintf("recipe %s: %s", r.Name, task)
	requestID := fmt.Sprintf("recipe:%s:%d", r.Name, time.Now().UnixNano())
	in, err := automationInstanceCreate(ctxIA, "HEAD", "recipe", reason, requestID,
		instances.Zones{}, instanceCreateOptions{
			CreateTopic: true, Automation: "recipe:" + r.Name,
			FinishPolicy: automation.InstanceMergeDiscard,
		})
	if err != nil {
		return fmt.Errorf("recipe %s: instance не создан: %w", r.Name, err)
	}
	// рецепт обязан быть в git — worktree не видит untracked
	if _, lerr := recipes.Load(in.Path, r.Name); lerr != nil {
		return fmt.Errorf("recipe %s: в worktree %s нет рецепта — закоммить recipes/%s.json (instance-режим видит только git): %v", r.Name, in.Path, r.Name, lerr)
	}
	m, serr := recipes.Start(r, in.Path, in.Child, backend, time.Now())
	if serr != nil {
		return serr
	}
	emitRunLifecyclePin(m, recipes.RunStatusRunning)

	prompt := "Выполни сценарий целиком: стадии строго по порядку, каждую закрывай маркером.\n\n"
	if pre != "" {
		prompt = pre + "\n\n" + prompt
	}
	prompt += recipes.ProtocolPrompt(r, m.RunID)
	if terr := instanceSendText(sessionName(in.Child), prompt); terr != nil {
		log.Printf("[automation] recipe %s: протокол не доставлен в %s: %v", r.Name, in.Child, terr)
	}
	return nil
}

// recipeStaleRunAge — порог «зависшего» прогона: агент мог быть убит вместе
// с сессией; running старше этого возраста закрывается при следующем запуске.
const recipeStaleRunAge = 24 * time.Hour

// automationRecipeSpawn — шов для тестов (паттерн automationInstanceCreate).
var automationRecipeSpawn = spawnSession

// recipeDeliverAppend — шов доставки протокола в существующую сессию
// (run.context=append): тот же путь, что текст из Telegram.
var recipeDeliverAppend = deliverUserText

// bindDedicatedSessionTopic — сессия прогона без собственного топика
// привязывается к топику прогона: локально (спавн ниже прочитает её же
// запись и не создаст новый топик) + persist. Сессия с топиком —
// основная сессия проекта — не перевязывается.
func bindDedicatedSessionTopic(cfg *Config, name string, topicID int64) {
	if info := cfg.Sessions[name]; info != nil && info.TopicID != 0 {
		return
	}
	if cfg.Sessions == nil {
		cfg.Sessions = make(map[string]*SessionInfo)
	}
	info := cfg.Sessions[name]
	if info == nil {
		info = &SessionInfo{}
		cfg.Sessions[name] = info
	}
	info.TopicID = topicID
	_ = withConfigUpdate(func(c *Config) error {
		if c.Sessions == nil {
			c.Sessions = make(map[string]*SessionInfo)
		}
		ci := c.Sessions[name]
		if ci == nil {
			ci = &SessionInfo{}
			c.Sessions[name] = ci
		}
		if ci.TopicID == 0 {
			ci.TopicID = topicID
		}
		return nil
	})
}

// recipeSessionMarker — маркер «сессия сейчас ведёт прогон рецепта»
// (С1): локально + persist. Nil-гварды — тихий no-op для
// сессии, которой ещё нет в конфиге (до спавна выделенной run.session).
func recipeSessionMarker(cfg *Config, name, recipe string) {
	if cfg.Sessions[name] != nil {
		cfg.Sessions[name].Recipe = recipe
	}
	_ = withConfigUpdate(func(c *Config) error {
		if c.Sessions[name] != nil {
			c.Sessions[name].Recipe = recipe
		}
		return nil
	})
}

// ensureRecipeTopic — выделенный топик рецепта на проект (run.notify=own):
// переиспользуется из прошлых прогонов (meta.TopicID), иначе создаётся
// «<title> · <проект>». 0 — недоступен (fallback на топик сессии).
func ensureRecipeTopic(cfg *Config, r recipes.Recipe, project string) int64 {
	if runs, err := recipes.ListRuns(r.Name); err == nil {
		for _, m := range runs {
			if m.Project == project && m.TopicID != 0 {
				return m.TopicID
			}
		}
	}
	title := strings.TrimSpace(r.Title)
	if title == "" {
		title = r.Name
	}
	topicID, err := createForumTopic(cfg, fmt.Sprintf("%s · %s", title, filepath.Base(project)))
	if err != nil {
		log.Printf("[automation] recipe %s: свой топик не создан: %v", r.Name, err)
		return 0
	}
	return topicID
}

// emitRunLifecyclePin — статус прогона в шину (in.run.event) из listener'а.
func emitRunLifecyclePin(m recipes.Meta, status string) {
	emitPin(pins.Event{
		Pin: "in.run.event", Session: m.SID, Source: "automation",
		Payload: map[string]any{
			"run": m.RunID, "recipe": m.Recipe, "project": m.Project,
			"kind": "status", "status": status,
			"thread_id": m.TopicID, // 0 → провода адресуют по сессии (run.notify=session)
		},
	})
}

// automationInstanceCreate is a seam for tests; production uses the same
// request→claim→create path as /instance.
var automationInstanceCreate = instanceNewWithOptions

// automationInstance is slice 2: create a sub-harness child for
// an automation, hand it the prompt as the bootstrap task, and emit the
// instance event. Finish/reuse/stream policies are later slices.
//
// Slice 2 deliberately always creates a child topic: a session with
// TopicID=0 would route hook notifications to the group's general thread.
// topic=none/on-failure are accepted but logged; they become real when the
// headless notification suppression lands (slice 6).
func automationInstance(cfg *Config, a Automation) error {
	parent := strings.TrimSpace(a.Action.Session)
	if parent == "" {
		return fmt.Errorf("instance: action.session (parent) is required")
	}
	if cfg == nil || cfg.Sessions[parent] == nil {
		return fmt.Errorf("instance: parent session %q not found", parent)
	}
	prompt := strings.TrimSpace(a.Action.Prompt)
	if prompt == "" {
		return fmt.Errorf("instance: empty prompt")
	}
	ref := strings.TrimSpace(a.Action.Ref)
	if ref == "" {
		ref = "HEAD"
	}
	taskHash := automationTaskHash(a.Name, prompt, ref, automationBackend(cfg, parent, a))
	topicPolicy := automation.EffectiveInstanceTopic(&a.Action)
	notifyPolicy := automation.EffectiveInstanceNotify(&a.Action)
	if topicPolicy != automation.InstanceTopicChild {
		log.Printf("[automation] %q: instance topic=%s not implemented in slice 2; creating child topic", a.Name, topicPolicy)
	}
	if automation.EffectiveInstanceStream(&a.Action) != automation.InstanceStreamOff {
		log.Printf("[automation] %q: instance stream=%s not implemented in slice 2", a.Name,
			automation.EffectiveInstanceStream(&a.Action))
	}
	if automationHasRunningChild(cfg, parent, a.Name) {
		if automation.EffectiveInstanceIfRunning(&a.Action) == automation.InstanceIfRunningQueue {
			log.Printf("[automation] %q: instance child is running; if_running=queue not implemented in slice 4a — skipping this run", a.Name)
		} else {
			log.Printf("[automation] %q: instance child is running; if_running=skip", a.Name)
		}
		return nil
	}
	if automationWaitingChild(cfg, parent, a.Name) {
		log.Printf("[automation] %q: child is waiting for parent review/merge; skipping this run", a.Name)
		return nil
	}
	if handled, err := automationReuseChild(cfg, a, parent, taskHash); err != nil {
		return err
	} else if handled {
		return nil
	}

	ctx := &ActionContext{
		Config:  cfg,
		Session: parent,
		Source:  eventlog.Source("automation"),
		IO:      &instanceWorkerIO{cfg: cfg},
	}
	reason := fmt.Sprintf("automation %s: %s", a.Name, prompt)
	requestID := fmt.Sprintf("automation:%s:%d", a.Name, time.Now().UnixNano())
	in, err := automationInstanceCreate(ctx, ref, "automation", reason, requestID,
		instances.Zones{}, instanceCreateOptions{
			CreateTopic:   true,
			Automation:    a.Name,
			FinishPolicy:  automation.EffectiveInstanceMerge(&a.Action),
			Import:        append([]string(nil), a.Action.Import...),
			KeepOnFailure: cloneBoolPtr(a.Action.KeepOnFailure),
			MaxTokens:     cloneInt64Ptr(a.Action.MaxTokens),
			ReusePolicy:   automation.EffectiveInstanceReuse(&a.Action),
			Backend:       a.Action.Backend,
			Harness:       a.Action.Harness,
			TaskHash:      taskHash,
			MaxAgeHours:   automation.EffectiveInstanceMaxAgeHours(&a.Action),
			MaxReuseRuns:  automation.EffectiveInstanceMaxReuseRuns(&a.Action),
			RetentionDays: cloneIntPtr(a.Action.RetentionDays),
		})
	if err != nil {
		if topicPolicy == automation.InstanceTopicOnFailure {
			automationNotifyParent(cfg, parent, fmt.Sprintf("❌ %s: child не создан: %v", a.Name, err))
		}
		return err
	}

	base := strings.TrimSuffix(in.Child, "--"+in.ID)
	if base == "" {
		base = parent
	}
	emitInstanceEvent(base, in.ID, "created", "")

	summary := fmt.Sprintf("✅ %s: child %s создан\npath: %s\nbranch: %s\ntopic: %d",
		a.Name, in.Child, in.Path, in.Branch, in.TopicID)
	switch notifyPolicy {
	case automation.InstanceNotifyParent, automation.InstanceNotifyBoth:
		automationNotifyParent(cfg, parent, summary)
	}
	if (notifyPolicy == automation.InstanceNotifyChild || notifyPolicy == automation.InstanceNotifyBoth) && in.TopicID != 0 {
		sendNotify(cfg, cfg.GroupID, in.TopicID, summary)
	}
	return nil
}

// automationHasRunningChild reports whether this automation already has an
// active child whose tmux pane is busy. Slice 4a: prevents overlapping runs
// (skip); queue is logged as not implemented.
func automationHasRunningChild(cfg *Config, parent, automationName string) bool {
	if cfg == nil || cfg.Sessions[parent] == nil {
		return false
	}
	root, err := gitOutput(cfg.Sessions[parent].Path, "rev-parse", "--show-toplevel")
	if err != nil {
		return false
	}
	base := filepath.Base(strings.TrimSpace(root))
	st, err := instances.NewService(paths.Home()).List(base)
	if err != nil {
		return false
	}
	for _, in := range st.Instances {
		if in == nil || in.Automation != automationName || in.Status != instances.StatusActive || in.Child == "" {
			continue
		}
		tm := sessionName(in.Child)
		if tmuxSessionExists(tm) && (isClaudeBusy(in.Child) || paneHasDraft(tm)) {
			return true
		}
	}
	return false
}

// automationNotifyParent sends to the parent session's topic; if it has no
// topic, falls back to the private chat.
func automationNotifyParent(cfg *Config, parent, text string) {
	threadID := int64(0)
	if info := cfg.Sessions[parent]; info != nil {
		threadID = info.TopicID
	}
	if threadID != 0 {
		sendNotify(cfg, cfg.GroupID, threadID, text)
		return
	}
	sendNotify(cfg, cfg.ChatID, 0, text)
}

// runClaudeHeadless executes `claude -p` with turn/time limits and backend env
// . Permissions are NOT skipped: without --dangerously-skip-permissions
// unpermitted tools auto-deny and the run fails honestly into the topic.
func runClaudeHeadless(cfg *Config, a Automation) (string, error) {
	if claudePath == "" {
		return "", fmt.Errorf("claude binary not found")
	}
	maxTurns := a.Action.MaxTurns
	if maxTurns <= 0 {
		maxTurns = defaultHeadlessMaxTurns
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()

	args := claudecode.HeadlessArgs(a.Action.Prompt, maxTurns, a.Action.AllowedTools)

	// Backend env: automation's Backend (else DefaultBackend), straight from
	// cfg.Backends — Sessions entries are not required for headless.
	backend := a.Action.Backend
	if backend == "" {
		backend = cfg.DefaultBackend
	}
	var env map[string]string
	if e := config.ResolveBackendEnvByName(cfg, backend); len(e) > 0 {
		env = e
	}
	if err := proxyEnsureBackend(backend); err != nil {
		return "", err
	}
	stdout, stderr, runErr := claudecode.ExecHeadless(ctx, args, a.Action.Workdir, env)

	out := strings.TrimSpace(stdout)
	if out == "" {
		out = strings.TrimSpace(stderr)
	}
	if out == "" {
		out = "(пустой вывод)"
	}
	if ctx.Err() == context.DeadlineExceeded {
		return out, fmt.Errorf("timeout after 30m")
	}
	return out, runErr
}

// ensureTopicForSessionImpl returns the session's existing topic or creates
// one (: daily spawns must not flood the group with fresh topics).
// Persists via withConfigUpdate and updates the passed config in memory so a
// caller's later save keeps the topic id. Потребители ходят через адаптер
// ensureTopicForSession (pins_session.go).
func ensureTopicForSessionImpl(cfg *Config, name string) (int64, error) {
	if info := cfg.Sessions[name]; info != nil && info.TopicID != 0 {
		return info.TopicID, nil
	}
	topicID, err := createForumTopic(cfg, name)
	if err != nil {
		return 0, err
	}
	if err := withConfigUpdate(func(c *Config) error {
		if c.Sessions == nil {
			c.Sessions = make(map[string]*SessionInfo)
		}
		info := c.Sessions[name]
		if info == nil {
			info = &SessionInfo{}
			c.Sessions[name] = info
		}
		if info.TopicID == 0 {
			info.TopicID = topicID
		}
		return nil
	}); err != nil {
		return topicID, fmt.Errorf("topic created (%d) but config save failed: %w", topicID, err)
	}
	if info := cfg.Sessions[name]; info != nil {
		info.TopicID = topicID
	}
	return topicID, nil
}

// --- notifications ---

// notifyAutomationRun posts the launch notice to the automation's topic.
// If the stored topic was deleted in Telegram ("thread not found"), a fresh
// topic is created and the config updated (камень про TopicID reuse).
func notifyAutomationRun(cfg *Config, a Automation, topicID int64) {
	msg := fmt.Sprintf("⏰ %s — запуск по расписанию (%s)", a.Name, formatAutomationSchedule(a))
	err := sendNotify(cfg, cfg.GroupID, topicID, msg)
	if err != nil && strings.Contains(strings.ToLower(err.Error()), "thread not found") {
		log.Printf("[automation] topic %d for %q is gone, recreating", topicID, a.Name)
		if info := cfg.Sessions[a.Action.Session]; info != nil {
			info.TopicID = 0 // force creation
		}
		if newID, cerr := ensureTopicForSession(cfg, a.Action.Session); cerr == nil {
			sendNotify(cfg, cfg.GroupID, newID, msg)
		}
	}
}

func notifyAutomationSkip(cfg *Config, a Automation, due, now time.Time, outcome string) {
	why := "окно пропущено"
	if outcome == automationOutcomeSkippedPeak {
		why = "пропущено из-за пика бэкенда"
	}
	sendNotify(cfg, cfg.ChatID, 0, fmt.Sprintf("⏰ %s — %s (окно %s, сейчас %s)",
		a.Name, why, due.Format("15:04 02.01"), now.Format("15:04 02.01")))
}

func notifyAutomationDefer(cfg *Config, a Automation, due time.Time, now time.Time, outcome string) {
	why := "агент занят"
	if outcome == automationOutcomeDeferredPeak {
		why = "пик бэкенда (avoid_peak)"
	}
	sendNotify(cfg, cfg.ChatID, 0, fmt.Sprintf("⏳ %s — отложено: %s (окно %s, повторные попытки до %s)",
		a.Name, why, due.Format("15:04"), due.Add(maxLate(a)).Format("15:04")))
}

func notifyAutomationError(cfg *Config, a Automation, err error) {
	sendNotify(cfg, cfg.ChatID, 0, fmt.Sprintf("❌ %s — ошибка запуска: %v", a.Name, err))
}

// activeRunTopicForSession — топик активного прогона рецепта, который
// сейчас ведёт сессия (run.notify=own): сессионный вывод (зеркало
// промпта, 💭 интерпретатора, ответ хода) уходит в топик прогона.
// 0 — сессия не ведёт прогона / у прогона нет своего топика.
func activeRunTopicForSession(session string) int64 {
	cfg, err := loadConfig()
	if err != nil || cfg == nil {
		return 0
	}
	info := cfg.Sessions[session]
	if info == nil || info.Recipe == "" {
		return 0
	}
	m, ok := recipes.LastRunning(info.Recipe)
	if !ok || m.SID != session || m.TopicID == 0 {
		return 0
	}
	return m.TopicID
}
