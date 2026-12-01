package webui

// notifications_api.go — агрегат исходящих Telegram-уведомлений по всем
// сессиям: лента «кто/когда/что отправил». Читает
// per-session event-логи (тип telegram_sent), сливает и сортирует по
// времени; живой инцидент (например, burst одинаковых API-ошибок в 12
// топиков) виден одной лентой, а не догадками по чату.

import (
	"net/http"
	"sort"
	"time"

	"github.com/MaximShalankin/godpack/internal/eventlog"
)

type notificationItem struct {
	TS        time.Time `json:"ts"`
	Session   string    `json:"session"`
	Text      string    `json:"text"`
	TopicID   int64     `json:"topic_id,omitempty"`
	MessageID int64     `json:"message_id,omitempty"`
	Chars     int       `json:"chars,omitempty"`
}

// handleNotificationsAPI: GET /api/notifications?limit=100[&session=...]
// Без session — обзор по всем сессиям конфига (по несколько последних
// telegram_sent из каждого журнала, затем общий топ-N).
func (s *webUIServer) handleNotificationsAPI(w http.ResponseWriter, r *http.Request) {
	if !s.authorize(w, r) {
		return
	}
	if r.Method != http.MethodGet {
		s.methodNotAllowed(w, "GET")
		return
	}
	limit := 100
	if v, err := parseIntQuery(r, "limit", 100); err == nil && v > 0 {
		limit = int(v)
	}
	if limit > eventlog.MaxLimit {
		limit = eventlog.MaxLimit
	}
	sessionFilter := r.URL.Query().Get("session")

	cfg, err := s.config(true)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "config", err.Error())
		return
	}
	lg, err := eventlog.Default()
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "eventlog", err.Error())
		return
	}

	names := make([]string, 0, len(cfg.Sessions))
	for name := range cfg.Sessions {
		if sessionFilter != "" && name != sessionFilter {
			continue
		}
		names = append(names, name)
	}
	// Стабильный порядок опроса — детерминированный ответ на одинаковых данных.
	sort.Strings(names)

	perSession := 20 // из каждого журнала — хвост telegram_sent
	if sessionFilter != "" {
		perSession = limit
	}
	items := make([]notificationItem, 0, len(names)*4)
	for _, name := range names {
		res, err := lg.Query(eventlog.Filter{
			Session: name,
			Types:   []eventlog.Type{eventlog.TypeTelegramSent},
			Limit:   perSession,
		})
		if err != nil {
			continue // журнал недоступен — не роняем всю ленту
		}
		for _, ev := range res.Events {
			it := notificationItem{TS: ev.TS, Session: name, Text: ev.Text}
			if ev.Meta != nil {
				if v, ok := ev.Meta["topic"].(float64); ok {
					it.TopicID = int64(v)
				}
				if v, ok := ev.Meta["message_id"].(float64); ok {
					it.MessageID = int64(v)
				}
				if v, ok := ev.Meta["chars"].(float64); ok {
					it.Chars = int(v)
				}
			}
			items = append(items, it)
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].TS.After(items[j].TS) })
	if len(items) > limit {
		items = items[:limit]
	}
	writeJSON(w, http.StatusOK, map[string]any{"notifications": items})
}
