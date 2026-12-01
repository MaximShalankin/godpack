package webui

// Мост внешних воркеров: long-poll ручка, через которую
// бинарник-воркер дискового аддона забирает вызовы своих advisory
// out.*-пинов (реле-провайдер шины ставит их в очередь addons.WorkerCalls).
//
//	GET /api/addons/<id>/worker/calls?wait=<сек> → {"addon":…, "calls":[…]}
//
// Owner-only: воркер ходит с UI-токеном (~/.godpack/api-token); observer
// очередь вызовов не отдаётся (в ней payload'ы мутаций). Данные возвращает
// сам воркер через emit своего in.*-пина — ручка fire-and-forget, подтверждение
// доставки = факт выдачи вызова (at-most-once, как у in-process провайдера).

import (
	"net/http"
	"strconv"
	"time"

	"github.com/MaximShalankin/godpack/internal/addons"
)

const (
	workerCallsDefaultWait = 25 * time.Second
	// workerCallsMaxWait — ниже WriteTimeout сервера (60 с), чтобы ответ
	// long-poll'а гарантированно успевал записаться без игр с дедлайнами.
	workerCallsMaxWait = 55 * time.Second
)

func (s *webUIServer) handleWorkerCalls(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodGet {
		s.methodNotAllowed(w, "GET")
		return
	}
	if !s.requireOwner(w, r) {
		return
	}
	s.scanExternalAddons() // свежеустановленный аддон подхватывается без рестарта
	m, ok := addons.Get(id)
	if !ok || !m.HasCapability("worker") {
		writeAPIError(w, http.StatusNotFound, "unknown_addon", "у аддона нет внешнего воркера: "+id)
		return
	}
	wait := workerCallsDefaultWait
	if raw := r.URL.Query().Get("wait"); raw != "" {
		if sec, err := strconv.Atoi(raw); err == nil {
			wait = time.Duration(sec) * time.Second
			if wait < time.Second {
				wait = time.Second
			}
			if wait > workerCallsMaxWait {
				wait = workerCallsMaxWait
			}
		}
	}
	calls := addons.WorkerCalls.Poll(id, wait, r.Context())
	if calls == nil {
		calls = []addons.WorkerCall{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"addon": id, "calls": calls})
}
