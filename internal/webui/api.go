package webui

// JSON API локального web UI. Р4.1: ручки API регистрируются
// здесь же (registerAPIRoutes) — фича приносит свой маршрут сама.

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/MaximShalankin/godpack/internal/actions"
	"github.com/MaximShalankin/godpack/internal/addons"
	"github.com/MaximShalankin/godpack/internal/automation"
	tconfig "github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/eventlog"
	hooks "github.com/MaximShalankin/godpack/internal/harness/claudecode/hooks"
	"github.com/MaximShalankin/godpack/internal/interp"
	"github.com/MaximShalankin/godpack/internal/paths"
	"github.com/MaximShalankin/godpack/internal/sessionview"
	"github.com/MaximShalankin/godpack/internal/statusfeed"
	"github.com/MaximShalankin/godpack/internal/telegram"
)

// errUnknownBackend — сигнал валидации внутри updateConfig; наружу
// маппится в 400 unknown_backend.
var errUnknownBackend = errors.New("unknown backend")

type webFeed struct {
	Status   string `json:"status"`
	AgeS     int    `json:"age_s"`
	Reason   string `json:"reason,omitempty"`
	Sessions int    `json:"sessions"`
}

// webSession — форма rich-строки /api/sessions; билдер общий с пином
// in.sessions.snapshot (internal/sessionview).
type webSession = sessionview.View

type webSessionsResponse struct {
	Sessions       []webSession `json:"sessions"`
	Feed           webFeed      `json:"feed"`
	Now            time.Time    `json:"now"`
	Backends       []string     `json:"backends,omitempty"`
	DefaultBackend string       `json:"default_backend,omitempty"`
	// BackendModels — дерево «провайдер → alias'ы» для
	// группировки выбора бэкенда в формах спавна/расписания.
	BackendModels map[string][]string `json:"backend_models,omitempty"`
}

type webQuestion struct {
	Index       int              `json:"index"`
	Total       int              `json:"total,omitempty"`
	Header      string           `json:"header,omitempty"`
	Text        string           `json:"text"`
	MultiSelect bool             `json:"multi_select"`
	Options     []webQuestionOpt `json:"options,omitempty"`
}

type webQuestionOpt struct {
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
}

type webDetailResponse struct {
	Session webSession   `json:"session"`
	Feed    webFeed      `json:"feed"`
	Pending *webQuestion `json:"pending,omitempty"`
	// Permissions — ожидающие разрешения (gated).
	Permissions []webPermission `json:"permissions,omitempty"`
}

type webPermission struct {
	ID        string    `json:"id"`
	Tool      string    `json:"tool"`
	Summary   string    `json:"summary,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	AgeS      int       `json:"age_s"`
	Stale     bool      `json:"stale,omitempty"`
}

type webEventsResponse struct {
	Session string           `json:"session"`
	Events  []eventlog.Event `json:"events"`
	Skipped int              `json:"skipped,omitempty"`
	Gap     bool             `json:"gap,omitempty"`
	More    bool             `json:"more,omitempty"`
	LastSeq int64            `json:"last_seq"`
}

func feedInfo(res statusfeed.ReadResult) webFeed {
	f := webFeed{
		Status: res.Status.String(),
		AgeS:   int(res.Age.Seconds()),
		Reason: res.Reason,
	}
	if res.Snapshot != nil {
		f.Sessions = len(res.Snapshot.Sessions)
	}
	return f
}

// registerAPIRoutes — веб-шов Р4.1: все /api-ручки рядом со своими
// хендлерами. Новая фича добавляет свою строку Route здесь (или в своём
// файле со своим register*Routes).
func (s *webUIServer) registerAPIRoutes(r webuiRouter) {
	r.Route("/api/sessions", s.handleSessions)
	r.Route("/api/sessions/", s.handleSessionRoute)
	r.Route("/api/jobs/", s.handleJob)
	r.Route("/api/actions/", s.handleGlobalAction)
	r.Route("/api/settings", s.handleSettings)
	r.Route("/api/addons", s.handleAddons)
	r.Route("/api/addons/", s.handleAddonToggle)
	r.Route("/api/schedule", s.handleScheduleAPI)
	r.Route("/api/notifications", s.handleNotificationsAPI)
	r.Route("/api/automations/schema", s.handleAutomationSchemaAPI)
	r.Route("/api/usage", s.handleUsageAPI)
	r.Route("/api/feed", s.handleFeed)
	r.Route("/api/instances", s.handleInstances)
	s.registerRunsRoutes(r) //: прогоны сценариев
}

func (s *webUIServer) handleSessions(w http.ResponseWriter, r *http.Request) {
	if !s.authorize(w, r) {
		return
	}
	if r.Method != http.MethodGet {
		s.methodNotAllowed(w, "GET")
		return
	}
	cfg, err := s.config(false)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "config", err.Error())
		return
	}
	now := time.Now()
	feedRes := statusfeed.ReadSnapshot(statusFeedPath(), now)
	byID := map[string]statusfeed.SessionStatus{}
	if feedRes.Snapshot != nil {
		for _, ss := range feedRes.Snapshot.Sessions {
			byID[ss.SessionID] = ss
		}
		// Новая сессия из Telegram /new появляется в фиде раньше, чем в
		// 2-минутном кэше конфига. Перечитываем конфиг только при НОВОМ
		// mismatch, чтобы удалённая из конфига сессия не спамила loadConfig.
		missing := ""
		for _, ss := range feedRes.Snapshot.Sessions {
			if _, ok := cfg.Sessions[ss.SessionID]; !ok {
				missing = ss.SessionID
				break
			}
		}
		s.stateMu.Lock()
		changed := missing != "" && missing != s.lastMissing
		s.lastMissing = missing
		s.stateMu.Unlock()
		if changed {
			if freshCfg, err := s.config(true); err == nil {
				cfg = freshCfg
			}
		}
	}

	out := make([]webSession, 0, len(cfg.Sessions))
	for name, info := range cfg.Sessions {
		ss, has := byID[name]
		warm := has && sessionview.WarmState(ss.State)
		out = append(out, s.buildWebSession(cfg, name, info, ss, has, now, warm))
	}
	sort.SliceStable(out, func(i, j int) bool {
		ri, rj := out[i].State.Rank(), out[j].State.Rank()
		if ri != rj {
			return ri < rj
		}
		ti, tj := out[i].LastEventAt, out[j].LastEventAt
		if ti != nil && tj == nil {
			return true
		}
		if ti == nil && tj != nil {
			return false
		}
		if ti != nil && tj != nil && !ti.Equal(*tj) {
			return ti.After(*tj)
		}
		return out[i].Name < out[j].Name
	})
	backends := tconfig.BackendModelFlatten(cfg)
	models := make(map[string][]string, len(cfg.Backends))
	for name := range cfg.Backends {
		if aliases := tconfig.BackendModelAliases(cfg, name); len(aliases) > 0 {
			models[name] = aliases
		}
	}
	writeJSON(w, http.StatusOK, webSessionsResponse{
		Sessions:       out,
		Feed:           feedInfo(feedRes),
		Now:            now,
		Backends:       backends,
		DefaultBackend: cfg.DefaultBackend,
		BackendModels:  models,
	})
}

func (s *webUIServer) buildWebSession(cfg *tconfig.Config, name string, info *tconfig.SessionInfo, ss statusfeed.SessionStatus, has bool, now time.Time, warmMetrics bool) webSession {
	return sessionview.Build(cfg, name, info, ss, has, now, warmMetrics, s.views.For(name))
}

func (s *webUIServer) handleSessionRoute(w http.ResponseWriter, r *http.Request) {
	if !s.authorize(w, r) {
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/api/sessions/")
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	if len(parts) == 0 || parts[0] == "" {
		http.NotFound(w, r)
		return
	}
	sid := parts[0]
	action := ""
	if len(parts) > 1 {
		action = parts[1]
	}
	switch action {
	case "":
		s.handleSessionDetail(w, r, sid)
	case "events":
		s.handleSessionEvents(w, r, sid)
	case "send":
		s.handleSessionSend(w, r, sid)
	case "stop":
		s.handleSessionStop(w, r, sid)
	case "actions":
		if len(parts) < 3 || parts[2] == "" {
			http.NotFound(w, r)
			return
		}
		s.handleSessionAction(w, r, sid, parts[2])
	case "answer":
		s.handleQuestionAnswer(w, r, sid)
	case "upload":
		s.handleSessionUpload(w, r, sid)
	case "attachments":
		s.handleSessionAttachments(w, r, sid)
	case "file":
		s.handleSessionFile(w, r, sid)
	default:
		http.NotFound(w, r)
	}
}

func (s *webUIServer) handleSessionDetail(w http.ResponseWriter, r *http.Request, sid string) {
	if r.Method != http.MethodGet {
		s.methodNotAllowed(w, "GET")
		return
	}
	cfg, err := s.config(false)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "config", err.Error())
		return
	}
	name, info := findSessionBySID(cfg, sid)
	if name == "" {
		writeAPIError(w, http.StatusNotFound, "not_found", "session not found")
		return
	}
	now := time.Now()
	feedRes := statusfeed.ReadSnapshot(statusFeedPath(), now)
	var ss statusfeed.SessionStatus
	has := false
	if feedRes.Snapshot != nil {
		for _, item := range feedRes.Snapshot.Sessions {
			if item.SessionID == name {
				ss, has = item, true
				break
			}
		}
	}
	writeJSON(w, http.StatusOK, webDetailResponse{
		Session:     s.buildWebSession(cfg, name, info, ss, has, now, true),
		Feed:        feedInfo(feedRes),
		Pending:     s.pendingQuestion(name),
		Permissions: pendingPermissionsView(name, now),
	})
}

func (s *webUIServer) handleSessionEvents(w http.ResponseWriter, r *http.Request, sid string) {
	if r.Method != http.MethodGet {
		s.methodNotAllowed(w, "GET")
		return
	}
	cfg, err := s.config(false)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "config", err.Error())
		return
	}
	name, info := findSessionBySID(cfg, sid)
	if name == "" {
		writeAPIError(w, http.StatusNotFound, "not_found", "session not found")
		return
	}
	afterSeq, err := parseIntQuery(r, "after_seq", 0)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "bad_after_seq", err.Error())
		return
	}
	beforeSeq, err := parseIntQuery(r, "before_seq", 0)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "bad_before_seq", err.Error())
		return
	}
	if afterSeq > 0 && beforeSeq > 0 {
		writeAPIError(w, http.StatusBadRequest, "bad_cursor", "after_seq and before_seq are mutually exclusive")
		return
	}
	limit := 200
	if l, err := parseIntQuery(r, "limit", 200); err == nil {
		limit = int(l)
	}
	if limit <= 0 {
		limit = 200
	}
	if limit > eventlog.MaxLimit {
		limit = eventlog.MaxLimit
	}

	l, err := eventlog.Default()
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "eventlog", err.Error())
		return
	}
	if afterSeq <= 0 {
		if err := backfillSession(name, info); err != nil {
			logDebug("backfill %s: %v", name, err)
		}
	}
	var res eventlog.ReadResult
	// Р4.3: чтение через канонический Query; порция 4.2 —
	// фильтры types/sources доступны и по HTTP (панели аддонов). Курсор
	// (LastSeq) остаётся сырым — отфильтрованные события не теряются.
	res, err = l.Query(eventlog.Filter{
		Session:   name,
		Types:     csvTypes(r.URL.Query().Get("types")),
		Sources:   csvSources(r.URL.Query().Get("sources")),
		AfterSeq:  afterSeq,
		BeforeSeq: beforeSeq,
		Limit:     limit,
	})
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "eventlog", err.Error())
		return
	}
	// Таймлайн отображается по ts: backfill может быть записан после live.
	sort.SliceStable(res.Events, func(i, j int) bool {
		return res.Events[i].TS.Before(res.Events[j].TS)
	})
	writeJSON(w, http.StatusOK, webEventsResponse{
		Session: name,
		Events:  res.Events,
		Skipped: res.Skipped,
		Gap:     res.Gap,
		More:    res.More,
		LastSeq: res.LastSeq,
	})
}

func (s *webUIServer) handleSessionSend(w http.ResponseWriter, r *http.Request, sid string) {
	if r.Method != http.MethodPost {
		s.methodNotAllowed(w, "POST")
		return
	}
	var body struct {
		Text string `json:"text"`
	}
	if !readJSONBody(w, r, &body) {
		return
	}
	text := body.Text
	if strings.TrimSpace(text) == "" {
		writeAPIError(w, http.StatusBadRequest, "empty_text", "text is empty")
		return
	}
	cfg, err := s.config(true)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "config", err.Error())
		return
	}
	name, info := findSessionBySID(cfg, sid)
	if name == "" {
		writeAPIError(w, http.StatusNotFound, "not_found", "session not found")
		return
	}
	emitWebPin("send", name, nil)

	// Паритет с Telegram (/062): известные команды godpack из
	// composer'а выполняются как actions, а не уходят текстом в Claude Code
	// (иначе /pwd и /last молча съедаются как неизвестные slash-команды CLI).
	if cmd, args, ok := actions.ParseSlashCommand(text); ok {
		if known := actions.Known(strings.ToLower(cmd)); known {
			resp, handled := s.executeWebAction(cfg, name, info, cmd, args, s.webActor(r))
			if handled {
				writeJSON(w, http.StatusOK, map[string]any{
					"ok":        resp.OK,
					"session":   name,
					"delivery":  "action",
					"action":    cmd,
					"job_id":    resp.JobID,
					"done":      resp.Done,
					"running":   resp.Running,
					"status":    resp.Status,
					"messages":  resp.Messages,
					"error":     resp.Error,
					"audio_url": resp.AudioURL,
				})
				return
			}
		}
	}

	// Как и Telegram-ветка: автостарт/сохранённый ответ/ошибка видны в топике,
	// если бот включён. Web UI не публикует ничего сам — только через Bot API.
	notify := func(msg string) {
		if cfg.Enabled && cfg.GroupID != 0 && info != nil && info.TopicID != 0 {
			telegram.SendMessage(cfg, cfg.GroupID, info.TopicID, msg)
		}
	}
	started := time.Now()
	res, err := deliverUserText(cfg, name, text, eventlog.SourceUI, notify)
	actions.LogActionActor(s.webActor(r), eventlog.SourceUI, name, "send", started, err)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "delivery_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":           true,
		"session":      name,
		"delivery":     res.Kind,
		"auto_started": res.AutoStarted,
	})
}

func (s *webUIServer) handleSessionStop(w http.ResponseWriter, r *http.Request, sid string) {
	if r.Method != http.MethodPost {
		s.methodNotAllowed(w, "POST")
		return
	}
	cfg, err := s.config(true)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "config", err.Error())
		return
	}
	name, info := findSessionBySID(cfg, sid)
	if name == "" {
		writeAPIError(w, http.StatusNotFound, "not_found", "session not found")
		return
	}
	emitWebPin("stop", name, nil)
	started := time.Now()
	if err := stopSession(name, eventlog.SourceUI); err != nil {
		actions.LogActionActor(s.webActor(r), eventlog.SourceUI, name, "stop", started, err)
		writeAPIError(w, http.StatusInternalServerError, "stop_failed", err.Error())
		return
	}
	actions.LogActionActor(s.webActor(r), eventlog.SourceUI, name, "stop", started, nil)
	if cfg.Enabled && cfg.GroupID != 0 && info != nil && info.TopicID != 0 {
		telegram.SendMessage(cfg, cfg.GroupID, info.TopicID, "⎋ Escape sent")
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "session": name})
}

type webActionResponse struct {
	OK       bool     `json:"ok"`
	JobID    string   `json:"job_id,omitempty"`
	Done     bool     `json:"done"`
	Running  bool     `json:"running,omitempty"`
	Status   string   `json:"status,omitempty"`
	Messages []string `json:"messages,omitempty"`
	Error    string   `json:"error,omitempty"`
	AudioURL string   `json:"audio_url,omitempty"`
}

func (s *webUIServer) handleSessionAction(w http.ResponseWriter, r *http.Request, sid, actionName string) {
	if r.Method != http.MethodPost {
		s.methodNotAllowed(w, "POST")
		return
	}
	var body struct {
		Args string `json:"args"`
	}
	if !readJSONBody(w, r, &body) {
		return
	}
	cfg, err := s.config(true)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "config", err.Error())
		return
	}
	name, info := findSessionBySID(cfg, sid)
	if name == "" {
		writeAPIError(w, http.StatusNotFound, "not_found", "session not found")
		return
	}
	resp, handled := s.executeWebAction(cfg, name, info, actionName, body.Args, s.webActor(r))
	if !handled {
		writeAPIError(w, http.StatusNotFound, "unknown_action", "unknown action: "+actionName)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *webUIServer) handleGlobalAction(w http.ResponseWriter, r *http.Request) {
	if !s.authorize(w, r) {
		return
	}
	if r.Method != http.MethodPost {
		s.methodNotAllowed(w, "POST")
		return
	}
	actionName := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/actions/"), "/")
	if actionName == "" {
		http.NotFound(w, r)
		return
	}
	var body struct {
		Session string `json:"session"`
		Args    string `json:"args"`
	}
	if !readJSONBody(w, r, &body) {
		return
	}
	cfg, err := s.config(true)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "config", err.Error())
		return
	}
	session := ""
	var info *tconfig.SessionInfo
	if body.Session != "" {
		session = body.Session
		info = cfg.Sessions[session]
	}
	resp, handled := s.executeWebAction(cfg, session, info, actionName, body.Args, s.webActor(r))
	if !handled {
		writeAPIError(w, http.StatusNotFound, "unknown_action", "unknown action: "+actionName)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *webUIServer) handleJob(w http.ResponseWriter, r *http.Request) {
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/jobs/"), "/")
	parts := strings.Split(rest, "/")
	if len(parts) == 0 || parts[0] == "" {
		http.NotFound(w, r)
		return
	}
	id := parts[0]
	audio := len(parts) > 1 && parts[1] == "audio"
	if audio {
		if !s.authorizeMedia(w, r) {
			return
		}
	} else if !s.authorize(w, r) {
		return
	}
	if r.Method != http.MethodGet {
		s.methodNotAllowed(w, "GET")
		return
	}
	if audio {
		if id != filepath.Base(id) || strings.Contains(id, "..") {
			writeAPIError(w, http.StatusNotFound, "not_found", "audio not found")
			return
		}
		path := audioJobPath(id)
		if path == "" {
			writeAPIError(w, http.StatusNotFound, "not_found", "audio not found")
			return
		}
		if r.URL.Query().Get("download") != "" {
			w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": filepath.Base(path)}))
		}
		w.Header().Set("Content-Type", "audio/ogg")
		w.Header().Set("Cache-Control", "no-store")
		http.ServeFile(w, r, path)
		return
	}
	snap, ok := s.jobs.snapshot(id)
	if !ok {
		writeAPIError(w, http.StatusNotFound, "not_found", "job not found")
		return
	}
	writeJSON(w, http.StatusOK, snap)
}

// authorizeMedia — авторизация бинарных ответов (аудио, файлы). UI читает
// их через fetch→blob с обычным заголовком X-Godpack-Token, поэтому токен не
// попадает в URL. Host/Origin проверяются.
func (s *webUIServer) authorizeMedia(w http.ResponseWriter, r *http.Request) bool {
	if !allowedHost(r.Host) {
		writeAPIError(w, http.StatusForbidden, "forbidden_host", "host is not local")
		return false
	}
	if origin := r.Header.Get("Origin"); origin != "" && !allowedOrigin(origin, s.port) {
		writeAPIError(w, http.StatusForbidden, "forbidden_origin", "origin is not allowed")
		return false
	}
	tok := requestToken(r)
	if subtle.ConstantTimeCompare([]byte(tok), []byte(s.token)) != 1 {
		writeAPIError(w, http.StatusUnauthorized, "unauthorized", "missing or invalid token")
		return false
	}
	return true
}

type webSettingsInterpreter struct {
	Enabled bool   `json:"enabled"`
	Model   string `json:"model"`
}

type webSettingsUI struct {
	Port               int `json:"port"`
	EventRetentionDays int `json:"event_retention_days"`
}

type webSettings struct {
	Enabled        bool     `json:"enabled"`
	DefaultBackend string   `json:"default_backend"`
	Backends       []string `json:"backends"`
	// BackendModels — дерево «провайдер → alias'ы» для
	// группировки выбора; сами адреса уже входят в Backends ("qwen/flash").
	BackendModels     map[string][]string    `json:"backend_models,omitempty"`
	Interpreter       webSettingsInterpreter `json:"interpreter"`
	UI                webSettingsUI          `json:"ui"`
	Version           string                 `json:"version"`
	Build             string                 `json:"build"`
	PID               int                    `json:"pid"`
	ListenerStartedAt time.Time              `json:"listener_started_at"`
	ConfigPath        string                 `json:"config_path"`
	EventLogDir       string                 `json:"event_log_dir"`
	Sessions          int                    `json:"sessions"`
	Feed              webFeed                `json:"feed"`
	Addons            []webAddon             `json:"addons"`
}

// webAddon — карточка аддона для /api/addons и settings (Р4.5).
type webAddon struct {
	ID          string         `json:"id"`
	Title       string         `json:"title"`
	Description string         `json:"description,omitempty"`
	Version     string         `json:"version,omitempty"`
	HasUI       bool           `json:"has_ui"`
	Enabled     bool           `json:"enabled"`
	Panels      []addons.Panel `json:"panels,omitempty"` // порция 4.1
	// Гранты v2: declared-пины и capabilities; External —
	// дисковый аддон (гранты advisory, у встроенных — доверенные).
	Pins         addons.PinsDecl `json:"pins,omitempty"`
	Capabilities []string        `json:"capabilities,omitempty"`
	External     bool            `json:"external,omitempty"`
}

// addonsView — реестр аддонов с фактическим состоянием переключателей.
func addonsView(cfg *tconfig.Config) []webAddon {
	list := addons.List()
	out := make([]webAddon, 0, len(list))
	for _, m := range list {
		out = append(out, webAddon{
			ID:           m.ID,
			Title:        m.Title,
			Description:  m.Description,
			Version:      m.Version,
			HasUI:        m.HasUI,
			Enabled:      addons.Enabled(cfg, m.ID, true),
			Panels:       m.Panels,
			Pins:         m.Pins,
			Capabilities: m.Capabilities,
			External:     addons.IsExternal(m.ID),
		})
	}
	return out
}

// handleAddons — GET /api/addons: список аддонов с состоянием (Р4.5);
// порция 5.1 — перед ответом перечитываем .godpack-addons (дисковые аддоны
// подхватываются без рестарта).
func (s *webUIServer) handleAddons(w http.ResponseWriter, r *http.Request) {
	if !s.authorize(w, r) {
		return
	}
	if r.Method != http.MethodGet {
		s.methodNotAllowed(w, "GET")
		return
	}
	cfg, err := s.config(false)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "config", err.Error())
		return
	}
	s.scanExternalAddons()
	writeJSON(w, http.StatusOK, map[string]any{"addons": addonsView(cfg)})
}

// handleAddonToggle — POST /api/addons/<id> {"enabled": bool} (Р4.5);
// GET/POST /api/addons/<id>/settings — форма настроек аддона.
func (s *webUIServer) handleAddonToggle(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	if !s.authorize(w, r) {
		return
	}
	id := strings.TrimPrefix(r.URL.Path, "/api/addons/")
	if strings.HasSuffix(id, "/settings") {
		s.handleAddonSettings(w, r, strings.TrimSuffix(id, "/settings"), started)
		return
	}
	//: long-poll очередь вызовов для внешнего воркера аддона.
	if strings.HasSuffix(id, "/worker/calls") {
		s.handleWorkerCalls(w, r, strings.TrimSuffix(id, "/worker/calls"))
		return
	}
	if r.Method != http.MethodPost {
		s.methodNotAllowed(w, "POST")
		return
	}
	if id == "" || strings.Contains(id, "/") {
		writeAPIError(w, http.StatusNotFound, "not_found", "unknown addon: "+id)
		return
	}
	s.scanExternalAddons() // дисковые аддоны тоже переключаются (5.1)
	if !addons.Known(id) {
		writeAPIError(w, http.StatusNotFound, "unknown_addon", "unknown addon: "+id)
		return
	}
	var body struct {
		Enabled bool `json:"enabled"`
	}
	if !readJSONBody(w, r, &body) {
		return
	}
	// Единый писатель конфига: read-modify-write под локом store
	// (; иначе lost update с настройками/проводами).
	var updated *tconfig.Config
	if err := updateConfig(func(cfg *tconfig.Config) error {
		if err := addons.SetEnabled(cfg, id, body.Enabled); err != nil {
			return err
		}
		updated = cfg
		return nil
	}); err != nil {
		writeAPIError(w, http.StatusInternalServerError, "save", err.Error())
		return
	}
	// аудит-строка [action], как у остальных действий (п.9)
	actions.LogActionActor(s.webActor(r), eventlog.SourceUI, "", "addon-toggle:"+id, started, nil)
	logDebug("addons: %s enabled=%v (source=ui)", id, body.Enabled)
	if updated == nil {
		updated, _ = s.config(false)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "addons": addonsView(updated)})
}

// handleAddonSettings — настройки аддона: схема из
// манифеста, значения — config.Addons[id].settings. Валидация — тем же
// подмножеством JSON Schema, что у пинов.
func (s *webUIServer) handleAddonSettings(w http.ResponseWriter, r *http.Request, id string, started time.Time) {
	if id == "" || strings.Contains(id, "/") {
		writeAPIError(w, http.StatusNotFound, "not_found", "unknown addon: "+id)
		return
	}
	s.scanExternalAddons()
	m, ok := addons.Get(id)
	if !ok {
		writeAPIError(w, http.StatusNotFound, "unknown_addon", "unknown addon: "+id)
		return
	}
	cfg, err := s.config(false)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "config", err.Error())
		return
	}
	values := map[string]any{}
	if a, ok := cfg.Addons[id]; ok && a.Settings != nil {
		values = a.Settings
	}
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, map[string]any{
			"id": id, "schema": m.Settings, "values": values,
		})
	case http.MethodPost:
		if m.Settings == nil {
			writeAPIError(w, http.StatusBadRequest, "no_settings", "аддон не объявил схему настроек")
			return
		}
		var body struct {
			Values map[string]any `json:"values"`
		}
		if !readJSONBody(w, r, &body) {
			return
		}
		if err := m.Settings.Validate(body.Values); err != nil {
			writeAPIError(w, http.StatusBadRequest, "invalid_settings", err.Error())
			return
		}
		// Единый писатель: не мутируем снапшот конфига.
		if err := updateConfig(func(cfg *tconfig.Config) error {
			if cfg.Addons == nil {
				cfg.Addons = map[string]tconfig.AddonConfig{}
			}
			a := cfg.Addons[id]
			a.Settings = body.Values
			cfg.Addons[id] = a
			return nil
		}); err != nil {
			writeAPIError(w, http.StatusInternalServerError, "save", err.Error())
			return
		}
		actions.LogActionActor(s.webActor(r), eventlog.SourceUI, "", "addon-settings:"+id, started, nil)
		logDebug("addons: %s settings updated (source=ui)", id)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id, "values": body.Values})
	default:
		s.methodNotAllowed(w, "GET, POST")
	}
}

func (s *webUIServer) settingsPayload(cfg *tconfig.Config) webSettings {
	// Градация: плоский список адресов ("qwen", "qwen/flash")
	// плюс дерево backend_models для группировки в UI.
	backends := tconfig.BackendModelFlatten(cfg)
	models := make(map[string][]string, len(cfg.Backends))
	for name := range cfg.Backends {
		if aliases := tconfig.BackendModelAliases(cfg, name); len(aliases) > 0 {
			models[name] = aliases
		}
	}
	retention := cfg.UI.EventRetentionDays
	if retention <= 0 {
		retention = 30
	}
	eventDir := ""
	if l, err := eventlog.Default(); err == nil {
		eventDir = l.Dir
	}
	return webSettings{
		Enabled:        cfg.Enabled,
		DefaultBackend: cfg.DefaultBackend,
		Backends:       backends,
		BackendModels:  models,
		Interpreter: webSettingsInterpreter{
			Enabled: cfg.Interpreter.Enabled,
			Model:   interp.EffectiveConfig(cfg).Model,
		},
		UI: webSettingsUI{
			// s.port — фактический bind (: при эфемерном порте это
			// реальный порт, а не 0 из конфига).
			Port:               s.port,
			EventRetentionDays: retention,
		},
		Version:           Version,
		Build:             BuildHash,
		PID:               os.Getpid(),
		ListenerStartedAt: s.startedAt,
		ConfigPath:        getConfigPath(),
		EventLogDir:       eventDir,
		Sessions:          len(cfg.Sessions),
		Feed:              feedInfo(statusfeed.ReadSnapshot(statusFeedPath(), time.Now())),
		Addons:            addonsView(cfg),
	}
}

func (s *webUIServer) handleSettings(w http.ResponseWriter, r *http.Request) {
	if !s.authorize(w, r) {
		return
	}
	switch r.Method {
	case http.MethodGet:
		cfg, err := s.config(true)
		if err != nil {
			writeAPIError(w, http.StatusInternalServerError, "config", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, s.settingsPayload(cfg))
	case http.MethodPost:
		var body struct {
			Enabled            *bool   `json:"enabled,omitempty"`
			DefaultBackend     *string `json:"default_backend,omitempty"`
			InterpreterEnabled *bool   `json:"interpreter_enabled,omitempty"`
		}
		if !readJSONBody(w, r, &body) {
			return
		}
		// Единый писатель: read-modify-write под локом store (
		// §10.2). Не мутируем снапшот, иначе возможны lost update и
		// конкурентная запись в общие map.
		var unknown string
		var updated *tconfig.Config
		err := updateConfig(func(cfg *tconfig.Config) error {
			if body.DefaultBackend != nil {
				b := strings.TrimSpace(*body.DefaultBackend)
				if b != "" && !tconfig.BackendKnown(cfg, b) {
					unknown = b
					return errUnknownBackend
				}
				cfg.DefaultBackend = b
			}
			if body.Enabled != nil {
				cfg.Enabled = *body.Enabled
			}
			if body.InterpreterEnabled != nil {
				cfg.Interpreter.Enabled = *body.InterpreterEnabled
			}
			updated = cfg
			return nil
		})
		if errors.Is(err, errUnknownBackend) {
			writeAPIError(w, http.StatusBadRequest, "unknown_backend", "unknown backend: "+unknown)
			return
		}
		if err != nil {
			writeAPIError(w, http.StatusInternalServerError, "save", err.Error())
			return
		}
		if updated == nil {
			writeAPIError(w, http.StatusInternalServerError, "config", "config unavailable")
			return
		}
		if updated.Interpreter.Enabled && body.InterpreterEnabled != nil {
			go interpWarmupOnce(updated)
		}
		// Р3.1б: кэш webUI упразднён — флаг+mtime подхватит store.
		actions.LogActionActor(s.webActor(r), eventlog.SourceUI, "", "settings", time.Now(), nil)
		writeJSON(w, http.StatusOK, s.settingsPayload(updated))
	default:
		s.methodNotAllowed(w, "GET, POST")
	}
}

func parseIntQuery(r *http.Request, key string, def int64) (int64, error) {
	raw := r.URL.Query().Get(key)
	if raw == "" {
		return def, nil
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n < 0 {
		return 0, &badQuery{key: key, raw: raw}
	}
	return n, nil
}

type badQuery struct {
	key string
	raw string
}

// csvTypes/csvSources — разбор comma-list query-параметров фильтра
// событий (порция 4.2). Пустая строка → nil (все типы).
func csvTypes(raw string) []eventlog.Type {
	parts := strings.Split(raw, ",")
	out := make([]eventlog.Type, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, eventlog.Type(p))
		}
	}
	return out
}

func csvSources(raw string) []eventlog.Source {
	parts := strings.Split(raw, ",")
	out := make([]eventlog.Source, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, eventlog.Source(p))
		}
	}
	return out
}

func (e *badQuery) Error() string {
	return "invalid " + e.key + "=" + e.raw
}

// pendingQuestion возвращает вопрос, на который ещё нет ответа и чей hook
// ждёт answer-файл. В 048 UI только показывает его; ответы —.
func (s *webUIServer) pendingQuestion(session string) *webQuestion {
	l, err := eventlog.Default()
	if err != nil {
		return nil
	}
	marker := paths.RunFileFor(session, "godpack-answering-"+session)
	if st, err := os.Stat(marker); err != nil || hooks.IsAnsweringMarkerStale(marker) {
		return nil
	} else if st.Size() == 0 {
		return nil
	}
	lw := *l
	lw.TailBytes = 512 << 10
	res, err := lw.Query(eventlog.Filter{Session: session, Limit: 300})
	if err != nil {
		return nil
	}

	// Последний батч вопросов AskUserQuestion: question-события создаются
	// подряд, поэтому группируем по времени (старые вопросы прошлых ходов
	// не должны всплывать). Ответы определяем по answer-событиям и по
	// фактическим answer-файлам — их ждёт hook-permission.
	var latestQ time.Time
	for _, ev := range res.Events {
		if ev.Type != eventlog.TypeQuestion {
			continue
		}
		if b, _ := ev.Meta["backfill"].(bool); b {
			continue
		}
		if ev.TS.After(latestQ) {
			latestQ = ev.TS
		}
	}
	if latestQ.IsZero() {
		return nil
	}
	batchStart := latestQ.Add(-2 * time.Second)
	questions := map[int]*webQuestion{}
	answered := map[int]bool{}
	skip := false
	answersDir := paths.RunFileFor(session, "godpack-answers-"+session)
	for _, ev := range res.Events {
		switch ev.Type {
		case eventlog.TypeQuestion:
			if b, _ := ev.Meta["backfill"].(bool); b || ev.TS.Before(batchStart) {
				continue
			}
			q := questionFromEvent(ev)
			if q.Index >= 0 {
				questions[q.Index] = q
			}
		case eventlog.TypeAnswer:
			if b, _ := ev.Meta["skip"].(bool); b && !ev.TS.Before(batchStart) {
				skip = true
				continue
			}
			if ev.TS.Before(batchStart) {
				continue
			}
			idx := int(toInt64(ev.Meta["question_index"]))
			answered[idx] = true
		}
	}
	if skip {
		return nil
	}
	if _, err := os.Stat(paths.RunFileFor(session, "godpack-skip-"+session)); err == nil {
		return nil
	}
	for idx := range questions {
		if _, err := os.Stat(filepath.Join(answersDir, fmt.Sprintf("q%d", idx))); err == nil {
			answered[idx] = true
		}
	}
	var next *webQuestion
	for idx, q := range questions {
		if answered[idx] {
			continue
		}
		if next == nil || idx < next.Index {
			next = q
		}
	}
	return next
}

type webAnswerRequest struct {
	QuestionIndex int    `json:"question_index"`
	OptionIndex   *int   `json:"option_index,omitempty"`
	Text          string `json:"text,omitempty"`
	Selected      []int  `json:"selected,omitempty"`
	MultiSelect   bool   `json:"multi_select,omitempty"`
	Skip          bool   `json:"skip,omitempty"`
}

func (s *webUIServer) handleSessionUpload(w http.ResponseWriter, r *http.Request, sid string) {
	if r.Method != http.MethodPost {
		s.methodNotAllowed(w, "POST")
		return
	}
	cfg, err := s.config(true)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "config", err.Error())
		return
	}
	name, _ := findSessionBySID(cfg, sid)
	if name == "" {
		writeAPIError(w, http.StatusNotFound, "not_found", "session not found")
		return
	}
	if _, err := getProjectPathForSession(cfg, name); err != nil {
		writeAPIError(w, http.StatusBadRequest, "path", err.Error())
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 50<<20)
	if err := r.ParseMultipartForm(8 << 20); err != nil {
		writeAPIError(w, http.StatusBadRequest, "multipart", err.Error())
		return
	}
	if r.MultipartForm != nil {
		defer r.MultipartForm.RemoveAll()
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "file", err.Error())
		return
	}
	defer file.Close()
	tmp, err := saveUploadToTemp(file)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "save", err.Error())
		return
	}
	// Раскладка в проект — через out.session.attach.
	path, err := attachFile(AttachRequest{
		Session: name, Path: tmp, Name: header.Filename, Kind: "document",
	})
	if err != nil {
		os.Remove(tmp)
		writeAPIError(w, http.StatusInternalServerError, "save", err.Error())
		return
	}
	appendSessionEvent(name, eventlog.Event{
		Source: eventlog.SourceUI,
		Type:   eventlog.TypeSystem,
		Role:   eventlog.RoleSystem,
		Text:   "attachment saved: " + path,
		Meta:   map[string]any{"kind": "attachment", "path": path},
	})
	actions.LogActionActor(s.webActor(r), eventlog.SourceUI, name, "upload", time.Now(), nil)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "session": name, "path": path})
}

func (s *webUIServer) handleQuestionAnswer(w http.ResponseWriter, r *http.Request, sid string) {
	if r.Method != http.MethodPost {
		s.methodNotAllowed(w, "POST")
		return
	}
	var body webAnswerRequest
	if !readJSONBody(w, r, &body) {
		return
	}
	cfg, err := s.config(true)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "config", err.Error())
		return
	}
	name, _ := findSessionBySID(cfg, sid)
	if name == "" {
		writeAPIError(w, http.StatusNotFound, "not_found", "session not found")
		return
	}
	emitWebPin("answer", name, nil)
	marker := paths.RunFileFor(name, "godpack-answering-"+name)
	if _, err := os.Stat(marker); err != nil || hooks.IsAnsweringMarkerStale(marker) {
		writeAPIError(w, http.StatusConflict, "no_question", "no active AskUserQuestion")
		return
	}
	if hooks.AskUserDoneMarkerExists(name) {
		writeAPIError(w, http.StatusConflict, "question_closed", "question already closed")
		return
	}

	req := AnswerRequest{
		Session: name, Skip: body.Skip, QuestionIndex: body.QuestionIndex,
		OptionIndex: -1, Source: eventlog.SourceUI,
	}
	switch {
	case body.Skip:
		// только маркер skip, файл ответа не пишется
	case len(body.Selected) > 0 || body.MultiSelect:
		req.MultiSelect = true
		req.Text = telegram.FormatMultiSelectAnswer(body.Selected)
		if req.Text == "" {
			writeAPIError(w, http.StatusBadRequest, "empty_selection", "empty selection")
			return
		}
	case strings.TrimSpace(body.Text) != "":
		req.Text = body.Text
	case body.OptionIndex != nil:
		req.OptionIndex = *body.OptionIndex
	default:
		writeAPIError(w, http.StatusBadRequest, "empty_answer", "empty answer")
		return
	}
	// Запись файла/маркера и события — через out.session.answer
	//: один протокол с Telegram и текстовым ответом.
	if _, err := answerQuestion(req); err != nil {
		writeAPIError(w, http.StatusInternalServerError, "answer", err.Error())
		return
	}
	actions.LogActionActor(s.webActor(r), eventlog.SourceUI, name, "answer", time.Now(), nil)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "session": name})
}

func questionFromEvent(ev eventlog.Event) *webQuestion {
	q := &webQuestion{Text: ev.Text}
	if v, ok := ev.Meta["index"]; ok {
		q.Index = int(toInt64(v))
	}
	if v, ok := ev.Meta["total"]; ok {
		q.Total = int(toInt64(v))
	}
	if v, ok := ev.Meta["header"].(string); ok {
		q.Header = v
	}
	if v, ok := ev.Meta["multi_select"].(bool); ok {
		q.MultiSelect = v
	}
	raw, _ := ev.Meta["options"].([]any)
	for _, item := range raw {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		opt := webQuestionOpt{}
		if v, ok := m["label"].(string); ok {
			opt.Label = v
		}
		if v, ok := m["description"].(string); ok {
			opt.Description = v
		}
		q.Options = append(q.Options, opt)
	}
	return q
}

func toInt64(v any) int64 {
	switch x := v.(type) {
	case int:
		return int64(x)
	case int64:
		return x
	case float64:
		return int64(x)
	case json.Number:
		n, _ := x.Int64()
		return n
	}
	return 0
}

type webAutomation struct {
	Name        string     `json:"name"`
	Enabled     bool       `json:"enabled"`
	Scope       string     `json:"scope"`
	Project     string     `json:"project,omitempty"`
	Schedule    string     `json:"schedule"`
	ActionType  string     `json:"action_type"`
	Session     string     `json:"session"`
	Backend     string     `json:"backend,omitempty"`
	AvoidPeak   bool       `json:"avoid_peak,omitempty"`
	MaxLateMin  int        `json:"max_late_min,omitempty"`
	LastDue     *time.Time `json:"last_due,omitempty"`
	LastOutcome string     `json:"last_outcome,omitempty"`
	NextRun     *time.Time `json:"next_run,omitempty"`
}

func (s *webUIServer) handleScheduleAPI(w http.ResponseWriter, r *http.Request) {
	if !s.authorize(w, r) {
		return
	}
	if r.Method != http.MethodGet {
		s.methodNotAllowed(w, "GET")
		return
	}
	cfg, err := s.config(true)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "config", err.Error())
		return
	}
	st := automation.LoadState()
	now := time.Now()
	// ?session=<sid> — проектный вид панели: только ритуалы этого
	// проекта. Без параметра — owner-обзор всех автоматик.
	sessionFilter := strings.TrimSpace(r.URL.Query().Get("session"))
	out := make([]webAutomation, 0, len(cfg.Automations))
	for _, a := range cfg.Automations {
		if sessionFilter != "" &&
			(a.Scope != tconfig.AutomationScopeProject || a.Project != sessionFilter) {
			continue
		}
		item := webAutomation{
			Name:        a.Name,
			Enabled:     a.Enabled,
			Scope:       a.Scope,
			Project:     a.Project,
			Schedule:    automation.FormatSchedule(a),
			ActionType:  a.Action.Type,
			Session:     a.Action.Session,
			Backend:     a.Action.Backend,
			AvoidPeak:   a.Action.AvoidPeak,
			MaxLateMin:  a.Action.MaxLateMin,
			LastOutcome: st[a.Name].LastOutcome,
		}
		if st[a.Name].LastDue != 0 {
			t := time.Unix(st[a.Name].LastDue, 0)
			item.LastDue = &t
		}
		if next := automation.NextRun(a, now); !next.IsZero() {
			item.NextRun = &next
		}
		out = append(out, item)
	}
	writeJSON(w, http.StatusOK, map[string]any{"automations": out})
}
