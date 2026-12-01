package webui

// feed_test.go — /api/feed (порция 1): свежий снапшот → ok,
// старый → stale, отсутствующий → invalid без снапшота, без токена → 401.

import (
	"encoding/json"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/MaximShalankin/godpack/internal/statusfeed"
)

func feedGet(t *testing.T, srvURL, token string) (int, webFeedSnapshot) {
	t.Helper()
	req, err := http.NewRequest("GET", srvURL+"/api/feed", nil)
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("X-Tgtmux-Token", token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out webFeedSnapshot
	if resp.StatusCode == http.StatusOK {
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatal(err)
		}
	}
	return resp.StatusCode, out
}

func writeFeedSnapshot(t *testing.T, generatedAt time.Time) {
	t.Helper()
	snap := statusfeed.Snapshot{
		SchemaVersion: statusfeed.SchemaVersion,
		GeneratedAt:   generatedAt,
		Sessions: []statusfeed.SessionStatus{
			{SessionID: "alpha", State: statusfeed.StateWorking, StateSince: generatedAt},
		},
	}
	data, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(statusFeedPath(), data, 0644); err != nil {
		t.Fatal(err)
	}
}

func TestWebUIFeedEndpoint(t *testing.T) {
	s, ts := newTestWebUI(t)
	defer ts.Close()

	// Фикстура newTestWebUI уже пишет свежий снапшот → ok.
	code, out := feedGet(t, ts.URL, s.token)
	if code != http.StatusOK || out.Status != "ok" {
		t.Fatalf("fresh: code=%d status=%q reason=%q", code, out.Status, out.Reason)
	}
	if out.Snapshot == nil || len(out.Snapshot.Sessions) == 0 {
		t.Fatalf("fresh: snapshot missing: %+v", out)
	}

	// Старый снапшот → stale, но кадр отдаём.
	writeFeedSnapshot(t, time.Now().Add(-statusfeed.StaleAfter-5*time.Second))
	code, out = feedGet(t, ts.URL, s.token)
	if code != http.StatusOK || out.Status != "stale" {
		t.Fatalf("stale: code=%d status=%q", code, out.Status)
	}
	if out.Snapshot == nil {
		t.Fatal("stale: snapshot must be present (last valid frame)")
	}

	// Нет файла → invalid, снапшота нет.
	if err := os.Remove(statusFeedPath()); err != nil {
		t.Fatal(err)
	}
	code, out = feedGet(t, ts.URL, s.token)
	if code != http.StatusOK || out.Status != "invalid" {
		t.Fatalf("invalid: code=%d status=%q", code, out.Status)
	}
	if out.Snapshot != nil {
		t.Fatalf("invalid: snapshot must be nil, got %+v", out.Snapshot)
	}
	if out.Reason == "" {
		t.Fatal("invalid: reason expected")
	}

	// Без токена → 401.
	if code, _ = feedGet(t, ts.URL, ""); code != http.StatusUnauthorized {
		t.Fatalf("no token: code=%d, want 401", code)
	}

	// POST не поддерживается.
	req, _ := http.NewRequest("POST", ts.URL+"/api/feed", nil)
	req.Header.Set("X-Tgtmux-Token", s.token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("POST: code=%d, want 405", resp.StatusCode)
	}
}
