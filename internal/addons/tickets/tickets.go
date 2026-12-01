// Package tickets — канбан-доска тикетов проектов реестра.
//
// Источник истины — файлы tickets/*.md проектов из реестра сессий
// godpack; доска — read-only проекция (порция 1). Колонки = статусы из
// шапок тикетов вербатим (первый токен **Status:**, uppercase);
// нераспарсенные уходят в «неизвестно», файлы никогда не «чинятся».
// Мутации (статус/создание) и триггер «В работу» — порции 2–3.
//
// Порция 1: парсер + GET /addons/tickets/api/board + панель слота page.
package tickets

import (
	"embed"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/MaximShalankin/godpack/internal/addons"
	tconfig "github.com/MaximShalankin/godpack/internal/config"
)

// ID — ключ аддона в конфиге (addons.tickets.enabled).
const ID = "tickets"

//go:embed assets
var assets embed.FS

// Швы на main (вайринг — cmd/godpack/webui_shim.go). Без установки доска
// пустая (безопасный no-op, как в internal/webui/seams.go).
var (
	// CurrentConfig — снапшот конфига listener'а (реестр сессий → пути).
	CurrentConfig func() *tconfig.Config
	// DebugLog — отладочный лог main.
	DebugLog = func(format string, args ...any) {}
)

func init() {
	addons.Register(addons.Manifest{
		ID:          ID,
		Title:       "Тикеты",
		Description: "Канбан-доска тикетов проектов реестра",
		Version:     "1",
		HasUI:       true,
		Panels: []addons.Panel{
			{Slot: "page", Title: "Тикеты", Entry: "panel.js"},
		},
	})
	addons.RegisterHandler(ID, http.HandlerFunc(serve))
}

// serve — статика панели + API доски. Путь приходит относительно корня
// аддона ("/panel.js", "/api/board"). API — под токеном (addons.Authorized);
// panel.js — без токена (ES-модуль грузится script-тегом).
func serve(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/panel.js":
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", "GET")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		data, err := assets.ReadFile("assets/panel.js")
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache") // модуль меняется со сборкой
		_, _ = w.Write(data)
	case "/api/board":
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", "GET")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if !addons.Authorized(w, r) {
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_ = writeJSON(w, BuildBoard(currentConfig()))
	case "/api/ticket":
		// Чтение тикета целиком для формы (порция 4).
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", "GET")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if !addons.Authorized(w, r) {
			return
		}
		f, err := ReadTicket(currentConfig(), r.URL.Query().Get("project"), r.URL.Query().Get("file"))
		if err != nil {
			httpError(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = writeJSON(w, f)
	case "/api/ticket/status", "/api/ticket/title", "/api/ticket/create", "/api/ticket/start", "/api/ticket/update":
		// Мутации (порция 2): токен + JSON body + mtime-guard внутри.
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if !addons.Authorized(w, r) {
			return
		}
		if ct := r.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
			http.Error(w, "want application/json", http.StatusUnsupportedMediaType)
			return
		}
		var req struct {
			Project string `json:"project"`
			File    string `json:"file"`
			Status  string `json:"status"`
			Title   string `json:"title"`
			Goal    string `json:"goal"` // цель при создании (порция 4)
			Mtime   int64  `json:"mtime"`
			Date    string `json:"date"`
			Related string `json:"related"`
			Body    string `json:"body"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			httpError(w, ErrBadRequest)
			return
		}
		var out any
		var err error
		switch r.URL.Path {
		case "/api/ticket/status":
			var mt int64
			mt, err = SetTicketStatus(currentConfig(), req.Project, req.File, req.Status, req.Mtime)
			out = map[string]any{"ok": err == nil, "mtime": mt}
		case "/api/ticket/title":
			var mt int64
			mt, err = SetTicketTitle(currentConfig(), req.Project, req.File, req.Title, req.Mtime)
			out = map[string]any{"ok": err == nil, "mtime": mt}
		case "/api/ticket/create":
			var c Card
			c, err = CreateTicket(currentConfig(), req.Project, req.Title, req.Goal)
			out = map[string]any{"ok": err == nil, "card": c}
		case "/api/ticket/start":
			var mt int64
			var auto bool
			mt, auto, err = StartTicket(currentConfig(), req.Project, req.File, req.Mtime)
			out = map[string]any{"ok": err == nil, "mtime": mt, "auto_started": auto}
		case "/api/ticket/update":
			var mt int64
			mt, err = UpdateTicket(currentConfig(), req.Project, req.File, TicketForm{
				Title: req.Title, Status: req.Status, Date: req.Date,
				Related: req.Related, Body: req.Body, Mtime: req.Mtime,
			})
			out = map[string]any{"ok": err == nil, "mtime": mt}
		}
		if err != nil {
			httpError(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = writeJSON(w, out)
	default:
		http.NotFound(w, r)
	}
}

func currentConfig() *tconfig.Config {
	if CurrentConfig == nil {
		return nil
	}
	return CurrentConfig()
}
