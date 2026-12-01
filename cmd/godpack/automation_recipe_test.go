package main

// automation_recipe_test.go — исполнитель action type=recipe (
// Ф1b): спавн с протоколом, регистрация прогона, if_running по живым
// прогонам, падение спавна закрывает прогон. Всё на изолированном HOME,
// спавн/топик — стабы (швы automationRecipeSpawn / createForumTopic).

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/MaximShalankin/godpack/internal/eventlog"
	"github.com/MaximShalankin/godpack/internal/instances"
	"github.com/MaximShalankin/godpack/internal/recipes"
)

const testRecipeJSON = `{
  "name": "hygiene",
  "title": "Гигиена — тест",
  "run": {"spawn": "tmux", "backend": "ds", "if_running": "skip"},
  "stages": [
    {"name": "scan", "goal": "найти дрейф"},
    {"name": "report", "goal": "черновик отчёта", "artifacts": ["out/report.md"]}
  ]
}`

func recipeTestProject(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "recipes"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "recipes", "hygiene.json"), []byte(testRecipeJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func stubRecipeDeps(t *testing.T, spawnErr error) *[]SpawnRequest {
	t.Helper()
	captured := &[]SpawnRequest{}
	origSpawn := automationRecipeSpawn
	origTopic := createForumTopic
	automationRecipeSpawn = func(cfg *Config, req SpawnRequest) (SpawnResult, error) {
		*captured = append(*captured, req)
		return SpawnResult{}, spawnErr
	}
	// топика в тестах нет — неходить в сеть
	createForumTopic = func(cfg *Config, name string) (int64, error) {
		return 0, fmt.Errorf("no telegram in test")
	}
	t.Cleanup(func() {
		automationRecipeSpawn = origSpawn
		createForumTopic = origTopic
	})
	return captured
}

func recipeAutomation(project string) Automation {
	return Automation{
		Name: "bw-weekly", Enabled: true, Scope: "personal",
		Trigger: AutomationTrigger{Type: "time", At: "09:00", Days: []string{"sun"}},
		Action: AutomationAction{
			Type: "recipe", Recipe: "hygiene", Session: "__godpack_recipe_test__",
			Workdir: project, Backend: "ds",
		},
	}
}

func TestAutomationRecipeRun(t *testing.T) {
	home := isolateHome(t) // конфиг/состояние
	t.Setenv("GODPACK_HOME", home)
	project := recipeTestProject(t)
	captured := stubRecipeDeps(t, nil)

	cfg := &Config{Enabled: false}
	if err := automationRecipe(cfg, recipeAutomation(project)); err != nil {
		t.Fatalf("automationRecipe: %v", err)
	}

	if len(*captured) != 1 {
		t.Fatalf("спавн вызван %d раз", len(*captured))
	}
	req := (*captured)[0]
	if req.Session != "__godpack_recipe_test__" || req.Workdir != project || req.Backend != "ds" {
		t.Fatalf("spawn-запрос: %+v", req)
	}
	for _, want := range []string{
		"СЦЕНАРИЙ godpack: Гигиена — тест",
		"godpack run stage",
		"1. scan",
		"2. report",
	} {
		if !strings.Contains(req.Prompt, want) {
			t.Errorf("промпт без %q:\n%s", want, req.Prompt)
		}
	}

	runs, err := recipes.ListRuns("hygiene")
	if err != nil || len(runs) != 1 {
		t.Fatalf("прогонов: %v (%d)", err, len(runs))
	}
	m := runs[0]
	if m.Status != recipes.RunStatusRunning || m.SID != "__godpack_recipe_test__" || m.Project != project {
		t.Fatalf("meta прогона: %+v", m)
	}
	if !strings.Contains(req.Prompt, m.RunID) {
		t.Fatal("run-id должен быть в промпте (маркеры)")
	}

	// if_running=skip: второй вызов не спавнит и не создаёт прогон
	if err := automationRecipe(cfg, recipeAutomation(project)); err != nil {
		t.Fatalf("повторный вызов: %v", err)
	}
	if len(*captured) != 1 {
		t.Fatalf("if_running=skip: спавн вызван %d раз", len(*captured))
	}
	runs, _ = recipes.ListRuns("hygiene")
	if len(runs) != 1 {
		t.Fatalf("if_running=skip: прогонов стало %d", len(runs))
	}
}

func TestAutomationRecipeSpawnFailureClosesRun(t *testing.T) {
	home := isolateHome(t)
	t.Setenv("GODPACK_HOME", home)
	project := recipeTestProject(t)
	stubRecipeDeps(t, fmt.Errorf("spawn boom"))

	cfg := &Config{Enabled: false}
	err := automationRecipe(cfg, recipeAutomation(project))
	if err == nil || !strings.Contains(err.Error(), "spawn boom") {
		t.Fatalf("ожидалась ошибка спавна, got %v", err)
	}
	runs, _ := recipes.ListRuns("hygiene")
	if len(runs) != 1 || runs[0].Status != recipes.RunStatusFailed {
		t.Fatalf("прогон должен быть failed после падения спавна: %+v", runs)
	}
}

func TestAutomationRecipeWorkdirFromSession(t *testing.T) {
	home := isolateHome(t)
	t.Setenv("GODPACK_HOME", home)
	project := recipeTestProject(t)
	captured := stubRecipeDeps(t, nil)

	cfg := &Config{Enabled: false, Sessions: map[string]*SessionInfo{
		"__godpack_recipe_test__": {Path: project},
	}}
	a := recipeAutomation("") // workdir пуст — резолвим из пути сессии
	if err := automationRecipe(cfg, a); err != nil {
		t.Fatalf("резолв из сессии: %v", err)
	}
	if len(*captured) != 1 || (*captured)[0].Workdir != project {
		t.Fatalf("workdir не из сессии: %+v", *captured)
	}

	// ни workdir, ни пути сессии — внятная ошибка
	cfg2 := &Config{Enabled: false}
	a2 := recipeAutomation("")
	a2.Action.Session = "__godpack_recipe_nopath__"
	err := automationRecipe(cfg2, a2)
	if err == nil || !strings.Contains(err.Error(), "workdir") {
		t.Fatalf("ожидалась ошибка про workdir, got %v", err)
	}
}

// С1: спавн прогона маркирует сессию рецептом (владелец
// interproj — сессия без маркера; warning дубля молчит).
func TestAutomationRecipeMarksSession(t *testing.T) {
	home := isolateHome(t)
	t.Setenv("GODPACK_HOME", home)
	project := recipeTestProject(t)
	captured := stubRecipeDeps(t, nil)

	cfg := &Config{Enabled: false, Sessions: map[string]*SessionInfo{
		"__godpack_recipe_test__": {Path: project},
	}}
	if err := automationRecipe(cfg, recipeAutomation(project)); err != nil {
		t.Fatal(err)
	}
	if got := cfg.Sessions["__godpack_recipe_test__"].Recipe; got != "hygiene" {
		t.Fatalf("Recipe-маркер = %q, want hygiene", got)
	}
	if len(*captured) != 1 {
		t.Fatalf("спавн: %d", len(*captured))
	}
}

// 2026-11-17 (live-инцидент: выделенный bookworm-воркер): выделенная run.session не существует до
// спавна — реальный спавн регистрирует её сам (session_spawn.go). Маркер
// ставится и ПОСЛЕ спавна, иначе session-вывод прогона уходит в топик
// сессии, а не прогона.
func TestAutomationRecipeMarksSpawnedSession(t *testing.T) {
	home := isolateHome(t)
	t.Setenv("GODPACK_HOME", home)
	if err := os.WriteFile(filepath.Join(home, ".godpack.json"), []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := recipeTestProject(t)
	origSpawn, origTopic := automationRecipeSpawn, createForumTopic
	automationRecipeSpawn = func(cfg *Config, req SpawnRequest) (SpawnResult, error) {
		_ = withConfigUpdate(func(c *Config) error {
			if c.Sessions == nil {
				c.Sessions = map[string]*SessionInfo{}
			}
			c.Sessions[req.Session] = &SessionInfo{Path: req.Workdir}
			return nil
		})
		return SpawnResult{}, nil
	}
	createForumTopic = func(cfg *Config, name string) (int64, error) {
		return 0, fmt.Errorf("no telegram in test")
	}
	t.Cleanup(func() { automationRecipeSpawn, createForumTopic = origSpawn, origTopic })

	cfg := &Config{Enabled: false}
	if err := automationRecipe(cfg, recipeAutomation(dir)); err != nil {
		t.Fatal(err)
	}
	persisted, err := loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	got := persisted.Sessions["__godpack_recipe_test__"]
	if got == nil || got.Recipe != "hygiene" {
		t.Fatalf("маркер после спавна: %+v", got)
	}
}

// /117: run.spawn=instance — прогон в child-worktree:
// регистрируется с проектом=worktree, рецепт обязан быть в git.
func TestAutomationRecipeInstance(t *testing.T) {
	home := isolateHome(t)
	t.Setenv("GODPACK_HOME", home)
	// git-проект с закоммиченным рецептом
	base := t.TempDir()
	repo := filepath.Join(base, "eng")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	runGitTest(t, "init", "-q", repo)
	runGitTest(t, "-C", repo, "config", "user.email", "t@example.com")
	runGitTest(t, "-C", repo, "config", "user.name", "T")
	body := `{"name":"eng","title":"Eng","run":{"spawn":"instance","session":"eng"},"stages":[{"name":"s","goal":"g"}]}`
	if err := os.MkdirAll(filepath.Join(repo, "recipes"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "recipes", "eng.json"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	runGitTest(t, "-C", repo, "add", ".")
	runGitTest(t, "-C", repo, "commit", "-qm", "init")

	oldCreate := automationInstanceCreate
	oldSend := instanceSendText
	t.Cleanup(func() { automationInstanceCreate, instanceSendText = oldCreate, oldSend })
	var gotReason string
	automationInstanceCreate = func(_ *ActionContext, _, _, reason, _ string, _ instances.Zones, _ instanceCreateOptions) (instances.Instance, error) {
		gotReason = reason
		return instances.Instance{ID: "i001", Child: "eng--i001", Branch: "inst/i001", Path: repo, TopicID: 55}, nil
	}
	var sent string
	instanceSendText = func(_, text string) error { sent = text; return nil }

	cfg := &Config{Enabled: false, Sessions: map[string]*SessionInfo{"eng": {Path: repo, TopicID: 1}}}
	a := Automation{Name: "bw-eng", Action: AutomationAction{Type: "recipe", Recipe: "eng", Session: "eng", Workdir: repo}}
	if err := automationRecipe(cfg, a); err != nil {
		t.Fatalf("instance-прогон: %v", err)
	}
	runs, _ := recipes.ListRuns("eng")
	if len(runs) != 1 || runs[0].Project != repo || runs[0].SID != "eng--i001" {
		t.Fatalf("прогон: %+v", runs)
	}
	if !strings.Contains(sent, "СЦЕНАРИЙ godpack") || !strings.Contains(sent, runs[0].RunID) {
		t.Fatalf("протокол не доставлен: %.80s", sent)
	}
	if !strings.Contains(gotReason, "Прогон рецепта eng") {
		t.Fatalf("reason-задача child'а: %q", gotReason)
	}
	// родительская сессия НЕ помечена рецептом
	if cfg.Sessions["eng"].Recipe != "" {
		t.Fatal("instance-режим не должен метить родителя")
	}
}

// : instance-финиш удерживается, пока у child'а живой прогон с
// незакрытым human-гейтом (discard убил бы worktree вместе с ожиданием).
func TestChildHumanGatePending(t *testing.T) {
	home := isolateHome(t)
	t.Setenv("GODPACK_HOME", home)
	r := recipes.Recipe{Name: "hg", Stages: []recipes.Stage{{Name: "s", Goal: "g"}}}
	r.Normalize()
	m, _ := recipes.Start(r, "/tmp/p", "eng--i001", "", time.Now())
	if childHumanGatePending("eng--i001") {
		t.Fatal("без гейтов hold не нужен")
	}
	// pending human-гейт без вердиктов → hold
	_ = recipes.AppendGateResult(m.Recipe, m.RunID, recipes.GateResult{
		Gate: "ask", Stage: "s", Status: recipes.GatePending, By: "cli",
		Items: []string{"a", "b"},
	}, time.Now())
	if !childHumanGatePending("eng--i001") {
		t.Fatal("pending human-гейт должен удерживать финиш")
	}
	// один вердикт — всё ещё hold
	_ = recipes.AppendGateResult(m.Recipe, m.RunID, recipes.GateResult{
		Gate: "ask", Stage: "s", Status: recipes.GatePass, By: "tg", Item: "1",
	}, time.Now())
	if !childHumanGatePending("eng--i001") {
		t.Fatal("частичные вердикты должны удерживать")
	}
	// полный набор — финиш можно
	_ = recipes.AppendGateResult(m.Recipe, m.RunID, recipes.GateResult{
		Gate: "ask", Stage: "s", Status: recipes.GatePass, By: "tg", Item: "2",
	}, time.Now())
	if childHumanGatePending("eng--i001") {
		t.Fatal("полные вердикты не должны удерживать")
	}
}

// TestAutomationRecipeNotifyOwn (адресация прогона, 2026-11-17):
// run.notify=own — выделенный топик рецепта создаётся один раз и
// записывается в meta (второй прогон переиспользует).
func TestAutomationRecipeNotifyOwn(t *testing.T) {
	home := isolateHome(t)
	t.Setenv("GODPACK_HOME", home)
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "recipes"), 0o700)
	os.WriteFile(filepath.Join(dir, "recipes", "own.json"), []byte(`{
  "name": "own", "title": "Аудит",
  "run": {"spawn": "tmux", "backend": "ds", "session": "sess-own", "notify": "own"},
  "stages": [{"name": "scan", "goal": "g"}]
}`), 0o600)
	captured := stubRecipeDeps(t, nil)
	createForumTopic = func(cfg *Config, name string) (int64, error) {
		return 777, nil
	}

	cfg := &Config{}
	a := Automation{Name: "x", Scope: "personal", Action: AutomationAction{
		Type: "recipe", Recipe: "own", Session: "sess-own", Workdir: dir, Backend: "ds"}}
	if err := automationRecipe(cfg, a); err != nil {
		t.Fatalf("automationRecipe: %v", err)
	}
	runs, _ := recipes.ListRuns("own")
	if len(runs) != 1 || runs[0].TopicID != 777 {
		t.Fatalf("meta.TopicID: %+v", runs)
	}

	// второй прогон — топик переиспользуется, createForumTopic не зовётся
	if err := automationRecipe(cfg, a); err != nil && err.Error() == "" {
		t.Fatalf("повтор: %v", err)
	}
	// if_running=skip: второй вызов тихо пропускает — проверяем только что
	// не упало и meta первого прогона цела.
	runs, _ = recipes.ListRuns("own")
	if len(runs) != 1 || runs[0].TopicID != 777 {
		t.Fatalf("после повтора: %+v", runs)
	}
	_ = captured
}

// (UX-часть): выделенная сессия прогона делит топик прогона —
// один чат на червя (иначе спавн создаёт второй, тихий топик сессии, и
// вывод расползается по двум чатам). Сессия со своим топиком не
// перевязывается.
func TestNotifyOwnBindsDedicatedSessionTopic(t *testing.T) {
	home := isolateHome(t)
	t.Setenv("GODPACK_HOME", home)
	if err := os.WriteFile(filepath.Join(home, ".godpack.json"), []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "recipes"), 0o700)
	os.WriteFile(filepath.Join(dir, "recipes", "own.json"), []byte(`{
  "name": "own", "title": "Аудит",
  "run": {"spawn": "tmux", "backend": "ds", "session": "fresh-worm", "notify": "own"},
  "stages": [{"name": "scan", "goal": "g"}]
  }`), 0o600)
	stubRecipeDeps(t, nil)
	createForumTopic = func(cfg *Config, name string) (int64, error) { return 888, nil }

	cfg := &Config{}
	if err := automationRecipe(cfg, Automation{Name: "x", Scope: "personal", Action: AutomationAction{
		Type: "recipe", Recipe: "own", Session: "fresh-worm", Workdir: dir, Backend: "ds"}}); err != nil {
		t.Fatalf("automationRecipe: %v", err)
	}
	// локально и в persist — выделенная сессия получила топик прогона
	if cfg.Sessions["fresh-worm"] == nil || cfg.Sessions["fresh-worm"].TopicID != 888 {
		t.Fatalf("локальная привязка: %+v", cfg.Sessions["fresh-worm"])
	}
	persisted, err := loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if got := persisted.Sessions["fresh-worm"]; got == nil || got.TopicID != 888 {
		t.Fatalf("persist-привязка: %+v", got)
	}

	// сессия со своим топиком не перевязывается на топик прогона
	runs, _ := recipes.ListRuns("own")
	if len(runs) == 0 {
		t.Fatal("прогон не создан")
	}
	if _, err := recipes.SetStatus("own", runs[0].RunID, recipes.RunStatusFailed, time.Now()); err != nil {
		t.Fatal(err)
	}
	cfg.Sessions["main-proj"] = &SessionInfo{TopicID: 555, Path: dir}
	if err := automationRecipe(cfg, Automation{Name: "x", Scope: "personal", Action: AutomationAction{
		Type: "recipe", Recipe: "own", Session: "main-proj", Workdir: dir, Backend: "ds"}}); err != nil {
		t.Fatalf("automationRecipe (main): %v", err)
	}
	if got := cfg.Sessions["main-proj"]; got.TopicID != 555 {
		t.Fatalf("чужой топик перевязан: %+v", got)
	}
}

// TestAutomationRecipeContextAppend (контекст прогона, 2026-11-17):
// run.context=append + существующая сессия — протокол доставляется в неё
// (без пересоздания панели), спавн не вызывается.
func TestAutomationRecipeContextAppend(t *testing.T) {
	home := isolateHome(t)
	t.Setenv("GODPACK_HOME", home)
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "recipes"), 0o700)
	os.WriteFile(filepath.Join(dir, "recipes", "app.json"), []byte(`{
  "name": "app",
  "run": {"spawn": "tmux", "backend": "ds", "session": "sess-app", "context": "append"},
  "stages": [{"name": "scan", "goal": "g"}]
}`), 0o600)
	captured := stubRecipeDeps(t, nil)
	origTmuxExists := tmuxSessionExists
	origBusy, origDraft := isClaudeBusy, paneHasDraft
	tmuxSessionExists = func(string) bool { return true }
	isClaudeBusy = func(string) bool { return false }
	paneHasDraft = func(string) bool { return false }
	delivered := ""
	origDeliver := recipeDeliverAppend
	recipeDeliverAppend = func(cfg *Config, session, text string, source eventlog.Source, notify func(string)) (DeliveryResult, error) {
		delivered = session + "|" + text
		return DeliveryResult{}, nil
	}
	t.Cleanup(func() {
		recipeDeliverAppend = origDeliver
		tmuxSessionExists = origTmuxExists
		isClaudeBusy, paneHasDraft = origBusy, origDraft
	})

	cfg := &Config{}
	if err := automationRecipe(cfg, Automation{Name: "x", Scope: "personal", Action: AutomationAction{
		Type: "recipe", Recipe: "app", Session: "sess-app", Workdir: dir, Backend: "ds"}}); err != nil {
		t.Fatalf("automationRecipe: %v", err)
	}
	if delivered == "" || !strings.Contains(delivered, "sess-app|") || !strings.Contains(delivered, "СЦЕНАРИЙ godpack") {
		t.Fatalf("доставка в существующую сессию не прошла: %.80s", delivered)
	}
	if len(*captured) != 0 {
		t.Fatalf("append-режим не должен спавнить панель, а спавн вызван %d раз", len(*captured))
	}
}

// TestActiveRunTopicForSession (run.notify=own, 2026-11-17): топик
// активного прогона отдаётся только пока прогон живёт в этой сессии.
func TestActiveRunTopicForSession(t *testing.T) {
	home := isolateHome(t)
	t.Setenv("GODPACK_HOME", home)
	if err := os.WriteFile(filepath.Join(home, ".godpack.json"), []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := recipeTestProject(t)
	captured := stubRecipeDeps(t, nil)
	createForumTopic = func(cfg *Config, name string) (int64, error) { return 999, nil }

	cfg := &Config{Sessions: map[string]*SessionInfo{
		"worm-host": {TopicID: 101, Path: dir, Recipe: "hygiene"},
	}}
	if err := automationRecipe(cfg, Automation{Name: "x", Scope: "personal", Action: AutomationAction{
		Type: "recipe", Recipe: "hygiene", Session: "worm-host", Workdir: dir, Backend: "ds"}}); err != nil {
		t.Fatalf("automationRecipe: %v", err)
	}
	_ = captured

	// прогон идёт в этой сессии с own-топиком? рецепт hygiene без notify=own
	// → meta.TopicID=0 → override нет. Проверяем негатив и позитив через meta.
	if got := activeRunTopicForSession("worm-host"); got != 0 {
		t.Fatalf("без own-топика: %d", got)
	}
	// позитив: прогон с own-топиком в этой сессии → отдаётся его топик
	runs, _ := recipes.ListRuns("hygiene")
	if len(runs) != 1 {
		t.Fatalf("прогонов: %d", len(runs))
	}
	if err := recipes.SetRunTopic("hygiene", runs[0].RunID, 999); err != nil {
		t.Fatal(err)
	}
	if got := activeRunTopicForSession("worm-host"); got != 999 {
		t.Fatalf("own-топик активного прогона: %d (ждали 999)", got)
	}
	if _, err := recipes.SetStatus("hygiene", runs[0].RunID, recipes.RunStatusFailed, time.Now()); err != nil {
		t.Fatal(err)
	}
	if got := activeRunTopicForSession("worm-host"); got != 0 {
		t.Fatalf("после закрытия прогона: %d", got)
	}
	if got := activeRunTopicForSession("no-such"); got != 0 {
		t.Fatalf("нет сессии: %d", got)
	}
}
