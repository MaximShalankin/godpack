package webui

// feed.go — /api/feed (порция 1): снапшот status feed для
// аддонов (первый потребитель — пиксельный город). Тонкий мост над
// statusfeed.ReadSnapshot: правила деградации (stale/dead/invalid) живут
// в контракте читателей (docs/status-feed-v1.md), здесь — только
// сериализация. Endpoint read-only и не меняет контракт фиды.

import (
	"net/http"
	"time"

	"github.com/MaximShalankin/godpack/internal/statusfeed"
)

// webFeedSnapshot — ответ /api/feed (не путать с webFeed из api.go —
// это сводка для топбара). Снапшот отсутствует при status=invalid
// (файл битый/нет); при stale/dead отдаём последний валидный кадр —
// решение о плашке «данные устарели» принимает клиент.
type webFeedSnapshot struct {
	Status   string               `json:"status"` // ok | stale | dead | invalid
	AgeS     int                  `json:"age_s"`
	Reason   string               `json:"reason,omitempty"`
	Snapshot *statusfeed.Snapshot `json:"snapshot,omitempty"`
}

func (s *webUIServer) handleFeed(w http.ResponseWriter, r *http.Request) {
	if !s.authorize(w, r) {
		return
	}
	if r.Method != http.MethodGet {
		s.methodNotAllowed(w, "GET")
		return
	}
	res := statusfeed.ReadSnapshot(statusFeedPath(), time.Now())
	out := webFeedSnapshot{Status: res.Status.String(), AgeS: int(res.Age.Seconds()), Reason: res.Reason}
	if res.Status != statusfeed.ReadInvalid {
		out.Snapshot = res.Snapshot
	}
	writeJSON(w, http.StatusOK, out)
}
