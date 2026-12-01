// runs_api.go — read-only ручки прогонов сценариев:
// список и деталь прогона для панели «Автоматизация и сценарии».
// Данные — internal/recipes (~/.godpack-runs); живое обновление — пин
// in.run.event (SSE /api/pins/stream), панель по событию перечитывает
// детали. Хендлеры не пишут ничего — «наблюдаемость = пины».
package webui

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/MaximShalankin/godpack/internal/recipes"
)

// webRunGateDef — гейт стадии как в рецепте.
type webRunGateDef struct {
	ID     string `json:"id"`
	Human  bool   `json:"human,omitempty"`
	Check  string `json:"check,omitempty"`
	OnFail string `json:"on_fail,omitempty"`
}

// webRunStage — стадия с текущим состоянием.
type webRunStage struct {
	Name      string          `json:"name"`
	Goal      string          `json:"goal,omitempty"`
	Artifacts []string        `json:"artifacts,omitempty"`
	Gates     []webRunGateDef `json:"gates,omitempty"`
	State     string          `json:"state"` // pending|active|done|skipped
}

// webRunGateState — эпилог гейта (серия с последнего pass).
type webRunGateState struct {
	Gate    string    `json:"gate"`
	Stage   string    `json:"stage,omitempty"`
	Status  string    `json:"status"` // pass|fail|pending
	Attempt int       `json:"attempt"`
	Detail  string    `json:"detail,omitempty"`
	Summary string    `json:"summary,omitempty"` // human-pending: дайджест (С2)
	By      string    `json:"by,omitempty"`
	At      time.Time `json:"at"`
}

// webRunListItem — строка списка прогонов.
type webRunListItem struct {
	recipes.Meta
	StagesDone  int `json:"stages_done"`
	StagesTotal int `json:"stages_total"`
	Problems    int `json:"problems"`
}

// webRunDetail — полная карточка прогона.
type webRunDetail struct {
	Meta            recipes.Meta       `json:"meta"`
	RecipeAvailable bool               `json:"recipe_available"`
	Stages          []webRunStage      `json:"stages"`
	Gates           []webRunGateState  `json:"gates"`
	Events          []recipes.Progress `json:"events"`
	Problems        []recipes.Progress `json:"problems,omitempty"`
	Artifacts       []recipes.Progress `json:"artifacts,omitempty"`
}

func (s *webUIServer) registerRunsRoutes(r webuiRouter) {
	r.Route("/api/runs", s.handleRuns)
	r.Route("/api/runs/", s.handleRunDetail)
	r.Route("/api/recipes", s.handleRecipes)
}

// handleRuns — GET /api/runs: список; POST /api/runs: «Прогнать сейчас»
// (шов RunRecipe).
func (s *webUIServer) handleRuns(w http.ResponseWriter, r *http.Request) {
	if !s.authorize(w, r) {
		return
	}
	switch r.Method {
	case http.MethodGet:
	case http.MethodPost:
		s.handleRunStart(w, r)
		return
	default:
		s.methodNotAllowed(w, "GET, POST")
		return
	}
	limit := 50
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 500 {
			limit = n
		}
	}
	runs, err := recipes.ListRuns(r.URL.Query().Get("recipe"))
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "runs", err.Error())
		return
	}
	out := make([]webRunListItem, 0, len(runs))
	for _, m := range runs {
		if len(out) >= limit {
			break
		}
		it := webRunListItem{Meta: m}
		if rec, ok := loadRecipeForRun(m); ok {
			it.StagesTotal = len(rec.Stages)
		}
		prog, _ := recipes.ReadProgress(m.Recipe, m.RunID)
		for _, st := range recipes.StageStates(prog) {
			if st == "done" || st == "skipped" {
				it.StagesDone++
			}
		}
		for _, p := range prog {
			if p.Type == recipes.ProgressProblem {
				it.Problems++
			}
		}
		out = append(out, it)
	}
	writeJSON(w, http.StatusOK, map[string]any{"runs": out})
}

// handleRunDelete — DELETE /api/runs/<run-id>: сервер
// удаляет run-каталог; живой прогон — 409, отсутствующий — 404.
func (s *webUIServer) handleRunDelete(w http.ResponseWriter, r *http.Request, runID string) {
	if err := recipes.DeleteRun(runID); err != nil {
		if errors.Is(err, recipes.ErrRunRunning) {
			writeAPIError(w, http.StatusConflict, "runs", err.Error())
			return
		}
		if errors.Is(err, os.ErrNotExist) {
			writeAPIError(w, http.StatusNotFound, "runs", "прогон не найден: "+runID)
			return
		}
		writeAPIError(w, http.StatusInternalServerError, "runs", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "run_id": runID, "deleted": true})
}

// handleRunStart — «Прогнать сейчас»: шов RunRecipe (main).
func (s *webUIServer) handleRunStart(w http.ResponseWriter, r *http.Request) {
	if RunRecipe == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "runs", "RunRecipe-шов не подключён")
		return
	}
	var req struct {
		Recipe   string `json:"recipe"`
		Project  string `json:"project"`
		Session  string `json:"session"`
		Preamble string `json:"preamble"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
		writeAPIError(w, http.StatusBadRequest, "runs", "плохой JSON: "+err.Error())
		return
	}
	if strings.TrimSpace(req.Recipe) == "" {
		writeAPIError(w, http.StatusBadRequest, "runs", "recipe обязателен")
		return
	}
	cfg, err := s.config(true)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "runs", err.Error())
		return
	}
	runID, err := RunRecipe(cfg, req.Recipe, req.Project, req.Session, req.Preamble)
	if err != nil {
		if runID != "" { // «уже идёт» — не ошибка запуска, а состояние
			writeJSON(w, http.StatusConflict, map[string]any{"run_id": runID, "error": err.Error()})
			return
		}
		writeAPIError(w, http.StatusInternalServerError, "runs", err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"run_id": runID})
}

// webRecipeCard — строка списка рецептов (GET /api/recipes). Content —
// исходный JSON файла (панель кормит им редактор).
type webRecipeCard struct {
	Name    string `json:"name"`
	Title   string `json:"title,omitempty"`
	Project string `json:"project"`
	Session string `json:"session,omitempty"`
	Backend string `json:"backend,omitempty"`
	Stages  int    `json:"stages"`
	Manual  bool   `json:"manual"`  // trigger.type=manual
	Content string `json:"content"` // сырой JSON (для редактора)
}

// handleRecipes — GET: рецепты всех проектов сессий; PUT: сохранение
// JSON-редактора с серверной валидацией.
func (s *webUIServer) handleRecipes(w http.ResponseWriter, r *http.Request) {
	if !s.authorize(w, r) {
		return
	}
	switch r.Method {
	case http.MethodGet:
		s.handleRecipesList(w, r)
	case http.MethodPut:
		s.handleRecipeSave(w, r)
	default:
		s.methodNotAllowed(w, "GET, PUT")
	}
}

func (s *webUIServer) handleRecipesList(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.config(false)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "recipes", err.Error())
		return
	}
	seen := map[string]bool{}
	out := []webRecipeCard{}
	for sess, info := range cfg.Sessions {
		if info == nil || info.Path == "" {
			continue
		}
		entries, err := os.ReadDir(filepath.Join(info.Path, "recipes"))
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
				continue
			}
			name := strings.TrimSuffix(e.Name(), ".json")
			key := info.Path + "/" + name
			if seen[key] {
				continue
			}
			seen[key] = true
			rec, err := recipes.Load(info.Path, name)
			if err != nil {
				continue // битый рецепт в списке не показываем
			}
			raw, err := os.ReadFile(filepath.Join(info.Path, "recipes", e.Name()))
			if err != nil {
				continue
			}
			out = append(out, webRecipeCard{
				Name: rec.Name, Title: rec.Title, Project: info.Path,
				Session: firstNonEmpty(rec.Run.Session, sess),
				Backend: rec.Run.Backend, Stages: len(rec.Stages),
				Manual:  rec.Trigger.Type == "" || rec.Trigger.Type == "manual",
				Content: string(raw),
			})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"recipes": out})
}

// handleRecipeSave — PUT /api/recipes {project, name, content}:
// строгая валидация (Parse) → атомарная запись <project>/recipes/<name>.json.
func (s *webUIServer) handleRecipeSave(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Project string `json:"project"`
		Name    string `json:"name"`
		Content string `json:"content"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<18)).Decode(&req); err != nil {
		writeAPIError(w, http.StatusBadRequest, "recipes", "плохой JSON: "+err.Error())
		return
	}
	if strings.TrimSpace(req.Name) == "" || strings.TrimSpace(req.Project) == "" {
		writeAPIError(w, http.StatusBadRequest, "recipes", "нужны project и name")
		return
	}
	rec, err := recipes.Parse(req.Name, []byte(req.Content))
	if err != nil {
		// ошибки валидации контента — 200 {ok:false}: редактор показывает
		// их в статусе; браузерный console не должен краснеть от
		// штатного пользовательского пути (journey-гейт «JS-ошибок 0»).
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	if rec.Name != req.Name {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false,
			"error": fmt.Sprintf("name в JSON (%s) не совпадает с именем файла (%s)", rec.Name, req.Name)})
		return
	}
	rec.Normalize()
	warnings := rec.Validate()

	dir := filepath.Join(req.Project, "recipes")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		writeAPIError(w, http.StatusInternalServerError, "recipes", err.Error())
		return
	}
	final := filepath.Join(dir, req.Name+".json")
	tmp := final + ".tmp"
	if err := os.WriteFile(tmp, []byte(req.Content), 0o600); err != nil {
		writeAPIError(w, http.StatusInternalServerError, "recipes", err.Error())
		return
	}
	if err := os.Rename(tmp, final); err != nil {
		writeAPIError(w, http.StatusInternalServerError, "recipes", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "warnings": warnings})
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func (s *webUIServer) handleRunDetail(w http.ResponseWriter, r *http.Request) {
	if !s.authorize(w, r) {
		return
	}
	// /api/runs/<run-id> — GET; /api/runs/<run-id>/park|resume — POST
	//.
	path := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/runs/"), "/")
	parts := strings.Split(path, "/")
	runID, action := parts[0], ""
	if len(parts) > 1 {
		action = parts[1]
	}
	if runID == "" {
		writeAPIError(w, http.StatusBadRequest, "runs", "пустой run-id")
		return
	}
	if action != "" {
		s.handleRunAction(w, r, runID, action)
		return
	}
	if r.Method == http.MethodDelete {
		//: удаление завершённого прогона (running → 409).
		s.handleRunDelete(w, r, runID)
		return
	}
	if r.Method != http.MethodGet {
		s.methodNotAllowed(w, "GET, DELETE")
		return
	}
	runs, err := recipes.ListRuns("")
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "runs", err.Error())
		return
	}
	var m *recipes.Meta
	for i := range runs {
		if runs[i].RunID == runID {
			m = &runs[i]
			break
		}
	}
	if m == nil {
		writeAPIError(w, http.StatusNotFound, "runs", "прогон не найден: "+runID)
		return
	}

	d := webRunDetail{Meta: *m}
	rec, recOK := loadRecipeForRun(*m)
	d.RecipeAvailable = recOK
	if recOK {
		prog, _ := recipes.ReadProgress(m.Recipe, m.RunID)
		states := recipes.StageStates(prog)
		for _, st := range rec.Stages {
			ws := webRunStage{
				Name: st.Name, Goal: st.Goal, Artifacts: st.Artifacts,
				State: states[st.Name],
			}
			if ws.State == "" {
				ws.State = "pending"
			}
			for _, g := range st.Gates {
				ws.Gates = append(ws.Gates, webRunGateDef{
					ID: g.ID, Human: g.Human, Check: g.Check, OnFail: g.OnFail,
				})
			}
			d.Stages = append(d.Stages, ws)
		}
	}

	results, _ := recipes.ReadGateResults(m.Recipe, m.RunID)
	eps := recipes.GateEpisodes(results)
	seen := map[string]bool{}
	for i := range results { // последние статусы всех встретившихся гейтов
		gr := results[i]
		if seen[gr.Gate] {
			continue
		}
		seen[gr.Gate] = true
		ws := webRunGateState{
			Gate: gr.Gate, Stage: gr.Stage, Status: gr.Status,
			Detail: gr.Detail, Summary: gr.Summary, By: gr.By, At: gr.TS,
		}
		if ep := eps[gr.Gate]; ep != nil {
			ws.Attempt = ep.Attempt
			if ep.Last != nil {
				ws.Stage, ws.Status, ws.Detail, ws.By, ws.At = ep.Last.Stage, ep.Last.Status, ep.Last.Detail, ep.Last.By, ep.Last.TS
				if ep.Last.Summary != "" {
					ws.Summary = ep.Last.Summary
				}
			}
		}
		// новейшие сверху
		d.Gates = append([]webRunGateState{ws}, d.Gates...)
	}

	prog, _ := recipes.ReadProgress(m.Recipe, m.RunID)
	const tail = 200
	if len(prog) > tail {
		prog = prog[len(prog)-tail:]
	}
	d.Events = prog
	for _, p := range prog {
		switch p.Type {
		case recipes.ProgressProblem:
			d.Problems = append(d.Problems, p)
		case recipes.ProgressArtifact:
			d.Artifacts = append(d.Artifacts, p)
		}
	}
	writeJSON(w, http.StatusOK, d)
}

// handleRunAction — POST /api/runs/<id>/park|resume.
func (s *webUIServer) handleRunAction(w http.ResponseWriter, r *http.Request, runID, action string) {
	if r.Method != http.MethodPost {
		s.methodNotAllowed(w, "POST")
		return
	}
	switch action {
	case "park":
		if ParkRun == nil {
			writeAPIError(w, http.StatusServiceUnavailable, "runs", "ParkRun-шов не подключён")
			return
		}
		var req struct {
			Until string `json:"until"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<14)).Decode(&req); err != nil {
			writeAPIError(w, http.StatusBadRequest, "runs", "плохой JSON: "+err.Error())
			return
		}
		if strings.TrimSpace(req.Until) == "" {
			req.Until = "4h"
		}
		if err := ParkRun(runID, req.Until); err != nil {
			writeAPIError(w, http.StatusConflict, "runs", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "run_id": runID, "parked": true})
	case "resume":
		if ResumeRun == nil {
			writeAPIError(w, http.StatusServiceUnavailable, "runs", "ResumeRun-шов не подключён")
			return
		}
		if err := ResumeRun(runID); err != nil {
			writeAPIError(w, http.StatusConflict, "runs", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "run_id": runID, "resumed": true})
	default:
		writeAPIError(w, http.StatusNotFound, "runs", "неизвестное действие: "+action)
	}
}

// loadRecipeForRun — рецепт прогона (read-only); пропал — не ошибка,
// панель покажет сырые события (recipe_available=false).
func loadRecipeForRun(m recipes.Meta) (recipes.Recipe, bool) {
	r, err := recipes.Load(m.Project, m.Recipe)
	if err != nil {
		return recipes.Recipe{}, false
	}
	r.Normalize()
	return r, true
}
