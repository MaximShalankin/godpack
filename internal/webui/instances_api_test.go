package webui

import (
	"encoding/json"
	"net/http"
	"testing"

	tconfig "github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/instances"
)

func TestInstancesAPIListAndRequest(t *testing.T) {
	srv, ts := newTestWebUI(t)

	resp, body := webReq(t, ts, http.MethodGet, "/api/instances", "", srv.token, "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/instances: %d %s", resp.StatusCode, body)
	}
	var all map[string]any
	if err := json.Unmarshal(body, &all); err != nil {
		t.Fatalf("GET body: %v (%s)", err, body)
	}

	payload := `{"parent_session":"alpha","reason":"web test","ref":"HEAD","zones":{"write":["alpha-zone"]}}`
	resp, body = webReq(t, ts, http.MethodPost, "/api/instances", payload, srv.token, "", "application/json")
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("POST /api/instances: %d %s", resp.StatusCode, body)
	}
	var created struct {
		Project string `json:"project"`
		ID      string `json:"id"`
		Status  string `json:"status"`
	}
	if err := json.Unmarshal(body, &created); err != nil {
		t.Fatal(err)
	}
	if created.Project != "alpha" || created.ID != "i001" || created.Status != instances.StatusRequested {
		t.Fatalf("created = %+v", created)
	}

	resp, body = webReq(t, ts, http.MethodGet, "/api/instances?project=alpha", "", srv.token, "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET project: %d %s", resp.StatusCode, body)
	}
	var st instances.State
	if err := json.Unmarshal(body, &st); err != nil {
		t.Fatal(err)
	}
	if st.Next != 2 || st.Instances["i001"] == nil {
		t.Fatalf("state = %+v", st)
	}
	if st.Instances["i001"].ParentSession != "alpha" || st.Instances["i001"].Reason != "web test" {
		t.Fatalf("instance = %+v", st.Instances["i001"])
	}
}

func TestInstancesAPIOpenModeNeedsNoZones(t *testing.T) {
	srv, ts := newTestWebUI(t)
	payload := `{"parent_session":"alpha","reason":"open web","ref":"HEAD"}`
	resp, body := webReq(t, ts, http.MethodPost, "/api/instances", payload, srv.token, "", "application/json")
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("open POST without zones: %d %s", resp.StatusCode, body)
	}
}

func TestInstancesAPIGuardedModeRequiresZones(t *testing.T) {
	srv, ts := newTestWebUI(t)
	old := CurrentConfig
	CurrentConfig = func() *tconfig.Config {
		return &tconfig.Config{
			Sessions: map[string]*tconfig.SessionInfo{"alpha": {Path: "/tmp"}},
			Instance: tconfig.InstanceConfig{Mode: "guarded"},
		}
	}
	t.Cleanup(func() { CurrentConfig = old })

	payload := `{"parent_session":"alpha","reason":"guarded web","ref":"HEAD"}`
	resp, body := webReq(t, ts, http.MethodPost, "/api/instances", payload, srv.token, "", "application/json")
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("guarded POST without zones: %d %s", resp.StatusCode, body)
	}
}

func TestInstancesAPIRequiresToken(t *testing.T) {
	_, ts := newTestWebUI(t)
	resp, body := webReq(t, ts, http.MethodGet, "/api/instances", "", "", "", "")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("no token: %d %s", resp.StatusCode, body)
	}
}
