package webui

// schedule_scope_test.go — /api/schedule?session=… отдаёт только
// project-автоматики этого проекта; без параметра —
// owner-обзор всех.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	tconfig "github.com/MaximShalankin/godpack/internal/config"
)

func TestScheduleAPIFiltersBySession(t *testing.T) {
	home := isolateHome(t)
	cfg := &tconfig.Config{
		BotToken: "x", ChatID: 1, GroupID: -100,
		UI: tconfig.UIConfig{Enabled: true},
		Sessions: map[string]*tconfig.SessionInfo{
			"alpha": {TopicID: 1, Path: filepath.Join(home, "alpha")},
			"beta":  {TopicID: 2, Path: filepath.Join(home, "beta")},
		},
		Automations: []tconfig.Automation{
			{Name: "a", Enabled: true, Scope: tconfig.AutomationScopeProject, Project: "alpha",
				Trigger: tconfig.AutomationTrigger{Type: "time", At: "09:00"},
				Action:  tconfig.AutomationAction{Type: "inject", Session: "alpha", Prompt: "p"}},
			{Name: "b", Enabled: true, Scope: tconfig.AutomationScopeProject, Project: "beta",
				Trigger: tconfig.AutomationTrigger{Type: "time", At: "09:00"},
				Action:  tconfig.AutomationAction{Type: "inject", Session: "beta", Prompt: "p"}},
			{Name: "p", Enabled: true, Scope: tconfig.AutomationScopePersonal,
				Trigger: tconfig.AutomationTrigger{Type: "time", At: "09:00"},
				Action:  tconfig.AutomationAction{Type: "inject", Session: "alpha", Prompt: "p"}},
		},
	}
	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".godpack.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	srv, err := newWebUIServer(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.routes())
	t.Cleanup(ts.Close)

	get := func(path string) []webAutomation {
		t.Helper()
		resp, body := webReq(t, ts, http.MethodGet, path, "", srv.token, "", "")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s: status=%d body=%s", path, resp.StatusCode, body)
		}
		var out struct {
			Automations []webAutomation `json:"automations"`
		}
		if err := json.Unmarshal(body, &out); err != nil {
			t.Fatal(err)
		}
		return out.Automations
	}

	all := get("/api/schedule")
	if len(all) != 3 {
		t.Fatalf("all: %d, want 3", len(all))
	}
	alpha := get("/api/schedule?session=alpha")
	if len(alpha) != 1 || alpha[0].Name != "a" {
		t.Fatalf("alpha filter: %+v", alpha)
	}
	none := get("/api/schedule?session=missing")
	if len(none) != 0 {
		t.Fatalf("missing session must hide all: %+v", none)
	}
}
