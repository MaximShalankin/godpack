// Package waves — Go-движок аддона «Волны контекста»:
// разложение контекста Claude-сессии по слоям (system/tools, инструкции,
// диалог, thinking, tool_use/tool_result) на основе транскрипта.
//
//	GET /addons/waves/api/waves?session=…&file=… волны + транскрипты
//	GET /addons/waves/api/wave?session=…&i=… разложение волны
//	GET /addons/waves/api/fleet агрегат всех сессий
//
// : UI-панель вынесена в дисковый аддон
// (~/.godpack-addons/waves, репо-заготовка godpack-addon-waves) — ядро не
// регистрирует манифест и не отдаёт panel.js; транскрипты (~/.claude) —
// привилегированная зона, поэтому движок анализа остаётся встроенным, а
// панель получает данные только через API ниже (api.get + токен).
//
// Сумма каждой волны — точная (usage из транскрипта); разбивка по слоям
// оценивается по объёму и масштабируется к этой сумме (см. analyze.go).
// Данные читаются из ~/.claude/projects/<enc>/*.jsonl через
// harness/claudecode; контейнерные сессии и не-claudecode harness в v1
// не поддерживаются.
package waves

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/MaximShalankin/godpack/internal/addons"
	tconfig "github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/harness/claudecode"
)

// ID — ключ аддона в конфиге (addons.waves.enabled) и имя дискового
// аддона панели: webui отдаёт статику с диска раньше обработчика ядра
// (гибрид), поэтому id обязаны совпадать.
const ID = "waves"

// CurrentConfig — снапшот конфига listener'а (реестр сессий → пути).
// Шов на main, вайринг — cmd/godpack/webui_shim.go. Без него аддон
// отвечает 503, ядро не затрагивается.
var CurrentConfig func() *tconfig.Config

func init() {
	// Только Go-API движка: манифест (панели/гранты) объявляет дисковый
	// аддон godpack-addon-waves.
	addons.RegisterHandler(ID, http.HandlerFunc(serve))
}

func serve(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/api/waves":
		handleWaves(w, r)
	case "/api/wave":
		handleWave(w, r)
	case "/api/fleet":
		handleFleet(w, r)
	default:
		http.NotFound(w, r)
	}
}

// --- HTTP API ----------------------------------------------------------

type transcriptView struct {
	File  string    `json:"file"`
	Mtime time.Time `json:"mtime"`
	Size  int64     `json:"size"`
}

type wavesResponse struct {
	Session      string           `json:"session"`
	SID          string           `json:"sid,omitempty"`
	File         string           `json:"file"`
	Model        string           `json:"model,omitempty"`
	Backend      string           `json:"backend,omitempty"`
	ContextLimit int64            `json:"context_limit,omitempty"`
	Layers       []Layer          `json:"layers"`
	Waves        []Wave           `json:"waves"`
	Totals       map[string]int64 `json:"totals"`
	TotalTokens  int64            `json:"total_tokens"`
	WaveCount    int              `json:"wave_count"`
	Offset       int              `json:"offset,omitempty"`
	Truncated    bool             `json:"truncated,omitempty"`
	Transcripts  []transcriptView `json:"transcripts,omitempty"`
	Notes        []string         `json:"notes,omitempty"`
	Lines        int              `json:"lines,omitempty"`
	Updated      time.Time        `json:"updated"`
}

type waveResponse struct {
	Session    string           `json:"session"`
	File       string           `json:"file"`
	Backend    string           `json:"backend,omitempty"`
	Limit      int64            `json:"context_limit,omitempty"`
	Index      int              `json:"i"`
	TS         time.Time        `json:"ts,omitempty"`
	Total      int64            `json:"total"`
	Layers     map[string]int64 `json:"layers"`
	Items      []Item           `json:"items"`
	Shown      int              `json:"shown"`
	TotalItems int              `json:"total_items"`
}

type apiError struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, code, msg string) {
	var e apiError
	e.Error.Code = code
	e.Error.Message = msg
	writeJSON(w, status, e)
}

func handleWaves(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if !addons.Authorized(w, r) {
		return
	}
	session := strings.TrimSpace(r.URL.Query().Get("session"))
	if session == "" {
		writeErr(w, http.StatusBadRequest, "session", "не указана сессия")
		return
	}
	info, path, list, err := resolveTranscript(session, r.URL.Query().Get("file"))
	if err != nil {
		writeErr(w, errStatus(err), errCode(err), err.Error())
		return
	}
	a, err := CachedAnalysis(path)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "analyze", err.Error())
		return
	}
	fi, _ := os.Stat(path)

	limit := queryInt(r, "limit", 600, 1, 4000)
	all := a.Waves
	offset := 0
	if len(all) > limit {
		offset = len(all) - limit
		all = all[offset:]
	}
	totals := map[string]int64{}
	for _, wv := range a.Waves {
		for k, v := range wv.Layers {
			totals[k] += v
		}
	}
	updated := time.Now()
	if fi != nil {
		updated = fi.ModTime()
	}
	cfg := configSnapshot()
	resp := wavesResponse{
		Session: session, SID: a.SID, File: a.File, Model: a.Model,
		Backend: backendOf(cfg, info), ContextLimit: contextLimit(cfg, info),
		Layers: Layers(), Waves: all, Totals: totals,
		TotalTokens: a.TotalTokens, WaveCount: len(a.Waves),
		Offset: offset, Truncated: offset > 0,
		Transcripts: list, Notes: a.Notes, Lines: a.LineCount,
		Updated: updated,
	}
	writeJSON(w, http.StatusOK, resp)
}

func handleWave(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if !addons.Authorized(w, r) {
		return
	}
	session := strings.TrimSpace(r.URL.Query().Get("session"))
	index, err := strconv.Atoi(r.URL.Query().Get("i"))
	if session == "" || err != nil || index < 0 {
		writeErr(w, http.StatusBadRequest, "index", "нужны session и неотрицательный i")
		return
	}
	info, path, _, err := resolveTranscript(session, r.URL.Query().Get("file"))
	if err != nil {
		writeErr(w, errStatus(err), errCode(err), err.Error())
		return
	}
	a, err := CachedAnalysis(path)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "analyze", err.Error())
		return
	}
	wv, items, ok := a.Detail(index)
	if !ok {
		writeErr(w, http.StatusNotFound, "index", "волна не найдена")
		return
	}
	limit := queryInt(r, "limit", 1200, 1, 5000)
	shown := items
	if len(shown) > limit {
		shown = shown[:limit]
	}
	cfg := configSnapshot()
	resp := waveResponse{
		Session: session, File: a.File, Index: wv.Index, TS: wv.TS,
		Backend: backendOf(cfg, info), Limit: contextLimit(cfg, info),
		Total: wv.Total, Layers: wv.Layers, Items: shown,
		Shown: len(shown), TotalItems: len(items),
	}
	writeJSON(w, http.StatusOK, resp)
}

func configSnapshot() *tconfig.Config {
	if CurrentConfig == nil {
		return nil
	}
	return CurrentConfig()
}

// backendOf — бэкенд сессии (для лимита и подписи в UI).
func backendOf(cfg *tconfig.Config, info *tconfig.SessionInfo) string {
	if info != nil && info.Backend != "" {
		return info.Backend
	}
	if cfg != nil {
		return cfg.DefaultBackend
	}
	return ""
}

// contextLimit — CLAUDE_CODE_MAX_CONTEXT_TOKENS бэкенда сессии
// (0 = лимит неизвестен/не задан).
func contextLimit(cfg *tconfig.Config, info *tconfig.SessionInfo) int64 {
	if cfg == nil {
		return 0
	}
	raw := strings.TrimSpace(cfg.Backends[backendOf(cfg, info)]["CLAUDE_CODE_MAX_CONTEXT_TOKENS"])
	if raw == "" {
		return 0
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n <= 0 {
		return 0
	}
	return n
}

func queryInt(r *http.Request, key string, def, min, max int) int {
	v := strings.TrimSpace(r.URL.Query().Get(key))
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return def
	}
	if n < min {
		return min
	}
	if n > max {
		return max
	}
	return n
}

// --- резолв сессии/транскрипта ----------------------------------------

var errNoConfig = &apiErr{code: "config", msg: "config store не подключён", status: http.StatusServiceUnavailable}

type apiErr struct {
	code   string
	msg    string
	status int
}

func (e *apiErr) Error() string { return e.msg }

func errStatus(err error) int {
	if ae, ok := err.(*apiErr); ok && ae.status != 0 {
		return ae.status
	}
	return http.StatusBadRequest
}

func errCode(err error) string {
	if ae, ok := err.(*apiErr); ok {
		return ae.code
	}
	return "error"
}

func resolveTranscript(session, file string) (*tconfig.SessionInfo, string, []transcriptView, error) {
	cfg := CurrentConfig
	var c *tconfig.Config
	if cfg != nil {
		c = cfg()
	}
	if c == nil {
		return nil, "", nil, errNoConfig
	}
	_, info, err := findSession(c, session)
	if err != nil {
		return nil, "", nil, err
	}
	if info.Path == "" {
		return nil, "", nil, &apiErr{code: "path", msg: "у сессии нет пути проекта", status: http.StatusBadRequest}
	}
	if info.ContainerEnabled() {
		return nil, "", nil, &apiErr{code: "container", status: http.StatusBadRequest,
			msg: "контейнерные сессии пока не поддерживаются (транскрипт внутри контейнера)"}
	}
	if h := info.Harness; h != "" && h != "claudecode" {
		return nil, "", nil, &apiErr{code: "harness", status: http.StatusBadRequest,
			msg: "harness " + h + " не ведёт Claude-транскрипт"}
	}
	dir := claudecode.TranscriptDir(info.Path)
	list := listTranscripts(dir)
	if len(list) == 0 {
		return nil, "", nil, &apiErr{code: "transcript", status: http.StatusNotFound,
			msg: "транскрипты Claude не найдены для " + info.Path}
	}
	chosen := ""
	if file != "" {
		base := filepath.Base(file)
		if base != file || !strings.HasSuffix(base, ".jsonl") || strings.Contains(base, "..") {
			return nil, "", nil, &apiErr{code: "file", msg: "неверное имя транскрипта", status: http.StatusBadRequest}
		}
		p := filepath.Join(dir, base)
		if filepath.Dir(p) != filepath.Clean(dir) {
			return nil, "", nil, &apiErr{code: "file", msg: "неверное имя транскрипта", status: http.StatusBadRequest}
		}
		if _, err := os.Stat(p); err != nil {
			return nil, "", nil, &apiErr{code: "file", msg: "транскрипт не найден: " + base, status: http.StatusNotFound}
		}
		chosen = p
	}
	if chosen == "" && info.ClaudeSessionID != "" {
		p := filepath.Join(dir, info.ClaudeSessionID+".jsonl")
		if _, err := os.Stat(p); err == nil {
			chosen = p
		}
	}
	if chosen == "" && len(list) > 0 {
		chosen = filepath.Join(dir, list[0].File)
	}
	return info, chosen, list, nil
}

func findSession(cfg *tconfig.Config, key string) (string, *tconfig.SessionInfo, error) {
	if info, ok := cfg.Sessions[key]; ok && info != nil {
		return key, info, nil
	}
	// Детерминированный матч по короткому имени: map-порядок не должен
	// решать, какой из нескольких полных путей выбрать.
	names := make([]string, 0, len(cfg.Sessions))
	for name := range cfg.Sessions {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		info := cfg.Sessions[name]
		if info == nil {
			continue
		}
		if filepath.Base(name) == key {
			return name, info, nil
		}
	}
	return "", nil, &apiErr{code: "session", msg: "сессия не найдена: " + key, status: http.StatusNotFound}
}

func listTranscripts(dir string) []transcriptView {
	if dir == "" {
		return nil
	}
	matches, err := filepath.Glob(filepath.Join(dir, "*.jsonl"))
	if err != nil {
		return nil
	}
	out := make([]transcriptView, 0, len(matches))
	for _, p := range matches {
		fi, err := os.Stat(p)
		if err != nil || fi.IsDir() {
			continue
		}
		out = append(out, transcriptView{
			File: filepath.Base(p), Mtime: fi.ModTime(), Size: fi.Size(),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Mtime.After(out[j].Mtime) })
	if len(out) > 50 {
		out = out[:50]
	}
	return out
}
