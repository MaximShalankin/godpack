package webui

// access_api_test.go — управление правами из web UI:
// чтение политики, Apply-действия, выпуск/отзыв внешних токенов.

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/MaximShalankin/godpack/internal/permissions"
)

func TestAccessAPIPolicy(t *testing.T) {
	srv, ts := newTestWebUI(t)
	oldDanger := DangerousPins
	DangerousPins = func() []string { return []string{"out.shell.exec"} }
	t.Cleanup(func() { DangerousPins = oldDanger })

	resp, body := webReq(t, ts, http.MethodGet, "/api/access", "", srv.token, "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get: %d %s", resp.StatusCode, body)
	}
	var got struct {
		Permissions struct {
			Projects map[string]struct {
				Agent struct {
					Autonomy string `json:"autonomy"`
				} `json:"agent"`
			} `json:"projects"`
		} `json:"permissions"`
		Dangerous []string `json:"dangerous_pins"`
	}
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Dangerous) != 1 || got.Dangerous[0] != "out.shell.exec" {
		t.Fatalf("dangerous: %v", got.Dangerous)
	}

	resp, body = webReq(t, ts, http.MethodPost, "/api/access",
		`{"action":"set_agent","project":"demo","agent":"gated","timeout_s":300}`,
		srv.token, "", "application/json")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("set_agent: %d %s", resp.StatusCode, body)
	}
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	if got.Permissions.Projects["demo"].Agent.Autonomy != "gated" {
		t.Fatalf("policy: %+v", got.Permissions.Projects)
	}

	resp, body = webReq(t, ts, http.MethodPost, "/api/access",
		`{"action":"grant","project":"demo","pin":"out.shell.exec"}`,
		srv.token, "", "application/json")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("grant: %d %s", resp.StatusCode, body)
	}

	resp, _ = webReq(t, ts, http.MethodPost, "/api/access",
		`{"action":"set_agent","project":"demo","agent":"gate"}`,
		srv.token, "", "application/json")
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad agent: %d", resp.StatusCode)
	}
	resp, _ = webReq(t, ts, http.MethodGet, "/api/access", "", "", "", "")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("без токена: %d", resp.StatusCode)
	}
}

func TestAccessAPITokens(t *testing.T) {
	srv, ts := newTestWebUI(t)

	// Создание: секрет показывается один раз.
	resp, body := webReq(t, ts, http.MethodPost, "/api/access/tokens",
		`{"label":"Slack bridge","projects":["demo"],"pins":["out.notify.text"]}`,
		srv.token, "", "application/json")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("create token: %d %s", resp.StatusCode, body)
	}
	var created struct {
		Token  string             `json:"token"`
		ID     string             `json:"id"`
		Scopes permissions.Scopes `json:"scopes"`
	}
	if err := json.Unmarshal(body, &created); err != nil {
		t.Fatal(err)
	}
	if created.ID != "slack-bridge" || created.Token == "" || len(created.Scopes.Pins) != 1 {
		t.Fatalf("created: %+v", created)
	}
	prim, ok := accessTokenStore().Resolve(created.Token)
	if !ok || prim.ID != "slack-bridge" || prim.Kind != "external" {
		t.Fatalf("resolve: %+v ok=%v", prim, ok)
	}

	// Список содержит токен; секрета в нём нет.
	resp, body = webReq(t, ts, http.MethodGet, "/api/access", "", srv.token, "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get: %d", resp.StatusCode)
	}
	var access struct {
		Tokens []webToken `json:"tokens"`
	}
	if err := json.Unmarshal(body, &access); err != nil {
		t.Fatal(err)
	}
	if len(access.Tokens) != 1 || access.Tokens[0].ID != "slack-bridge" {
		t.Fatalf("tokens: %+v", access.Tokens)
	}
	if strings.Contains(string(body), created.Token) {
		t.Fatal("секрет токена попал в ответ списка")
	}

	// Отзыв.
	resp, body = webReq(t, ts, http.MethodDelete, "/api/access/tokens/slack-bridge", "", srv.token, "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("revoke: %d %s", resp.StatusCode, body)
	}
	if _, ok := accessTokenStore().Resolve(created.Token); ok {
		t.Fatal("отозванный токен резолвится")
	}
	resp, _ = webReq(t, ts, http.MethodDelete, "/api/access/tokens/slack-bridge", "", srv.token, "", "")
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("повторный revoke: %d", resp.StatusCode)
	}
}

func TestAccessUIAssets(t *testing.T) {
	srv, ts := newTestWebUI(t)
	resp, page := webReq(t, ts, http.MethodGet, "/", "", srv.token, "", "")
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(page), `id="settings-access"`) {
		t.Fatalf("index: status=%d", resp.StatusCode)
	}
	resp, app := webReq(t, ts, http.MethodGet, "/app.js", "", srv.token, "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("app.js: %d", resp.StatusCode)
	}
	for _, needle := range []string{"function renderAccessSettings", "function accessApply", "function accessCreateToken"} {
		if !strings.Contains(string(app), needle) {
			t.Errorf("app.js: нет %s", needle)
		}
	}
}
