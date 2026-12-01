package webui

// permissions_api.go — ответ на pending-разрешение из web UI
//:
//
//	POST /api/permissions/<id>/answer {"decision":"allow"|"deny"}
//
// Тот же pending-store, что у Telegram: первый ответ побеждает.
// Ошибки: 404 (нет запроса), 409 (уже закрыт / нужно подтверждение),
// 410 (панель исчезла).

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/MaximShalankin/godpack/internal/permissions"
)

// pendingPermissionsView — pending-разрешения сессии для инспектора.
func pendingPermissionsView(session string, now time.Time) []webPermission {
	list, err := listPermissions(session)
	if err != nil {
		return nil
	}
	out := make([]webPermission, 0, len(list))
	for _, p := range list {
		out = append(out, webPermission{
			ID: p.ID, Tool: p.Tool, Summary: p.Summary, CreatedAt: p.CreatedAt,
			AgeS: int(now.Sub(p.CreatedAt).Seconds()), Stale: p.Stale,
		})
	}
	return out
}

func (s *webUIServer) registerPermissionsRoutes(r webuiRouter) {
	r.Route("/api/permissions/", s.handlePermissionAnswer)
}

func (s *webUIServer) handlePermissionAnswer(w http.ResponseWriter, r *http.Request) {
	if !s.authorize(w, r) {
		return
	}
	if r.Method != http.MethodPost {
		s.methodNotAllowed(w, "POST")
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/api/permissions/")
	id, action, ok := strings.Cut(rest, "/")
	if !ok || id == "" || action != "answer" {
		http.NotFound(w, r)
		return
	}
	var body struct {
		Decision string `json:"decision"`
	}
	if !readJSONBody(w, r, &body) {
		return
	}
	if body.Decision != "allow" && body.Decision != "deny" {
		writeAPIError(w, http.StatusBadRequest, "bad_request", "decision: allow|deny")
		return
	}
	res, err := answerPermission(id, body.Decision, "web")
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "permission": res})
	case errors.Is(err, permissions.ErrPendingNotFound):
		writeAPIError(w, http.StatusNotFound, "not_found", "permission not found")
	case errors.Is(err, permissions.ErrPendingExpired):
		writeAPIError(w, http.StatusGone, "expired", "permission expired")
	case errors.Is(err, permissions.ErrPendingClosed):
		writeAPIError(w, http.StatusConflict, "closed", "permission already closed")
	case errors.Is(err, permissions.ErrPendingStale):
		writeAPIError(w, http.StatusConflict, "needs_confirm", "permission is stale; confirm again")
	default:
		writeAPIError(w, http.StatusInternalServerError, "error", err.Error())
	}
}
