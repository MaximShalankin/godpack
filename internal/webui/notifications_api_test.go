package webui

// notifications_api_test.go — лента исходящих уведомлений:
// агрегация telegram_sent по всем сессиям, сортировка по времени и
// session-фильтр. Журналы пишутся через eventlog.Default → HOME изолирован
// (isolateHome внутри newTestWebUI).

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/MaximShalankin/godpack/internal/eventlog"
)

func TestNotificationsFeed(t *testing.T) {
	srv, ts := newTestWebUI(t)

	lg, err := eventlog.Default()
	if err != nil {
		t.Fatalf("eventlog: %v", err)
	}
	now := time.Now()
	for i, sess := range []string{"alpha", "beta"} {
		for j := 0; j < 3; j++ {
			ev := eventlog.Event{
				TS:     now.Add(-time.Duration(i*3+j+1) * time.Minute),
				Source: eventlog.SourceTelegram,
				Type:   eventlog.TypeTelegramSent,
				Text:   "тестовое уведомление",
				Meta:   map[string]any{"topic": float64(42 + j), "chars": float64(10)},
			}
			if _, err := lg.Append(sess, ev); err != nil {
				t.Fatalf("append: %v", err)
			}
		}
	}

	get := func(q string) []notificationItem {
		t.Helper()
		resp, body := webReq(t, ts, http.MethodGet, "/api/notifications"+q, "", srv.token, "", "")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s: %d %s", q, resp.StatusCode, body)
		}
		var out struct {
			Notifications []notificationItem `json:"notifications"`
		}
		if err := json.Unmarshal(body, &out); err != nil {
			t.Fatalf("json: %v", err)
		}
		return out.Notifications
	}

	all := get("")
	if len(all) != 6 {
		t.Fatalf("ожидал 6 уведомлений, получил %d", len(all))
	}
	for i := 1; i < len(all); i++ {
		if all[i-1].TS.Before(all[i].TS) {
			t.Fatalf("лента не отсортирована по убыванию времени: %v < %v", all[i-1].TS, all[i].TS)
		}
	}
	if all[0].TopicID == 0 {
		t.Error("meta (topic) не прочитана")
	}

	only := get("?session=beta")
	if len(only) != 3 {
		t.Fatalf("session-фильтр: ожидал 3, получил %d", len(only))
	}
	for _, it := range only {
		if it.Session != "beta" {
			t.Fatalf("чужая сессия в фильтре: %s", it.Session)
		}
	}

	if got := get("?limit=2"); len(got) != 2 {
		t.Fatalf("limit: ожидал 2, получил %d", len(got))
	}
}
