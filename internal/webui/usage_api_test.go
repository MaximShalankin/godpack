package webui

// usage_api_test.go — GET /api/usage (E5): агрегат за окно
// и 400 на неизвестное окно.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	tconfig "github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/usage"
)

func TestUsageAPIReturnsReport(t *testing.T) {
	isolateHome(t)
	now := time.Now()
	if err := usage.Append(usage.Record{
		TS: now, Project: "alpha", Backend: "ds", Model: "m", MsgID: "m1",
		In: 100, CacheRead: 200, Out: 10,
	}); err != nil {
		t.Fatal(err)
	}
	srv, err := newWebUIServer(&tconfig.Config{UI: tconfig.UIConfig{Enabled: true}})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.routes())
	t.Cleanup(ts.Close)

	resp, body := webReq(t, ts, http.MethodGet, "/api/usage?window=today", "", srv.token, "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status=%d body=%s", resp.StatusCode, body)
	}
	var rep usage.Report
	if err := json.Unmarshal(body, &rep); err != nil {
		t.Fatal(err)
	}
	if len(rep.Items) != 1 || rep.Items[0].Project != "alpha" || rep.Items[0].Calls != 1 || rep.Items[0].In != 100 {
		t.Fatalf("report=%+v", rep)
	}

	resp, body = webReq(t, ts, http.MethodGet, "/api/usage?window=week", "", srv.token, "", "")
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("unknown window: status=%d body=%s", resp.StatusCode, body)
	}
}
