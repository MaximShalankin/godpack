package webui

// actor.go — канонический субъект web-запросов для аудита.
// Действия /api/* — owner-only (observer read-only, legacy external сюда не
// проходит), но actor вычисляется по факту токена, чтобы строка аудита
// несла субъекта, а не канал.

import (
	"net/http"

	"github.com/MaximShalankin/godpack/internal/eventlog"
	"github.com/MaximShalankin/godpack/internal/permissions"
)

// webActor — actor-строка запроса: owner-токен → owner, токен
// (observer/external) → token:<id>, без токена → "" (не пишется).
func (s *webUIServer) webActor(r *http.Request) string {
	if s.isOwnerRequest(r) {
		return eventlog.ActorOwner
	}
	if id, ok := s.resolveObserver(r); ok {
		return eventlog.TokenActor(id)
	}
	if tok, ok := permissions.NewTokenStore(externalTokensDir()).ResolveToken(requestToken(r)); ok {
		return eventlog.TokenActor(tok.ID)
	}
	return ""
}
