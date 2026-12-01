package webui

// automation_schema_api.go — контракт automation.action для агентов и
// web UI (slice 1). Схема генерируется из Go-типов.

import (
	"net/http"

	aschema "github.com/MaximShalankin/godpack/internal/automation/schema"
)

func (s *webUIServer) handleAutomationSchemaAPI(w http.ResponseWriter, r *http.Request) {
	if !s.authorize(w, r) {
		return
	}
	if r.Method != http.MethodGet {
		s.methodNotAllowed(w, "GET")
		return
	}
	writeJSON(w, http.StatusOK, aschema.ActionSchema())
}
