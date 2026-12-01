package webui

// automation_schema_api_test.go — /api/automations/schema (
// slice 1): контракт отдаётся без web UI, с owner-токеном.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	aschema "github.com/MaximShalankin/godpack/internal/automation/schema"
	tconfig "github.com/MaximShalankin/godpack/internal/config"
)

func TestAutomationSchemaAPI(t *testing.T) {
	isolateHome(t)
	srv, err := newWebUIServer(&tconfig.Config{UI: tconfig.UIConfig{Enabled: true}})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.routes())
	t.Cleanup(ts.Close)

	resp, body := webReq(t, ts, http.MethodGet, "/api/automations/schema", "", srv.token, "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status=%d body=%s", resp.StatusCode, body)
	}
	var got aschema.Schema
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	if got.Version != aschema.Version || got.Name != "automation.action" || len(got.Fields) == 0 {
		t.Fatalf("schema=%+v", got)
	}
}
