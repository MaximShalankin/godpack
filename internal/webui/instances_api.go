package webui

// instances_api.go — web API control plane экземпляров.
// GET /api/instances?project=P — состояние проекта (без project — все).
// POST /api/instances — enqueue instance.requested; создаёт
// listener-воркер (outbox), не этот запрос.

import (
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/MaximShalankin/godpack/internal/instances"
	"github.com/MaximShalankin/godpack/internal/paths"
)

type instanceRequestPayload struct {
	Project       string `json:"project"`
	ParentSession string `json:"parent_session"`
	Ref           string `json:"ref"`
	Reason        string `json:"reason"`
	RequestID     string `json:"request_id"`
	CrossSession  string `json:"cross_session"`
	//: ручки ребёнка (пусто = наследование parent).
	Backend   string `json:"backend"`
	Harness   string `json:"harness"`
	MaxTokens int64  `json:"max_tokens"`
	Zones     struct {
		Write []string `json:"write"`
		Read  []string `json:"read"`
		Full  bool     `json:"full"`
	} `json:"zones"`
}

func (s *webUIServer) handleInstances(w http.ResponseWriter, r *http.Request) {
	if !s.authorize(w, r) {
		return
	}
	svc := instances.NewService(paths.Home())
	switch r.Method {
	case http.MethodGet:
		project := strings.TrimSpace(r.URL.Query().Get("project"))
		if project == "" {
			projects, err := svc.Projects()
			if err != nil {
				writeAPIError(w, http.StatusInternalServerError, "registry", err.Error())
				return
			}
			all := map[string]instances.State{}
			for _, p := range projects {
				st, err := svc.List(p)
				if err != nil {
					writeAPIError(w, http.StatusInternalServerError, "registry", fmt.Sprintf("%s: %v", p, err))
					return
				}
				all[p] = st
			}
			writeJSON(w, http.StatusOK, map[string]any{"projects": all})
			return
		}
		st, err := svc.List(project)
		if err != nil {
			writeAPIError(w, http.StatusInternalServerError, "registry", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, st)

	case http.MethodPost:
		var p instanceRequestPayload
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024)).Decode(&p); err != nil {
			writeAPIError(w, http.StatusBadRequest, "bad_json", err.Error())
			return
		}
		cfg, err := s.config(false)
		if err != nil {
			writeAPIError(w, http.StatusInternalServerError, "config", err.Error())
			return
		}
		if p.ParentSession == "" {
			writeAPIError(w, http.StatusBadRequest, "parent_session", "parent_session is required")
			return
		}
		parent := cfg.Sessions[p.ParentSession]
		if parent == nil || parent.Path == "" {
			writeAPIError(w, http.StatusBadRequest, "parent_session", "unknown parent session")
			return
		}
		project := strings.TrimSpace(p.Project)
		if project == "" {
			project = filepath.Base(parent.Path)
		}
		if strings.Contains(project, "--") {
			writeAPIError(w, http.StatusBadRequest, "project", "spawn only from mother project")
			return
		}
		ref := strings.TrimSpace(p.Ref)
		if ref == "" {
			ref = "HEAD"
		}
		reason := strings.TrimSpace(p.Reason)
		if reason == "" {
			reason = "web"
		}
		if len(p.Zones.Write) == 0 && cfg.InstanceMode() != "open" {
			writeAPIError(w, http.StatusBadRequest, "zones", "zones.write is required in guarded mode")
			return
		}
		cross := p.CrossSession
		if cross == "" {
			cross = cfg.InstanceCrossSession()
		}
		// Заявка идёт через out.instance.request: тот же
		// реестр, но единственный диспетчерский путь.
		id, err := requestInstance(instances.Request{
			Project:       project,
			Actor:         "web",
			Reason:        reason,
			Ref:           ref,
			RequestID:     p.RequestID,
			ParentSession: p.ParentSession,
			ParentPath:    parent.Path,
			Zones:         instances.Zones{Write: p.Zones.Write, Read: p.Zones.Read, Full: p.Zones.Full, CrossSession: cross},
			Backend:       strings.TrimSpace(p.Backend),
			Harness:       strings.TrimSpace(p.Harness),
			MaxTokens:     positiveInt64Ptr(p.MaxTokens),
			CrossSession:  cross,
		})
		if err != nil {
			writeAPIError(w, http.StatusInternalServerError, "registry", err.Error())
			return
		}
		writeJSON(w, http.StatusAccepted, map[string]any{
			"project": project, "id": id, "status": instances.StatusRequested,
		})

	default:
		s.methodNotAllowed(w, "GET, POST")
	}
}

// positiveInt64Ptr — >0 → указатель, иначе nil (не задано).
func positiveInt64Ptr(v int64) *int64 {
	if v <= 0 {
		return nil
	}
	return &v
}
