package webui

//: градация бэкендов «провайдер → модель» в web UI — выбор
// адреса "qwen/flash" первый класс: /api/sessions и /api/settings отдают
// плоский список адресов + дерево backend_models; rich-строка сессии
// показывает полный путь.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	tconfig "github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/statusfeed"
)

func newBackendModelsWebUI(t *testing.T) (*webUIServer, *httptest.Server) {
	t.Helper()
	home := isolateHome(t)
	cfg := &tconfig.Config{
		BotToken:       "x",
		ChatID:         1,
		UI:             tconfig.UIConfig{Enabled: true},
		DefaultBackend: "qwen",
		Backends: map[string]map[string]string{
			"qwen": {"ANTHROPIC_BASE_URL": "https://qwen.example", "ANTHROPIC_AUTH_TOKEN": "secret", "ANTHROPIC_MODEL": "qwen3.7-plus"},
			"glm":  {"ANTHROPIC_BASE_URL": "https://glm.example", "ANTHROPIC_MODEL": "glm-5.1"},
		},
		BackendModels: map[string]map[string]map[string]string{
			"qwen": {
				"flash": {"ANTHROPIC_MODEL": "qwen3.8-flash"},
				"max":   {"ANTHROPIC_MODEL": "qwen3.8-max"},
			},
		},
		Sessions: map[string]*tconfig.SessionInfo{
			"alpha": {TopicID: 1, Path: filepath.Join(home, "alpha"), Backend: "qwen/flash"},
		},
	}
	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".godpack.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	snap := statusfeed.Snapshot{SchemaVersion: 1, GeneratedAt: time.Now()}
	snapData, _ := json.Marshal(snap)
	if err := os.WriteFile(statusFeedPath(), snapData, 0644); err != nil {
		t.Fatal(err)
	}
	srv, err := newWebUIServer(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.routes())
	t.Cleanup(ts.Close)
	return srv, ts
}

func TestWebUIBackendModelsTree(t *testing.T) {
	srv, ts := newBackendModelsWebUI(t)

	resp, body := webReq(t, ts, http.MethodGet, "/api/sessions", "", srv.token, "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	var list struct {
		Backends       []string            `json:"backends"`
		BackendModels  map[string][]string `json:"backend_models"`
		DefaultBackend string              `json:"default_backend"`
		Sessions       []struct {
			Session string `json:"session"`
			Backend string `json:"backend"`
		} `json:"sessions"`
	}
	if err := json.Unmarshal(body, &list); err != nil {
		t.Fatalf("unmarshal: %v\n%s", err, body)
	}
	want := []string{"glm", "qwen", "qwen/flash", "qwen/max"}
	if len(list.Backends) != len(want) {
		t.Fatalf("backends = %v, want %v", list.Backends, want)
	}
	for i := range want {
		if list.Backends[i] != want[i] {
			t.Fatalf("backends = %v, want %v", list.Backends, want)
		}
	}
	if got := list.BackendModels["qwen"]; len(got) != 2 || got[0] != "flash" || got[1] != "max" {
		t.Errorf("backend_models[qwen] = %v", got)
	}
	if len(list.Sessions) != 1 || list.Sessions[0].Backend != "qwen/qwen3.8-flash" {
		// подпись до уровня модели (решение владельца 2026-11-30):
		// "qwen/flash" → "qwen/qwen3.8-flash"
		t.Errorf("session backend = %#v, want qwen/qwen3.8-flash", list.Sessions)
	}

	// /api/settings: тот же плоский список + дерево
	resp, body = webReq(t, ts, http.MethodGet, "/api/settings", "", srv.token, "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("settings status = %d", resp.StatusCode)
	}
	var settings struct {
		Backends      []string            `json:"backends"`
		BackendModels map[string][]string `json:"backend_models"`
	}
	if err := json.Unmarshal(body, &settings); err != nil {
		t.Fatal(err)
	}
	if len(settings.Backends) != 4 || settings.Backends[2] != "qwen/flash" {
		t.Errorf("settings backends = %v", settings.Backends)
	}
	if got := settings.BackendModels["qwen"]; len(got) != 2 {
		t.Errorf("settings backend_models[qwen] = %v", got)
	}
}

func TestWebUISettingsDefaultBackendModelAccepted(t *testing.T) {
	srv, ts := newBackendModelsWebUI(t)

	set := func(v string) (*http.Response, []byte) {
		payload, _ := json.Marshal(map[string]any{"default_backend": v})
		return webReq(t, ts, http.MethodPost, "/api/settings", string(payload), srv.token, "", "application/json")
	}

	resp, body := set("qwen/flash")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("qwen/flash rejected: %d %s", resp.StatusCode, body)
	}
	resp, body = set("qwen/turbo")
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("unknown alias should be 400, got %d %s", resp.StatusCode, body)
	}
}
