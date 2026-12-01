package webui

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	tconfig "github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/recipes"
)

// seedRuns — проект с рецептом + прогон с прогрессом и гейтами.
func seedRuns(t *testing.T) recipes.Meta {
	t.Helper()
	project := t.TempDir()
	if err := os.MkdirAll(filepath.Join(project, "recipes"), 0o700); err != nil {
		t.Fatal(err)
	}
	body := `{"name":"bw","title":"BW","stages":[
	  {"name":"scan","goal":"скан","gates":[{"id":"fmt","check":"true"}]},
	  {"name":"report","goal":"отчёт"}]}`
	if err := os.WriteFile(filepath.Join(project, "recipes", "bw.json"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	r, err := recipes.Load(project, "bw")
	if err != nil {
		t.Fatal(err)
	}
	r.Normalize()
	m, err := recipes.Start(r, project, "sess", "ds", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	for _, p := range []recipes.Progress{
		{Type: recipes.ProgressStage, Stage: "scan", Event: "start"},
		{Type: recipes.ProgressStage, Stage: "scan", Event: "done", Note: "3 находки"},
		{Type: recipes.ProgressProblem, Text: "docs drift", Severity: "warn"},
		{Type: recipes.ProgressArtifact, Path: "bookworm/report.md", Stage: "scan"},
	} {
		if err := recipes.AppendProgress(m.Recipe, m.RunID, p, now); err != nil {
			t.Fatal(err)
		}
	}
	if err := recipes.AppendGateResult(m.Recipe, m.RunID, recipes.GateResult{
		Gate: "fmt", Stage: "scan", Status: recipes.GatePass, By: "cli",
	}, now); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestRunsAPIParkResume(t *testing.T) {
	srv, ts := newTestWebUI(t)
	m := seedRuns(t)

	origPark, origResume := ParkRun, ResumeRun
	var parkedID, parkedUntil, resumedID string
	ParkRun = func(runID, until string) error {
		parkedID, parkedUntil = runID, until
		return nil
	}
	ResumeRun = func(runID string) error {
		resumedID = runID
		return nil
	}
	t.Cleanup(func() { ParkRun, ResumeRun = origPark, origResume })

	resp, body := webReq(t, ts, http.MethodPost, "/api/runs/"+m.RunID+"/park",
		`{"until":"1h"}`, srv.token, "", "application/json")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("park: %d %s", resp.StatusCode, body)
	}
	if parkedID != m.RunID || parkedUntil != "1h" {
		t.Fatalf("park seam: id=%q until=%q", parkedID, parkedUntil)
	}

	resp, body = webReq(t, ts, http.MethodPost, "/api/runs/"+m.RunID+"/resume",
		"", srv.token, "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("resume: %d %s", resp.StatusCode, body)
	}
	if resumedID != m.RunID {
		t.Fatalf("resume seam: %q", resumedID)
	}

	// без шва — 503, а не паника
	ParkRun, ResumeRun = nil, nil
	resp, body = webReq(t, ts, http.MethodPost, "/api/runs/"+m.RunID+"/park",
		`{"until":"4h"}`, srv.token, "", "application/json")
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("park без шва: %d %s", resp.StatusCode, body)
	}
}

func TestRunsAPIList(t *testing.T) {
	srv, ts := newTestWebUI(t) // изоляция HOME внутри
	_ = seedRuns(t)

	resp, body := webReq(t, ts, http.MethodGet, "/api/runs", "", srv.token, "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/runs: %d %s", resp.StatusCode, body)
	}
	var all struct {
		Runs []map[string]any `json:"runs"`
	}
	if err := json.Unmarshal(body, &all); err != nil {
		t.Fatal(err)
	}
	if len(all.Runs) != 1 {
		t.Fatalf("прогонов: %d (%s)", len(all.Runs), body)
	}
	r := all.Runs[0]
	if r["recipe"] != "bw" || r["stages_done"] != float64(1) || r["stages_total"] != float64(2) || r["problems"] != float64(1) {
		t.Fatalf("строка списка: %v", r)
	}

	// фильтр по рецепту без совпадений — пустой список
	resp, body = webReq(t, ts, http.MethodGet, "/api/runs?recipe=nope", "", srv.token, "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("filter: %d", resp.StatusCode)
	}
	if err := json.Unmarshal(body, &all); err != nil || len(all.Runs) != 0 {
		t.Fatalf("фильтр: %v %s", err, body)
	}
}

func TestRunsAPIDetail(t *testing.T) {
	srv, ts := newTestWebUI(t)
	m := seedRuns(t)
	resp, body := webReq(t, ts, http.MethodGet, "/api/runs/"+m.RunID, "", srv.token, "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET detail: %d %s", resp.StatusCode, body)
	}
	var d struct {
		Meta            recipes.Meta `json:"meta"`
		RecipeAvailable bool         `json:"recipe_available"`
		Stages          []struct {
			Name  string `json:"name"`
			State string `json:"state"`
			Gates []struct {
				ID    string `json:"id"`
				Check string `json:"check"`
			} `json:"gates"`
		} `json:"stages"`
		Gates []struct {
			Gate   string `json:"gate"`
			Status string `json:"status"`
		} `json:"gates"`
		Problems  []recipes.Progress `json:"problems"`
		Artifacts []recipes.Progress `json:"artifacts"`
		Events    []recipes.Progress `json:"events"`
	}
	if err := json.Unmarshal(body, &d); err != nil {
		t.Fatal(err)
	}
	if !d.RecipeAvailable || d.Meta.RunID != m.RunID {
		t.Fatalf("meta: %+v available=%v", d.Meta, d.RecipeAvailable)
	}
	if len(d.Stages) != 2 || d.Stages[0].Name != "scan" || d.Stages[0].State != "done" || d.Stages[1].State != "pending" {
		t.Fatalf("стадии: %+v", d.Stages)
	}
	if len(d.Stages[0].Gates) != 1 || d.Stages[0].Gates[0].ID != "fmt" {
		t.Fatalf("гейты стадии: %+v", d.Stages[0].Gates)
	}
	if len(d.Gates) != 1 || d.Gates[0].Status != recipes.GatePass {
		t.Fatalf("состояние гейтов: %+v", d.Gates)
	}
	if len(d.Problems) != 1 || d.Problems[0].Text != "docs drift" {
		t.Fatalf("проблемы: %+v", d.Problems)
	}
	if len(d.Artifacts) != 1 || d.Artifacts[0].Path != "bookworm/report.md" {
		t.Fatalf("артефакты: %+v", d.Artifacts)
	}

	// несуществующий прогон — 404
	resp, body = webReq(t, ts, http.MethodGet, "/api/runs/nope", "", srv.token, "", "")
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("404: %d %s", resp.StatusCode, body)
	}
}

func TestRecipesAPIListAndSave(t *testing.T) {
	srv, ts := newTestWebUI(t)
	// alpha — сессия newTestWebUI с путём; кладём туда рецепт
	home := os.Getenv("TGTMUX_HOME")
	alpha := filepath.Join(home, "alpha")
	if err := os.MkdirAll(filepath.Join(alpha, "recipes"), 0o700); err != nil {
		t.Fatal(err)
	}
	good := `{"name":"probe","title":"Probe","stages":[{"name":"one","goal":"g"}]}`
	if err := os.WriteFile(filepath.Join(alpha, "recipes", "probe.json"), []byte(good), 0o600); err != nil {
		t.Fatal(err)
	}

	resp, body := webReq(t, ts, http.MethodGet, "/api/recipes", "", srv.token, "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/recipes: %d %s", resp.StatusCode, body)
	}
	var list struct {
		Recipes []struct {
			Name    string `json:"name"`
			Project string `json:"project"`
			Manual  bool   `json:"manual"`
			Stages  int    `json:"stages"`
		} `json:"recipes"`
	}
	if err := json.Unmarshal(body, &list); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, rc := range list.Recipes {
		if rc.Name == "probe" && rc.Project == alpha && rc.Manual && rc.Stages == 1 {
			found = true
		}
	}
	if !found {
		t.Fatalf("рецепт probe не в списке: %+v", list.Recipes)
	}

	// PUT: сохранение нового валидного рецепта
	newBody := `{"project":"` + alpha + `","name":"fresh","content":"{\"name\":\"fresh\",\"stages\":[{\"name\":\"s\",\"goal\":\"дело\"}]}"}`
	resp, body = webReq(t, ts, http.MethodPut, "/api/recipes", newBody, srv.token, "", "application/json")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT: %d %s", resp.StatusCode, body)
	}
	if _, err := os.Stat(filepath.Join(alpha, "recipes", "fresh.json")); err != nil {
		t.Fatalf("файл не записан: %v", err)
	}

	// PUT: строгий импорт — неизвестное поле → 200 {ok:false}, файл не создан
	// (ошибки контента — не HTTP-ошибки: консоль браузера чиста)
	badBody := `{"project":"` + alpha + `","name":"badf","content":"{\"name\":\"badf\",\"wat\":1}"}`
	resp, body = webReq(t, ts, http.MethodPut, "/api/recipes", badBody, srv.token, "", "application/json")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT invalid: %d %s", resp.StatusCode, body)
	}
	var badRes struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(body, &badRes); err != nil || badRes.OK || badRes.Error == "" {
		t.Fatalf("PUT invalid ответ: %s", body)
	}
	if _, err := os.Stat(filepath.Join(alpha, "recipes", "badf.json")); !os.IsNotExist(err) {
		t.Fatal("невалидный рецепт не должен записываться")
	}

	// PUT: name в JSON не совпадает с именем файла → ok:false
	mismatch := `{"project":"` + alpha + `","name":"one","content":"{\"name\":\"other\"}"}`
	resp, body = webReq(t, ts, http.MethodPut, "/api/recipes", mismatch, srv.token, "", "application/json")
	if err := json.Unmarshal(body, &badRes); err != nil || badRes.OK {
		t.Fatalf("PUT mismatch ответ: %s", body)
	}
}

func TestRunStartEndpoint(t *testing.T) {
	srv, ts := newTestWebUI(t)
	called := ""
	RunRecipe = func(cfg *tconfig.Config, recipe, project, session, preamble string) (string, error) {
		called = recipe + "|" + session
		return "run-xyz", nil
	}
	t.Cleanup(func() { RunRecipe = nil })

	payload := `{"recipe":"bookworm","session":"alpha"}`
	resp, body := webReq(t, ts, http.MethodPost, "/api/runs", payload, srv.token, "", "application/json")
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("POST /api/runs: %d %s", resp.StatusCode, body)
	}
	var res struct {
		RunID string `json:"run_id"`
	}
	if err := json.Unmarshal(body, &res); err != nil || res.RunID != "run-xyz" {
		t.Fatalf("ответ запуска: %s", body)
	}
	if called != "bookworm|alpha" {
		t.Fatalf("шов вызван с %q", called)
	}

	// конфликт «уже идёт» — 409 с run_id
	RunRecipe = func(*tconfig.Config, string, string, string, string) (string, error) {
		return "run-live", fmt.Errorf("прогон уже идёт")
	}
	resp, body = webReq(t, ts, http.MethodPost, "/api/runs", payload, srv.token, "", "application/json")
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("conflict: %d %s", resp.StatusCode, body)
	}
}

// TestRunsAPIDelete — DELETE /api/runs/<id>: завершённый
// удаляется вместе с каталогом, running — 409, отсутствующий — 404.
func TestRunsAPIDelete(t *testing.T) {
	srv, ts := newTestWebUI(t)
	m := seedRuns(t) // seed даёт running-прогон

	// running → 409
	resp, body := webReq(t, ts, http.MethodDelete, "/api/runs/"+m.RunID, "", srv.token, "", "")
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("running: ожидал 409, получил %d %s", resp.StatusCode, body)
	}

	// завершаем и удаляем → 200, каталог исчез
	if _, err := recipes.SetStatus(m.Recipe, m.RunID, recipes.RunStatusDone, time.Now()); err != nil {
		t.Fatal(err)
	}
	resp, body = webReq(t, ts, http.MethodDelete, "/api/runs/"+m.RunID, "", srv.token, "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("done: ожидал 200, получил %d %s", resp.StatusCode, body)
	}
	if _, err := os.Stat(recipes.RunDir(m.Recipe, m.RunID)); !os.IsNotExist(err) {
		t.Fatalf("каталог прогона не удалён: %v", err)
	}

	// повторно → 404
	resp, body = webReq(t, ts, http.MethodDelete, "/api/runs/"+m.RunID, "", srv.token, "", "")
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("missing: ожидал 404, получил %d %s", resp.StatusCode, body)
	}

	// чужой id → 404
	resp, body = webReq(t, ts, http.MethodDelete, "/api/runs/19700101-000000-abcdef", "", srv.token, "", "")
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("alien: ожидал 404, получил %d %s", resp.StatusCode, body)
	}
}
