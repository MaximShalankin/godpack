package webui

// observer_test.go —: observer-токен получает GET/HEAD,
// мутации — 403 с аудитом в event log; pins-API для observer закрыт
// (пустой pins-скоуп ≠ «все пины»); owner-контур неизменен.

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MaximShalankin/godpack/internal/eventlog"
	"github.com/MaximShalankin/godpack/internal/paths"
	"github.com/MaximShalankin/godpack/internal/permissions"
)

// makeObserver создаёт observer-токен в тестовом TokenStore (HOME
// изолирован newTestWebUI) и возвращает строку id.secret.
func makeObserverToken(t *testing.T, id string) string {
	t.Helper()
	store := permissions.NewTokenStore(filepath.Join(paths.Home(), ".godpack", "tokens"))
	_, raw, err := store.Create(id, "test observer", permissions.Scopes{}, permissions.RoleObserver)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestObserverReadOnly(t *testing.T) {
	srv, ts := newTestWebUI(t)
	observer := makeObserverToken(t, "cdo")

	// GET разрешён
	resp, body := webReq(t, ts, http.MethodGet, "/api/sessions", "", observer, "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/sessions: %d %s", resp.StatusCode, body)
	}
	var data map[string]any
	if err := json.Unmarshal(body, &data); err != nil {
		t.Fatalf("ответ не JSON: %v", err)
	}

	// GET событий сессии — разрешён
	sid := base64.RawURLEncoding.EncodeToString([]byte("alpha"))
	resp, body = webReq(t, ts, http.MethodGet, "/api/sessions/"+sid+"/events", "", observer, "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET events: %d %s", resp.StatusCode, body)
	}

	// Мутации — 403
	for _, p := range []string{
		"/api/sessions/" + sid + "/actions/pwd",
		"/api/sessions/" + sid + "/stop",
		"/api/settings",
	} {
		resp, body := webReq(t, ts, http.MethodPost, p, "{}", observer, "", "application/json")
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("POST %s: %d %s, ожидался 403", p, resp.StatusCode, body)
		}
	}
	resp, _ = webReq(t, ts, http.MethodDelete, "/api/access/x", "", observer, "", "")
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("DELETE: %d, ожидался 403", resp.StatusCode)
	}

	// owner-токен — полный доступ (мутация не 403)
	resp, _ = webReq(t, ts, http.MethodPost, "/api/sessions/"+sid+"/actions/pwd", "{}", srv.token, "", "application/json")
	if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusUnauthorized {
		t.Fatalf("owner POST: %d", resp.StatusCode)
	}

	// pins-API для observer закрыт
	resp, _ = webReq(t, ts, http.MethodGet, "/api/pins", "", observer, "", "")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("GET /api/pins observer: %d, ожидался 401", resp.StatusCode)
	}

	// аудит отказов — в event log: сессионные (alpha: pwd+stop) и
	// глобальные (_system: settings+access)
	lg := eventlog.New(filepath.Join(paths.Home(), ".godpack-logs", "events"))
	countDenies := func(session string) int {
		rr, err := lg.ReadTail(session, 100)
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, ev := range rr.Events {
			if ev.Type == eventlog.TypeAction && ev.Meta["verdict"] == "deny" {
				n++
			}
		}
		return n
	}
	if n := countDenies("alpha"); n != 2 {
		t.Fatalf("deny-событий у alpha: %d, ожидалось 2", n)
	}
	if n := countDenies(eventlog.SystemSession); n != 2 {
		t.Fatalf("deny-событий у _system: %d, ожидалось 2", n)
	}
}

func TestSessionFromAPIPath(t *testing.T) {
	sid := base64.RawURLEncoding.EncodeToString([]byte("alpha"))
	if got := sessionFromAPIPath("/api/sessions/" + sid + "/actions/pwd"); got != "alpha" {
		t.Fatalf("got %q", got)
	}
	if got := sessionFromAPIPath("/api/settings"); got != "" {
		t.Fatalf("non-session path: %q", got)
	}
	if got := sessionFromAPIPath("/api/sessions/!!!/events"); got != "" {
		t.Fatalf("bad sid: %q", got)
	}
}

func TestObserverDenyAuditThrottled(t *testing.T) {
	_, ts := newTestWebUI(t)
	observer := makeObserverToken(t, "spammer")
	sid := base64.RawURLEncoding.EncodeToString([]byte("alpha"))
	for i := 0; i < 3; i++ {
		resp, _ := webReq(t, ts, http.MethodPost, "/api/sessions/"+sid+"/actions/pwd", "{}", observer, "", "application/json")
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("POST #%d: %d", i, resp.StatusCode)
		}
	}
	lg := eventlog.New(filepath.Join(paths.Home(), ".godpack-logs", "events"))
	rr, err := lg.ReadTail("alpha", 100)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, ev := range rr.Events {
		if ev.Type == eventlog.TypeAction && ev.Meta["verdict"] == "deny" {
			n++
			//: субъект web-отказа — token:<id>.
			if got := ev.Meta["actor"]; got != "token:spammer" {
				t.Fatalf("actor=%v, want token:spammer", got)
			}
		}
	}
	if n != 1 {
		t.Fatalf("deny-событий: %d, want 1 (throttle)", n)
	}
}

// : GET / не содержит owner-токена ни для кого.
func TestIndexHasNoOwnerToken(t *testing.T) {
	srv, ts := newTestWebUI(t)
	for _, tok := range []string{"", srv.token, makeObserverToken(t, "peeker")} {
		req, err := http.NewRequest(http.MethodGet, ts.URL+"/", nil)
		if err != nil {
			t.Fatal(err)
		}
		if tok != "" {
			req.Header.Set("X-Godpack-Token", tok)
		}
		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body := make([]byte, 0)
		buf := make([]byte, 4096)
		for {
			n, err := resp.Body.Read(buf)
			body = append(body, buf[:n]...)
			if err != nil {
				break
			}
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET / (token=%q…): %d", tok[:4], resp.StatusCode)
		}
		if strings.Contains(string(body), srv.token) {
			t.Fatalf("GET / (token=%q…) содержит owner-токен — известная утечка", tok[:4])
		}
	}
}

// : observer не читает /api/access*, owner — читает.
func TestObserverAccessDenied(t *testing.T) {
	srv, ts := newTestWebUI(t)
	observer := makeObserverToken(t, "reader")
	for _, p := range []string{"/api/access", "/api/access/tokens"} {
		resp, body := webReq(t, ts, http.MethodGet, p, "", observer, "", "")
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("observer GET %s: %d %s, want 403", p, resp.StatusCode, body)
		}
	}
	resp, body := webReq(t, ts, http.MethodGet, "/api/access", "", srv.token, "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("owner GET /api/access: %d %s, want 200", resp.StatusCode, body)
	}
	// read-only контур цел: фида observer'у доступна
	resp, _ = webReq(t, ts, http.MethodGet, "/api/sessions", "", observer, "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("observer GET /api/sessions: %d", resp.StatusCode)
	}
}
