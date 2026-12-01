package webui

// pins_transport_test.go — транспортные границы /api/pins* (
// T2): размер тела, Origin/Host, 401.

import (
	"net/http"
	"strings"
	"testing"
)

func TestPinsEmitBodyTooLarge(t *testing.T) {
	srv, ts, _ := newPinsTestServer(t)
	body := `{"event":"turn_end","raw":"` + strings.Repeat("a", (1<<20)+10) + `"}`
	resp, raw := pinsReq(t, ts, http.MethodPost, "/api/pins/emit/in.agent.event", body, srv.token)
	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("status=%d body=%.120s", resp.StatusCode, raw)
	}
}

func TestPinsOriginRejected(t *testing.T) {
	srv, ts, _ := newPinsTestServer(t)
	req, err := http.NewRequest(http.MethodPost, ts.URL+"/api/pins/call/out.notify.text",
		strings.NewReader(`{"text":"hi"}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Godpack-Token", srv.token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://evil.example")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("status=%d, want 403", resp.StatusCode)
	}
}

func TestPinsNoTokenUnauthorized(t *testing.T) {
	_, ts, _ := newPinsTestServer(t)
	resp, _ := pinsReq(t, ts, http.MethodGet, "/api/pins", "", "")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status=%d", resp.StatusCode)
	}
}

// TestPinsMutationRateLimited — token bucket мутаций: 120/10s, затем 429.
func TestPinsMutationRateLimited(t *testing.T) {
	srv, ts, _ := newPinsTestServer(t)
	body := `{"event":"turn_end"}`
	for i := 0; i < 120; i++ {
		resp, raw := pinsReq(t, ts, http.MethodPost, "/api/pins/emit/in.agent.event", body, srv.token)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("запрос %d: status=%d body=%.80s", i, resp.StatusCode, raw)
		}
	}
	resp, _ := pinsReq(t, ts, http.MethodPost, "/api/pins/emit/in.agent.event", body, srv.token)
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("121-й запрос: status=%d, want 429", resp.StatusCode)
	}
}
