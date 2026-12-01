package main

// cmd_recipes_test.go — гейт-флоу CLI: красный гейт →
// попытки → провал прогона; human-гейт pending → решение → pass; порядок
// стадий; watchdog осиротевших прогонов. Всё на изолированном HOME,
// listener не нужен (эмит — fail-open).

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MaximShalankin/godpack/internal/recipes"
)

const gateRecipeJSON = `{
  "name": "gated",
  "title": "Гейты — тест",
  "caps": {"max_attempts": 2},
  "stages": [
    {"name": "work", "goal": "сделать", "artifacts": ["out.txt"],
     "gates": [{"id": "file-ok", "check": "test -f ok-marker"}]},
    {"name": "review", "goal": "владелец",
     "gates": [{"id": "owner", "human": true}]},
    {"name": "final", "goal": "финал"}
  ]
}`

const humanRecipeJSON = `{
  "name": "human",
  "title": "Human — тест",
  "stages": [
    {"name": "only", "goal": "спросить", "gates": [{"id": "ask", "human": true}]}
  ]
}`

// startTestRun — создаёт прогон по рецепту из строки JSON.
func startTestRun(t *testing.T, home, body string) (recipes.Meta, recipes.Recipe, string) {
	t.Helper()
	//: тест действует как сессия-владелец прогона (не как
	// посторонняя панель/tmux-окружение).
	t.Setenv("GODPACK_SESSION", "__recipe_gate_test__")
	t.Setenv("TMUX_PANE", "")
	var name string
	for _, line := range strings.Split(body, "\n") {
		if i := strings.Index(line, "\"name\":"); i >= 0 {
			frag := line[i+7:]
			name = strings.Trim(strings.TrimSpace(strings.SplitN(frag, ",", 2)[0]), "\" ,")
			break
		}
	}
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "recipes"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "recipes", name+".json"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	r, err := recipes.Load(dir, name)
	if err != nil {
		t.Fatal(err)
	}
	r.Normalize()
	m, err := recipes.Start(r, dir, "__recipe_gate_test__", "", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return m, r, dir
}

func TestRunStageGatesRedThenFail(t *testing.T) {
	home := isolateHome(t)
	t.Setenv("GODPACK_HOME", home)
	m, r, _ := startTestRun(t, home, gateRecipeJSON)

	// первая попытка: маркера нет — красный, стадия не закрыта
	err := runStageGates(m, r, true, "work", "", "")
	if err == nil || !strings.Contains(err.Error(), "красный") {
		t.Fatalf("ожидался красный гейт, got %v", err)
	}
	// стадия не закрыта — прогресса done нет
	prog, _ := recipes.ReadProgress(m.Recipe, m.RunID)
	for _, p := range prog {
		if p.Type == recipes.ProgressStage && p.Stage == "work" && p.Event == "done" {
			t.Fatal("стадия не должна закрыться при красном гейте")
		}
	}

	// вторая попытка (кэп 2) — прогон проваливается
	err = runStageGates(m, r, true, "work", "", "")
	if err == nil || !strings.Contains(err.Error(), "провален") {
		t.Fatalf("ожидался провал прогона, got %v", err)
	}
	meta, _ := recipes.LoadMeta(m.Recipe, m.RunID)
	if meta.Status != recipes.RunStatusFailed {
		t.Fatalf("прогон должен быть failed: %+v", meta)
	}

	// зелёный вариант: маркер на месте — гейт проходит с первой попытки
	m2, r2, dir2 := startTestRun(t, home, strings.Replace(gateRecipeJSON, "test -f ok-marker", "true", 1))
	_ = dir2
	if err := runStageGates(m2, r2, true, "work", "", ""); err != nil {
		t.Fatalf("зелёный гейт: %v", err)
	}
}

func TestRunStageGatesHuman(t *testing.T) {
	home := isolateHome(t)
	t.Setenv("GODPACK_HOME", home)
	m, r, _ := startTestRun(t, home, humanRecipeJSON)

	// первый вызов — pending, ошибка «жду решения»
	err := runStageGates(m, r, true, "only", "", "")
	if err == nil || !strings.Contains(err.Error(), "решени") {
		t.Fatalf("ожидался pending human-гейт, got %v", err)
	}
	parked, _ := recipes.LoadMeta(m.Recipe, m.RunID)
	if parked.State != recipes.RunStateAwaitingOwner || !recipes.IsParked(parked, time.Now()) {
		t.Fatalf("pending human-гейт должен парковать прогон: %+v", parked)
	}

	// повтор до решения — всё ещё ждём
	err = runStageGates(m, r, true, "only", "", "")
	if err == nil || !strings.Contains(err.Error(), "жду решения") {
		t.Fatalf("pending должен держать стадию, got %v", err)
	}

	// решение (как из TG-callback) → следующий вызов проходит
	if err := recipes.AppendGateResult(m.Recipe, m.RunID, recipes.GateResult{
		Gate: "ask", Stage: "only", Status: recipes.GatePass, By: "tg",
	}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := runStageGates(m, r, true, "only", "", ""); err != nil {
		t.Fatalf("после решения гейт зелёный: %v", err)
	}
	unparked, _ := recipes.LoadMeta(m.Recipe, m.RunID)
	if unparked.State != "" || unparked.ParkedUntil != nil {
		t.Fatalf("после решения парковка должна сняться: %+v", unparked)
	}
}

func TestRunCtlGateResolvesPending(t *testing.T) {
	home := isolateHome(t)
	t.Setenv("GODPACK_HOME", home)
	m, r, _ := startTestRun(t, home, humanRecipeJSON)
	if err := runStageGates(m, r, true, "only", "", ""); err == nil {
		t.Fatal("pending ожидался")
	}

	// `godpack run gate @last ask pass`
	if err := runCtlGate([]string{"@last", "ask", "pass"}); err != nil {
		t.Fatalf("runCtlGate: %v", err)
	}
	res, _ := recipes.ReadGateResults(m.Recipe, m.RunID)
	if len(res) != 2 || res[1].Status != recipes.GatePass || res[1].By != "manual" {
		t.Fatalf("результат решения: %+v", res)
	}
	meta, _ := recipes.LoadMeta(m.Recipe, m.RunID)
	if meta.State != "" || meta.ParkedUntil != nil {
		t.Fatalf("решение гейта должно снять парковку: %+v", meta)
	}

	// повторное решение без pending — ошибка
	if err := runCtlGate([]string{"@last", "ask", "fail"}); err == nil {
		t.Fatal("повторное решение должно падать")
	}
}

func TestResumeRunSpawnsWhenSessionDead(t *testing.T) {
	home := isolateHome(t)
	t.Setenv("GODPACK_HOME", home)
	if err := os.WriteFile(filepath.Join(home, ".godpack.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	m, r, _ := startTestRun(t, home, humanRecipeJSON)
	if err := runStageGates(m, r, true, "only", "", ""); err == nil {
		t.Fatal("ожидался pending human-гейт")
	}

	origExists := tmuxSessionExists
	tmuxSessionExists = func(string) bool { return false }
	origSpawn := automationRecipeSpawn
	var got SpawnRequest
	automationRecipeSpawn = func(_ *Config, req SpawnRequest) (SpawnResult, error) {
		got = req
		return SpawnResult{}, nil
	}
	t.Cleanup(func() {
		tmuxSessionExists = origExists
		automationRecipeSpawn = origSpawn
	})

	if err := resumeRun(m, "gate answered"); err != nil {
		t.Fatalf("resumeRun: %v", err)
	}
	if got.Session != m.SID {
		t.Fatalf("spawn session = %q, want %q", got.Session, m.SID)
	}
	if !strings.Contains(got.Prompt, "Продолжи прогон") || !strings.Contains(got.Prompt, "ask") {
		t.Fatalf("prompt не похож на продолжение прогона: %q", got.Prompt)
	}
	meta, _ := recipes.LoadMeta(m.Recipe, m.RunID)
	if meta.State != "" || meta.ParkedUntil != nil {
		t.Fatalf("resume должен снять парковку: %+v", meta)
	}

	// закрытый прогон возобновлять нельзя
	_, _ = recipes.SetStatus(m.Recipe, m.RunID, recipes.RunStatusDone, time.Now())
	if err := resumeRun(m, "again"); err == nil {
		t.Fatal("resume закрытого прогона должен падать")
	}
}

func TestHandleRunGateCallbackResumesDeadSession(t *testing.T) {
	home := isolateHome(t)
	t.Setenv("GODPACK_HOME", home)
	if err := os.WriteFile(filepath.Join(home, ".godpack.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	m, r, _ := startTestRun(t, home, humanRecipeJSON)
	if err := runStageGates(m, r, true, "only", "", ""); err == nil {
		t.Fatal("ожидался pending human-гейт")
	}

	origExists := tmuxSessionExists
	tmuxSessionExists = func(string) bool { return false }
	origSpawn := automationRecipeSpawn
	var got SpawnRequest
	automationRecipeSpawn = func(_ *Config, req SpawnRequest) (SpawnResult, error) {
		got = req
		return SpawnResult{}, nil
	}
	t.Cleanup(func() {
		tmuxSessionExists = origExists
		automationRecipeSpawn = origSpawn
	})

	// Кнопка ✅ после смерти tmux: вердикт пишется, парковка снимается,
	// сессия поднимается заново.
	handleRunGateCallback(nil, &CallbackQuery{
		ID: "cb1", Data: "gate:" + m.RunID + ":ask:pass",
	})
	if got.Session != m.SID {
		t.Fatalf("callback не возобновил сессию: %+v", got)
	}
	res, _ := recipes.ReadGateResults(m.Recipe, m.RunID)
	if len(res) == 0 || res[len(res)-1].Status != recipes.GatePass {
		t.Fatalf("вердикт не записан: %+v", res)
	}
	meta, _ := recipes.LoadMeta(m.Recipe, m.RunID)
	if meta.State != "" || meta.ParkedUntil != nil {
		t.Fatalf("парковка не снята: %+v", meta)
	}
}

func TestRunCtlStageOrdering(t *testing.T) {
	home := isolateHome(t)
	t.Setenv("GODPACK_HOME", home)
	m, _, _ := startTestRun(t, home, gateRecipeJSON)

	// вторая стадия при незакрытой первой — ошибка порядка
	err := runCtlStage([]string{m.RunID, "start", "review"})
	if err == nil || !strings.Contains(err.Error(), "порядок стадий") {
		t.Fatalf("ожидалась ошибка порядка, got %v", err)
	}
	// первая — можно
	if err := runCtlStage([]string{m.RunID, "start", "work"}); err != nil {
		t.Fatalf("start work: %v", err)
	}
}

func TestRunsWatchdogClosesOrphan(t *testing.T) {
	home := isolateHome(t)
	t.Setenv("GODPACK_HOME", home)

	r := recipes.Recipe{Name: "wd", Stages: []recipes.Stage{{Name: "solo", Goal: "дело"}}}
	r.Normalize()

	// осиротевший: сессии нет, прогресс старый
	orphan, _ := recipes.Start(r, "/tmp/p", "__wd_dead__", "", time.Now().Add(-2*time.Hour))
	_ = recipes.AppendProgress(orphan.Recipe, orphan.RunID,
		recipes.Progress{Type: recipes.ProgressStage, Stage: "solo", Event: "start"}, time.Now().Add(-2*time.Hour))

	// свежий: сессии нет, но прогресс недавний
	fresh, _ := recipes.Start(r, "/tmp/p", "__wd_dead_too__", "", time.Now().Add(-time.Minute))
	_ = recipes.AppendProgress(fresh.Recipe, fresh.RunID,
		recipes.Progress{Type: recipes.ProgressStage, Stage: "solo", Event: "start"}, time.Now().Add(-time.Minute))

	// живой: сессия существует
	alive, _ := recipes.Start(r, "/tmp/p", "__wd_alive__", "", time.Now().Add(-2*time.Hour))
	_ = recipes.AppendProgress(alive.Recipe, alive.RunID,
		recipes.Progress{Type: recipes.ProgressStage, Stage: "solo", Event: "start"}, time.Now().Add(-2*time.Hour))

	// припаркованный: сессии нет, прогресс старый, но владелец ещё думает
	parked, _ := recipes.Start(r, "/tmp/p", "__wd_parked__", "", time.Now().Add(-2*time.Hour))
	_ = recipes.AppendProgress(parked.Recipe, parked.RunID,
		recipes.Progress{Type: recipes.ProgressStage, Stage: "solo", Event: "start"}, time.Now().Add(-2*time.Hour))
	if _, err := recipes.Park(parked.Recipe, parked.RunID, time.Now().Add(time.Hour), time.Now()); err != nil {
		t.Fatal(err)
	}

	orig := runsWatchdogSessionExists
	runsWatchdogSessionExists = func(name string) bool { return name == sessionName("__wd_alive__") }
	t.Cleanup(func() { runsWatchdogSessionExists = orig })

	runsWatchdogPass(time.Now())

	for _, tc := range []struct {
		m    recipes.Meta
		want string
	}{
		{orphan, recipes.RunStatusFailed},
		{fresh, recipes.RunStatusRunning},
		{alive, recipes.RunStatusRunning},
		{parked, recipes.RunStatusRunning},
	} {
		got, err := recipes.LoadMeta(tc.m.Recipe, tc.m.RunID)
		if err != nil {
			t.Fatal(err)
		}
		if got.Status != tc.want {
			t.Fatalf("прогон %s: статус %s, ожидался %s", tc.m.RunID, got.Status, tc.want)
		}
	}
	got, _ := recipes.LoadMeta(parked.Recipe, parked.RunID)
	if got.State != recipes.RunStateAwaitingOwner || got.ParkedUntil == nil {
		t.Fatalf("парковка снята watchdog'ом раньше срока: %+v", got)
	}
}

func TestRunsWatchdogAutoUnparksExpired(t *testing.T) {
	home := isolateHome(t)
	t.Setenv("GODPACK_HOME", home)
	r := recipes.Recipe{Name: "wd2", Stages: []recipes.Stage{{Name: "solo", Goal: "дело"}}}
	r.Normalize()
	now := time.Now()
	m, _ := recipes.Start(r, "/tmp/p", "__wd_expired__", "", now.Add(-2*time.Hour))
	_ = recipes.AppendProgress(m.Recipe, m.RunID,
		recipes.Progress{Type: recipes.ProgressStage, Stage: "solo", Event: "start"}, now.Add(-2*time.Hour))
	if _, err := recipes.Park(m.Recipe, m.RunID, now.Add(-time.Minute), now.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}

	orig := runsWatchdogSessionExists
	runsWatchdogSessionExists = func(string) bool { return false }
	t.Cleanup(func() { runsWatchdogSessionExists = orig })

	// срок истёк — auto-unpark, прогон ещё живёт (свежий progress от Unpark)
	runsWatchdogPass(now)
	got, _ := recipes.LoadMeta(m.Recipe, m.RunID)
	if got.Status != recipes.RunStatusRunning || got.ParkedUntil != nil {
		t.Fatalf("auto-unpark: %+v", got)
	}
	// обычный grace истёк — теперь watchdog закрывает
	runsWatchdogPass(now.Add(11 * time.Minute))
	got, _ = recipes.LoadMeta(m.Recipe, m.RunID)
	if got.Status != recipes.RunStatusFailed {
		t.Fatalf("после grace прогон должен быть failed: %+v", got)
	}
}

func TestFailRunClosesAndErrors(t *testing.T) {
	home := isolateHome(t)
	t.Setenv("GODPACK_HOME", home)
	r := recipes.Recipe{Name: "fr", Stages: []recipes.Stage{{Name: "s", Goal: "g"}}}
	r.Normalize()
	m, _ := recipes.Start(r, "/tmp/p", "", "", time.Now())
	err := failRun(m, "тестовая причина")
	if err == nil || !errors.Is(err, err) || !strings.Contains(err.Error(), "тестовая причина") {
		t.Fatalf("failRun должен вернуть причину: %v", err)
	}
	meta, _ := recipes.LoadMeta(m.Recipe, m.RunID)
	if meta.Status != recipes.RunStatusFailed {
		t.Fatalf("прогон не закрыт: %+v", meta)
	}
}

const itemsRecipeJSON = `{
  "name": "items",
  "title": "Items — тест",
  "stages": [
    {"name": "only", "goal": "спросить",
     "gates": [{"id": "ask", "human": true, "summary_file": "digest.md"}]}
  ]
}`

func TestRunStageGatesItemVerdicts(t *testing.T) {
	home := isolateHome(t)
	t.Setenv("GODPACK_HOME", home)
	m, r, project := startTestRun(t, home, itemsRecipeJSON)
	// дайджест и пункты
	if err := os.WriteFile(filepath.Join(project, "digest.md"),
		[]byte("# Дайджест\n1. кандидат один — обоснование\n2. кандидат два"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, "items.txt"),
		[]byte("кандидат один\nкандидат два\nкандидат три"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1) pending с пунктами. В изолированном HOME нет ни config, ни
	// listener'а — доставка кнопок не подтверждается, и это теперь явная
	// ошибка «НЕ подтверждены», а не молчаливый успех.
	err := runStageGates(m, r, true, "only", "", "items.txt")
	if err == nil || !strings.Contains(err.Error(), "НЕ подтверждены") {
		t.Fatalf("ожидался запрос решения с неподтверждённой доставкой, got %v", err)
	}
	res, _ := recipes.ReadGateResults(m.Recipe, m.RunID)
	if len(res) != 1 || len(res[0].Items) != 3 || res[0].Summary == "" {
		t.Fatalf("pending: %+v", res[0])
	}

	// 2) частичные вердикты — стадия не закрывается
	mark := func(item, verdict string) {
		if err := recipes.AppendGateResult(m.Recipe, m.RunID, recipes.GateResult{
			Gate: "ask", Stage: "only", Status: verdict, Item: item, By: "tg",
		}, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	mark("1", recipes.GatePass)
	mark("2", recipes.GateFail)
	err = runStageGates(m, r, true, "only", "", "")
	if err == nil || !strings.Contains(err.Error(), "2/3") {
		t.Fatalf("ожидалось 2/3, got %v", err)
	}

	// 3) добираем пункт — гейт закрывается аггрегатом
	mark("3", recipes.GatePass)
	if err := runStageGates(m, r, true, "only", "", ""); err != nil {
		t.Fatalf("после всех вердиктов гейт зелёный: %v", err)
	}
	res, _ = recipes.ReadGateResults(m.Recipe, m.RunID)
	last := res[len(res)-1]
	if last.Status != recipes.GatePass || last.By != "owner" ||
		!strings.Contains(last.Detail, "✅ 1") || !strings.Contains(last.Detail, "❌ 2") {
		t.Fatalf("аггрегат вердиктов: %+v", last)
	}

	// 4) run gate --item: валидация диапазона
	if err := runCtlGate([]string{"@last", "ask", "pass", "--item", "9"}); err == nil {
		t.Fatal("item вне диапазона должен падать")
	}
}

func TestRunStageGateOldBinaryFormatMeansAll(t *testing.T) {
	home := isolateHome(t)
	t.Setenv("GODPACK_HOME", home)
	m, r, project := startTestRun(t, home, itemsRecipeJSON)
	if err := os.WriteFile(filepath.Join(project, "digest.md"), []byte("d"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, "items.txt"),
		[]byte("a\nb"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := runStageGates(m, r, true, "only", "", "items.txt"); err == nil {
		t.Fatal("pending ожидался")
	}
	// старый формат (без item) — решает всё: агрегат на следующем done
	if err := runCtlGate([]string{"@last", "ask", "fail"}); err != nil {
		t.Fatal(err)
	}
	// старый бинарный fail при пунктах = все отклонены → гейт закрывается
	if err := runStageGates(m, r, true, "only", "", ""); err != nil {
		t.Fatalf("агрегат должен закрыть гейт: %v", err)
	}
	res, _ := recipes.ReadGateResults(m.Recipe, m.RunID)
	last := res[len(res)-1]
	if last.Status != recipes.GatePass || !strings.Contains(last.Detail, "❌ 1") || !strings.Contains(last.Detail, "❌ 2") {
		t.Fatalf("агрегат: %+v", last)
	}
}

// TestRunCtlStartSpawnsAndDelivers: CLI run start идёт через
// automationRecipe — спавн с протоколом, прогон с sid (пин резолвится),
// повтор без --force — ошибка, --force закрывает идущий и стартует новый.
func TestRunCtlStartSpawnsAndDelivers(t *testing.T) {
	home := isolateHome(t)
	t.Setenv("GODPACK_HOME", home)
	if err := os.WriteFile(filepath.Join(home, ".godpack.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	project := recipeTestProject(t)
	captured := stubRecipeDeps(t, nil)

	if err := runCtlStart([]string{"hygiene", "--project", project, "--sid", "worm"}); err != nil {
		t.Fatalf("runCtlStart: %v", err)
	}
	if len(*captured) != 1 {
		t.Fatalf("спавн вызван %d раз — протокол не доставлен", len(*captured))
	}
	req := (*captured)[0]
	if !strings.Contains(req.Prompt, "СЦЕНАРИЙ godpack") || !strings.Contains(req.Prompt, "godpack run stage") {
		t.Fatalf("спавн без протокола: %.200s", req.Prompt)
	}
	runs, err := recipes.ListRuns("hygiene")
	if err != nil || len(runs) != 1 {
		t.Fatalf("прогонов: %v (%d)", err, len(runs))
	}
	if runs[0].Status != recipes.RunStatusRunning || runs[0].SID != "worm" {
		t.Fatalf("meta прогона: %+v (sid пуст → пин без адреса)", runs[0])
	}

	// повтор без --force — явная ошибка, зомби-параллель не создаётся
	if err := runCtlStart([]string{"hygiene", "--project", project, "--sid", "worm"}); err == nil || !strings.Contains(err.Error(), "уже идёт") {
		t.Fatalf("повтор без --force: %v", err)
	}
	if len(*captured) != 1 {
		t.Fatalf("повтор породил второй спавн")
	}

	// --force закрывает идущий прогон и стартует новый
	if err := runCtlStart([]string{"hygiene", "--project", project, "--sid", "worm", "--force"}); err != nil {
		t.Fatalf("--force: %v", err)
	}
	runs, _ = recipes.ListRuns("hygiene")
	if len(runs) != 2 {
		t.Fatalf("после --force прогонов %d (ждали 2)", len(runs))
	}
	got := map[string]int{}
	for _, m := range runs {
		got[m.Status]++
	}
	if got[recipes.RunStatusFailed] != 1 || got[recipes.RunStatusRunning] != 1 {
		t.Fatalf("после --force статусы: %v (ждали 1 failed + 1 running)", got)
	}
}

func TestGateItemButtonsWarnsRejectRecommendations(t *testing.T) {
	pairs := [][2]string{
		{"1", "✅ Принять фикс гварда"},
		{"2", "⛔ Отклонить: правится одной строкой"},
		{"3", "⛔ Отклонить: дубликат"},
	}
	buttons := gateItemButtons("run1", "g1", pairs)
	texts := buttonTexts(buttons)
	if !slices.Contains(texts, "✅ все (вкл. ⛔2)") {
		t.Fatalf("all-pass warning missing: %v", texts)
	}
	// Без ⛔-пунктов — прежний текст.
	plain := gateItemButtons("run1", "g1", [][2]string{{"1", "✅ Принять"}})
	if !slices.Contains(buttonTexts(plain), "✅ все") {
		t.Fatalf("plain all-pass missing: %v", buttonTexts(plain))
	}
}

// buttonTexts — тексты всех кнопок клавиатуры гейта (тесты).
func buttonTexts(buttons []any) []string {
	var out []string
	for _, row := range buttons {
		r, _ := row.([]any)
		for _, b := range r {
			m, _ := b.(map[string]any)
			if t, _ := m["text"].(string); t != "" {
				out = append(out, t)
			}
		}
	}
	return out
}
