package webui

// observer.go — роль «наблюдатель»: токены с role=observer
// получают GET/HEAD к /api/*; мутации — 403 с аудитом в event log
//. Observer не является pins-principal: authorizePins его
// отклоняет, чтобы пустой pins-скоуп («все пины») не открыл запись.

import (
	"crypto/subtle"
	"encoding/base64"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/MaximShalankin/godpack/internal/eventlog"
	"github.com/MaximShalankin/godpack/internal/permissions"
)

// denyAuditThrottle — не чаще одного deny-события на (токен, путь) в
// минуту: observer-спам мутациями не должен раздувать _system.jsonl
// (находка приёмки i022). in-memory достаточно: рестарт listener'а
// просто обнуляет окно.
var (
	denyAuditMu   sync.Mutex
	denyAuditSeen = map[string]time.Time{}
)

const denyAuditWindow = time.Minute

// isOwnerRequest — запрос с owner-токеном (не observer, не external).
// Используется для owner-only маршрутов поверх authorize.
func (s *webUIServer) isOwnerRequest(r *http.Request) bool {
	got := requestToken(r)
	return subtle.ConstantTimeCompare([]byte(got), []byte(s.token)) == 1
}

// requireOwner — гейт owner-only для /api/access*: observer
// получает 403 read_only с аудитом, прочие — 401.
func (s *webUIServer) requireOwner(w http.ResponseWriter, r *http.Request) bool {
	if s.isOwnerRequest(r) {
		return true
	}
	if tokenID, ok := s.resolveObserver(r); ok {
		s.auditObserverDeny(r, tokenID)
		writeAPIError(w, http.StatusForbidden, "read_only", "observer token: read-only access")
		return false
	}
	writeAPIError(w, http.StatusUnauthorized, "unauthorized", "missing or invalid token")
	return false
}

// resolveObserver — observer-токен из запроса (id, true) или нет.
func (s *webUIServer) resolveObserver(r *http.Request) (string, bool) {
	got := requestToken(r)
	if got == "" {
		return "", false
	}
	tok, ok := permissions.NewTokenStore(externalTokensDir()).ResolveToken(got)
	if !ok || tok.Role != permissions.RoleObserver {
		return "", false
	}
	return tok.ID, true
}

// auditObserverDeny — персистентный аудит отказа observer'у (:
// «отказ доступа observer тоже пишется»). Best-effort: аудит не ломает
// ответ. Session — из пути /api/sessions/<sid>/…, иначе _system.
// Throttle: дубль (токен, метод, путь) в пределах минуты не пишется.
func (s *webUIServer) auditObserverDeny(r *http.Request, tokenID string) {
	key := tokenID + "|" + r.Method + "|" + r.URL.Path
	denyAuditMu.Lock()
	if t, ok := denyAuditSeen[key]; ok && time.Since(t) < denyAuditWindow {
		denyAuditMu.Unlock()
		return
	}
	denyAuditSeen[key] = time.Now()
	denyAuditMu.Unlock()

	lg, err := eventlog.Default()
	if err != nil {
		return
	}
	action := "authz:" + r.Method + " " + r.URL.Path
	if r := []rune(action); len(r) > 160 {
		action = string(r[:160]) + "…"
	}
	_, _ = lg.AppendAction(eventlog.SourceUI, sessionFromAPIPath(r.URL.Path), eventlog.ActionFields{
		Action:  action,
		OK:      false,
		Actor:   eventlog.TokenActor(tokenID),
		Verdict: "deny",
	})
}

// sessionFromAPIPath — имя сессии из /api/sessions/<sid>/… (sid —
// base64url имени, см. eventlog.SID). Неизвестный формат → "".
func sessionFromAPIPath(path string) string {
	rest := strings.TrimPrefix(path, "/api/sessions/")
	if rest == path {
		return ""
	}
	sid := strings.SplitN(strings.Trim(rest, "/"), "/", 2)[0]
	raw, err := base64.RawURLEncoding.DecodeString(sid)
	if err != nil || len(raw) == 0 {
		return ""
	}
	return string(raw)
}
