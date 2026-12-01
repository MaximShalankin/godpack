package webui

// usage_api.go — GET /api/usage?window=today|7d|30d|all (
// release E5): web-паритет с CLI/Telegram.

import (
	"net/http"
	"strings"
	"time"

	"github.com/MaximShalankin/godpack/internal/usage"
)

func (s *webUIServer) handleUsageAPI(w http.ResponseWriter, r *http.Request) {
	if !s.authorize(w, r) {
		return
	}
	if r.Method != http.MethodGet {
		s.methodNotAllowed(w, "GET")
		return
	}
	window := strings.TrimSpace(r.URL.Query().Get("window"))
	if window == "" {
		window = "today"
	}
	rep, err := usage.BuildReport(usage.Dir(), window, time.Now())
	if err != nil {
		// Неизвестное окно — ошибка клиента; проблемы чтения — 500.
		if strings.Contains(err.Error(), "unknown window") {
			writeAPIError(w, http.StatusBadRequest, "window", err.Error())
			return
		}
		writeAPIError(w, http.StatusInternalServerError, "usage", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, rep)
}
