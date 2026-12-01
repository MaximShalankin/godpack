package webui

// permissions_api_test.go — ответ на pending-разрешение из web UI
//: маршрут, коды ошибок, principal by=web.

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/MaximShalankin/godpack/internal/eventlog"
	"github.com/MaximShalankin/godpack/internal/permissions"
)

func TestPermissionAnswerAPI(t *testing.T) {
	srv, ts := newTestWebUI(t)
	var gotID, gotDecision, gotBy string
	old := AnswerPermission
	AnswerPermission = func(id, decision, by string) (PermissionAnswer, error) {
		gotID, gotDecision, gotBy = id, decision, by
		switch id {
		case "p_ok":
			return PermissionAnswer{ID: id, Session: "demo", Status: "answered", Decision: decision}, nil
		case "p_missing":
			return PermissionAnswer{}, permissions.ErrPendingNotFound
		case "p_stale":
			return PermissionAnswer{}, permissions.ErrPendingStale
		case "p_closed":
			return PermissionAnswer{}, permissions.ErrPendingClosed
		case "p_gone":
			return PermissionAnswer{}, permissions.ErrPendingExpired
		default:
			return PermissionAnswer{}, errors.New("boom")
		}
	}
	t.Cleanup(func() { AnswerPermission = old })

	resp, body := webReq(t, ts, http.MethodPost, "/api/permissions/p_ok/answer",
		`{"decision":"allow"}`, srv.token, "", "application/json")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("ok: %d %s", resp.StatusCode, body)
	}
	if gotID != "p_ok" || gotDecision != "allow" || gotBy != "web" {
		t.Fatalf("seam: %s/%s/%s", gotID, gotDecision, gotBy)
	}

	if resp, _ := webReq(t, ts, http.MethodPost, "/api/permissions/p_ok/answer",
		`{"decision":"maybe"}`, srv.token, "", "application/json"); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad decision: %d", resp.StatusCode)
	}
	if resp, _ := webReq(t, ts, http.MethodPost, "/api/permissions/p_missing/answer",
		`{"decision":"allow"}`, srv.token, "", "application/json"); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("missing: %d", resp.StatusCode)
	}
	if resp, _ := webReq(t, ts, http.MethodPost, "/api/permissions/p_stale/answer",
		`{"decision":"allow"}`, srv.token, "", "application/json"); resp.StatusCode != http.StatusConflict {
		t.Fatalf("stale: %d", resp.StatusCode)
	}
	if resp, _ := webReq(t, ts, http.MethodPost, "/api/permissions/p_closed/answer",
		`{"decision":"deny"}`, srv.token, "", "application/json"); resp.StatusCode != http.StatusConflict {
		t.Fatalf("closed: %d", resp.StatusCode)
	}
	if resp, _ := webReq(t, ts, http.MethodPost, "/api/permissions/p_gone/answer",
		`{"decision":"allow"}`, srv.token, "", "application/json"); resp.StatusCode != http.StatusGone {
		t.Fatalf("gone: %d", resp.StatusCode)
	}
	if resp, _ := webReq(t, ts, http.MethodPost, "/api/permissions/p_ok/answer",
		`{"decision":"allow"}`, "", "", "application/json"); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("без токена: %d", resp.StatusCode)
	}
	if resp, _ := webReq(t, ts, http.MethodGet, "/api/permissions/p_ok/answer",
		"", srv.token, "", ""); resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("GET: %d", resp.StatusCode)
	}
}

func TestSessionDetailIncludesPermissions(t *testing.T) {
	srv, ts := newTestWebUI(t)
	old := ListPermissions
	ListPermissions = func(session string) ([]PermissionPending, error) {
		if session != "alpha" {
			return nil, nil
		}
		return []PermissionPending{{
			ID: "p_1", Session: "alpha", Tool: "Bash",
			Summary: "git status", CreatedAt: time.Now().Add(-2 * time.Minute), Stale: true,
		}}, nil
	}
	t.Cleanup(func() { ListPermissions = old })

	sid := eventlog.SID("alpha")
	resp, body := webReq(t, ts, http.MethodGet, "/api/sessions/"+sid, "", srv.token, "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("detail: %d %s", resp.StatusCode, body)
	}
	var got struct {
		Permissions []struct {
			ID      string `json:"id"`
			Tool    string `json:"tool"`
			Summary string `json:"summary"`
			Stale   bool   `json:"stale"`
			AgeS    int    `json:"age_s"`
		} `json:"permissions"`
	}
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Permissions) != 1 || got.Permissions[0].ID != "p_1" ||
		got.Permissions[0].Tool != "Bash" || !got.Permissions[0].Stale ||
		got.Permissions[0].AgeS < 60 {
		t.Fatalf("permissions: %+v", got.Permissions)
	}

	resp, app := webReq(t, ts, http.MethodGet, "/app.js", "", srv.token, "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("app.js: %d", resp.StatusCode)
	}
	for _, needle := range []string{"function renderPendingPermissions", "function submitPermissionAnswer", "pending-perms"} {
		if !strings.Contains(string(app), needle) {
			t.Errorf("app.js: нет %s", needle)
		}
	}
}
