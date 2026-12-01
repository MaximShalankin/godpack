package webui

// access_api.go — управление правами и внешними токенами из web UI
//:
//
//	GET /api/access политика + токены + опасные пины
//	POST /api/access изменение политики (Apply)
//	POST /api/access/tokens выпуск токена (секрет один раз)
//	DELETE /api/access/tokens/<id> отзыв токена
//
// Только owner-токен (s.authorize); изменения пишутся через UpdateConfig
// (единый писатель) и access.jsonl.

import (
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	tconfig "github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/paths"
	"github.com/MaximShalankin/godpack/internal/permissions"
)

type webToken struct {
	ID        string             `json:"id"`
	Label     string             `json:"label,omitempty"`
	CreatedAt time.Time          `json:"created_at"`
	Scopes    permissions.Scopes `json:"scopes"`
}

func (s *webUIServer) registerAccessRoutes(r webuiRouter) {
	r.Route("/api/access", s.handleAccess)
	r.Route("/api/access/", s.handleAccessRoute)
}

// accessTokenStore — ~/.godpack/tokens.
func accessTokenStore() *permissions.TokenStore {
	return permissions.NewTokenStore(filepath.Join(paths.Home(), ".godpack", "tokens"))
}

func accessTokenViews() []webToken {
	list, err := accessTokenStore().List()
	if err != nil {
		return nil
	}
	out := make([]webToken, 0, len(list))
	for _, t := range list {
		out = append(out, webToken{ID: t.ID, Label: t.Label, CreatedAt: t.CreatedAt, Scopes: t.Scopes})
	}
	return out
}

func (s *webUIServer) handleAccess(w http.ResponseWriter, r *http.Request) {
	if !s.authorize(w, r) {
		return
	}
	//: инвентарь токенов и политика — owner-only, даже на чтение.
	if !s.requireOwner(w, r) {
		return
	}
	switch r.Method {
	case http.MethodGet:
		cfg, err := s.config(false)
		if err != nil {
			writeAPIError(w, http.StatusInternalServerError, "config", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"permissions":     cfg.Permissions,
			"dangerous_pins":  dangerousPins(),
			"tokens":          accessTokenViews(),
			"default_agent":   permissions.AutonomyFull,
			"policy_document": "docs/compatibility.md",
		})
	case http.MethodPost:
		var body struct {
			Action   string `json:"action"`
			Project  string `json:"project"`
			Session  string `json:"session"`
			Pin      string `json:"pin"`
			Agent    string `json:"agent"`
			TimeoutS int    `json:"timeout_s"`
		}
		if !readJSONBody(w, r, &body) {
			return
		}
		var updated tconfig.PermissionsConfig
		err := updateConfig(func(cfg *tconfig.Config) error {
			if err := permissions.Apply(&cfg.Permissions, body.Action,
				body.Project, body.Session, body.Pin, body.Agent, body.TimeoutS); err != nil {
				return err
			}
			updated = cfg.Permissions
			return nil
		})
		rec := permissions.AccessRecord{
			Actor: "ui", Action: body.Action, Project: body.Project,
			Session: body.Session, Pin: body.Pin, OK: err == nil,
		}
		if err != nil {
			rec.Error = err.Error()
		}
		if aerr := permissions.AppendAccessAudit(paths.LogsJoin("access.jsonl"), rec); aerr != nil {
			logDebug("access audit: %v", aerr)
		}
		if err != nil {
			writeAPIError(w, http.StatusBadRequest, "invalid_policy", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "permissions": updated})
	default:
		s.methodNotAllowed(w, "GET, POST")
	}
}

func (s *webUIServer) handleAccessRoute(w http.ResponseWriter, r *http.Request) {
	if !s.authorize(w, r) {
		return
	}
	//: owner-only, как и handleAccess.
	if !s.requireOwner(w, r) {
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/api/access/")
	switch {
	case rest == "tokens":
		s.handleAccessTokenCreate(w, r)
	case strings.HasPrefix(rest, "tokens/"):
		s.handleAccessTokenRevoke(w, r, strings.TrimPrefix(rest, "tokens/"))
	default:
		http.NotFound(w, r)
	}
}

func (s *webUIServer) handleAccessTokenCreate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		s.methodNotAllowed(w, "POST")
		return
	}
	var body struct {
		Label    string   `json:"label"`
		Projects []string `json:"projects"`
		Pins     []string `json:"pins"`
		Role     string   `json:"role"` // "observer" — read-only web UI
	}
	if !readJSONBody(w, r, &body) {
		return
	}
	store := accessTokenStore()
	id := permissions.Slug(body.Label)
	if id == "" {
		writeAPIError(w, http.StatusBadRequest, "bad_request", "нужен label (латиницей) или id")
		return
	}
	for i := 2; i < 100; i++ {
		if _, err := store.Load(id); err != nil {
			break
		}
		id = permissions.Slug(body.Label) + "-" + strconv.Itoa(i)
	}
	tok, raw, err := store.Create(id, body.Label, permissions.Scopes{
		Projects: body.Projects, Pins: body.Pins,
	}, body.Role)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_token", err.Error())
		return
	}
	if aerr := permissions.AppendAccessAudit(paths.LogsJoin("access.jsonl"), permissions.AccessRecord{
		Actor: "ui", Action: "token_create", Detail: tok.ID, OK: true,
	}); aerr != nil {
		logDebug("access audit: %v", aerr)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "id": tok.ID, "token": raw, "created_at": tok.CreatedAt,
		"scopes": tok.Scopes, "role": tok.Role,
	})
}

func (s *webUIServer) handleAccessTokenRevoke(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodDelete {
		s.methodNotAllowed(w, "DELETE")
		return
	}
	if id == "" || strings.Contains(id, "/") {
		http.NotFound(w, r)
		return
	}
	err := accessTokenStore().Revoke(id)
	if err == nil {
		if aerr := permissions.AppendAccessAudit(paths.LogsJoin("access.jsonl"), permissions.AccessRecord{
			Actor: "ui", Action: "token_revoke", Detail: id, OK: true,
		}); aerr != nil {
			logDebug("access audit: %v", aerr)
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	}
	if os.IsNotExist(err) {
		writeAPIError(w, http.StatusNotFound, "not_found", "token not found")
		return
	}
	writeAPIError(w, http.StatusInternalServerError, "error", err.Error())
}
