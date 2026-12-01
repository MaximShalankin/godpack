package webui

// pins_tokens_test.go — внешние токены: резолв principal
// external:<id> в /api/pins*, скоупы пинов/проектов, запрет управления
// проводами и чужих подписок.

import (
	"bufio"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MaximShalankin/godpack/internal/paths"
	"github.com/MaximShalankin/godpack/internal/permissions"
	"github.com/MaximShalankin/godpack/internal/pins"
)

func TestPinsExternalTokenScopes(t *testing.T) {
	srv, ts, _ := newPinsTestServer(t)
	store := permissions.NewTokenStore(filepath.Join(paths.Home(), ".godpack", "tokens"))
	_, raw, err := store.Create("ext", "external test", permissions.Scopes{
		Projects: []string{"demo"},
		Pins:     []string{"out.notify.text", "in.agent.event", "in.session.state"},
	}, "")
	if err != nil {
		t.Fatal(err)
	}

	// Владелец по-прежнему проходит.
	resp, body := pinsReq(t, ts, http.MethodPost, "/api/pins/call/out.notify.text",
		`{"text":"hi","project":"demo"}`, srv.token)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("owner call: %d %s", resp.StatusCode, body)
	}

	// Внешний токен: разрешённый пин/проект.
	resp, body = pinsReq(t, ts, http.MethodPost, "/api/pins/call/out.notify.text",
		`{"text":"hi","project":"demo"}`, raw)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("external call: %d %s", resp.StatusCode, body)
	}

	// Проект вне скоупа — 403.
	resp, body = pinsReq(t, ts, http.MethodPost, "/api/pins/call/out.notify.text",
		`{"text":"hi","project":"other"}`, raw)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("external чужой проект: %d %s", resp.StatusCode, body)
	}

	// Эмит разрешённого пина — 200; пин вне скоупа — 403.
	resp, body = pinsReq(t, ts, http.MethodPost, "/api/pins/emit/in.agent.event",
		`{"event":"turn_end","project":"demo"}`, raw)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("external emit: %d %s", resp.StatusCode, body)
	}
	resp, body = pinsReq(t, ts, http.MethodPost, "/api/pins/emit/in.sessions.snapshot",
		`{"sessions":[],"project":"demo"}`, raw)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("external emit вне скоупа: %d %s", resp.StatusCode, body)
	}

	// Подписка на пин вне скоупа — 403.
	resp, body = pinsReq(t, ts, http.MethodGet, "/api/pins/stream?pin=in.sessions.snapshot", "", raw)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("external stream вне скоупа: %d %s", resp.StatusCode, body)
	}

	// Управление проводами — только владелец.
	resp, body = pinsReq(t, ts, http.MethodGet, "/api/pins/wires", "", raw)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("external wires: %d %s", resp.StatusCode, body)
	}

	// Неизвестный токен — 401.
	resp, _ = pinsReq(t, ts, http.MethodGet, "/api/pins", "", "nope.deadbeef")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unknown token: %d", resp.StatusCode)
	}
}

// TestPinsExternalTokenStream — внешний токен с пином в скоупе получает
// SSE state-пина (первый кадр snapshot).
func TestPinsExternalTokenStream(t *testing.T) {
	_, ts, bus := newPinsTestServer(t)
	store := permissions.NewTokenStore(filepath.Join(paths.Home(), ".godpack", "tokens"))
	_, raw, err := store.Create("extstream", "", permissions.Scopes{
		Pins: []string{"in.session.state"},
	}, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bus.Emit(pins.Event{Pin: "in.session.state", Payload: map[string]any{"state": "busy"}}); err != nil {
		t.Fatal(err)
	}

	req, err := http.NewRequest(http.MethodGet, ts.URL+"/api/pins/stream?pin=in.session.state", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Godpack-Token", raw)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("stream: %d", resp.StatusCode)
	}
	sc := bufio.NewScanner(resp.Body)
	for sc.Scan() {
		if strings.HasPrefix(sc.Text(), "event: snapshot") {
			return
		}
	}
	t.Fatalf("snapshot не пришёл: %v", sc.Err())
}
