package webui

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tconfig "github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/permissions"
	"github.com/MaximShalankin/godpack/internal/pins"
)

func newPinsTestServer(t *testing.T) (*webUIServer, *httptest.Server, *pins.Bus) {
	t.Helper()
	isolateHome(t)
	cfg := &tconfig.Config{
		BotToken: "x", ChatID: 1, GroupID: -100, Enabled: false,
		DefaultBackend: "ds",
		Backends:       map[string]map[string]string{"ds": {}},
		Sessions:       map[string]*tconfig.SessionInfo{},
	}
	reg := pins.NewRegistry()
	reg.Register(pins.Descriptor{
		ID: "in.agent.event", Kind: pins.KindIn, Mode: pins.ModeEvent, Title: "agent",
		Schemas: pins.Schemas{Payload: &pins.Schema{
			Type: "object", Required: []string{"event"},
			Properties: map[string]*pins.Schema{
				"event": {Type: "string"},
				"tool":  {Type: "string"},
			},
		}},
	})
	reg.Register(pins.Descriptor{
		ID: "in.session.state", Kind: pins.KindIn, Mode: pins.ModeState, Title: "state",
	})
	reg.Register(pins.Descriptor{
		ID: "in.sessions.snapshot", Kind: pins.KindIn, Mode: pins.ModeState, Title: "snapshot",
		Schemas: pins.Schemas{Payload: &pins.Schema{
			Type: "object", Required: []string{"sessions"},
			Properties: map[string]*pins.Schema{
				"sessions": {Type: "array", Items: &pins.Schema{Type: "object"}},
				"at":       {Type: "string"},
			},
		}},
	})
	reg.Register(pins.Descriptor{
		ID: "out.notify.text", Kind: pins.KindOut, Mode: pins.ModeCall, Title: "notify",
		Schemas: pins.Schemas{Input: &pins.Schema{
			Type: "object", Required: []string{"text"},
			Properties: map[string]*pins.Schema{"text": {Type: "string"}},
		}},
	})
	// Политика как в проде: owner/hook доверенные, external — скоупы
	// токена + дефолты permissions.
	bus := pins.NewBus(reg, pins.AuthorizerFunc(func(req pins.AuthRequest) error {
		return permissions.Allow(permissions.New(tconfig.PermissionsConfig{}), nil, req)
	}), nil)
	if err := bus.RegisterProvider("out.notify.text", "console", func(context.Context, pins.Call) (pins.ProviderResult, error) {
		return pins.ProviderResult{OK: true, Detail: map[string]any{"message_id": 42}}, nil
	}); err != nil {
		t.Fatal(err)
	}
	old := PinsBus
	PinsBus = func() *pins.Bus { return bus }
	t.Cleanup(func() { PinsBus = old })

	srv, err := newWebUIServer(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.routes())
	t.Cleanup(ts.Close)
	return srv, ts, bus
}

func pinsReq(t *testing.T, ts *httptest.Server, method, path, body, token string) (*http.Response, []byte) {
	t.Helper()
	req, err := http.NewRequest(method, ts.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("X-Godpack-Token", token)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp, raw
}

func TestPinsCatalogAuthAndProviders(t *testing.T) {
	srv, ts, _ := newPinsTestServer(t)

	resp, _ := pinsReq(t, ts, http.MethodGet, "/api/pins", "", "")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("без токена: %d", resp.StatusCode)
	}

	resp, raw := pinsReq(t, ts, http.MethodGet, "/api/pins", "", srv.token)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status=%d body=%s", resp.StatusCode, raw)
	}
	var out struct {
		Pins  []pins.Descriptor `json:"pins"`
		Count int               `json:"count"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if out.Count != 4 || len(out.Pins) != 4 {
		t.Fatalf("count=%d pins=%d", out.Count, len(out.Pins))
	}
	var notify pins.Descriptor
	for _, d := range out.Pins {
		if d.ID == "out.notify.text" {
			notify = d
		}
	}
	if len(notify.Providers) != 1 || notify.Providers[0] != "console" {
		t.Fatalf("providers=%v", notify.Providers)
	}
}

func TestPinsDescriptorAndFilter(t *testing.T) {
	srv, ts, _ := newPinsTestServer(t)
	resp, raw := pinsReq(t, ts, http.MethodGet, "/api/pins/in.agent.event", "", srv.token)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), `"event"`) {
		t.Fatalf("status=%d body=%s", resp.StatusCode, raw)
	}
	resp, raw = pinsReq(t, ts, http.MethodGet, "/api/pins?kind=out", "", srv.token)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status=%d", resp.StatusCode)
	}
	if strings.Contains(string(raw), `"in.agent.event"`) {
		t.Fatalf("фильтр kind=out не сработал: %s", raw)
	}
}

func TestPinsEmitAndCall(t *testing.T) {
	srv, ts, _ := newPinsTestServer(t)

	resp, raw := pinsReq(t, ts, http.MethodPost, "/api/pins/emit/in.agent.event",
		`{"event":"turn_end","session":"demo","tool":"Bash"}`, srv.token)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("emit: %d %s", resp.StatusCode, raw)
	}
	var emitted struct {
		OK  bool   `json:"ok"`
		ID  string `json:"id"`
		Pin string `json:"pin"`
	}
	if err := json.Unmarshal(raw, &emitted); err != nil || !emitted.OK || emitted.ID == "" || emitted.Pin != "in.agent.event" {
		t.Fatalf("emit result: %s (%v)", raw, err)
	}

	resp, raw = pinsReq(t, ts, http.MethodPost, "/api/pins/call/out.notify.text",
		`{"text":"привет","session":"demo"}`, srv.token)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("call: %d %s", resp.StatusCode, raw)
	}
	var res pins.Result
	if err := json.Unmarshal(raw, &res); err != nil || !res.OK || len(res.Results) != 1 {
		t.Fatalf("call result: %s (%v)", raw, err)
	}
	if res.Results[0].Provider != "console" {
		t.Fatalf("provider=%s", res.Results[0].Provider)
	}

	resp, raw = pinsReq(t, ts, http.MethodPost, "/api/pins/call/out.notify.text", `{"text":1}`, srv.token)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("невалидный payload: %d %s", resp.StatusCode, raw)
	}
	resp, raw = pinsReq(t, ts, http.MethodPost, "/api/pins/call/out.notify.text?v=2", `{"text":"x"}`, srv.token)
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(raw), "unsupported_pin_version") {
		t.Fatalf("версия: %d %s", resp.StatusCode, raw)
	}
}

func TestPinsEmitValidation(t *testing.T) {
	srv, ts, _ := newPinsTestServer(t)
	resp, raw := pinsReq(t, ts, http.MethodPost, "/api/pins/emit/in.agent.event", `{"tool":"Bash"}`, srv.token)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("missing required: %d %s", resp.StatusCode, raw)
	}
	resp, _ = pinsReq(t, ts, http.MethodGet, "/api/pins/emit/in.agent.event", "", srv.token)
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("GET emit: %d", resp.StatusCode)
	}
}

func TestPinsSSESnapshot(t *testing.T) {
	srv, ts, bus := newPinsTestServer(t)
	if _, err := bus.Emit(pins.Event{
		Pin: "in.session.state", Session: "demo",
		Payload: map[string]any{"state": "busy"},
	}); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		ts.URL+"/api/pins/stream?pin=in.session.state", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Godpack-Token", srv.token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status=%d", resp.StatusCode)
	}

	scanner := bufio.NewScanner(resp.Body)
	var event, data string
	for scanner.Scan() {
		line := scanner.Text()
		switch {
		case strings.HasPrefix(line, "event: "):
			event = strings.TrimPrefix(line, "event: ")
		case strings.HasPrefix(line, "data: "):
			data = strings.TrimPrefix(line, "data: ")
			if event == "snapshot" {
				var ev pins.Event
				if err := json.Unmarshal([]byte(data), &ev); err != nil {
					t.Fatal(err)
				}
				if ev.Pin != "in.session.state" || ev.Revision != 1 {
					t.Fatalf("snapshot=%+v", ev)
				}
				return
			}
		}
	}
	t.Fatalf("snapshot не пришёл; last event=%q data=%q err=%v", event, data, scanner.Err())
}

func TestPinsHeadlessNoUI(t *testing.T) {
	srv, ts, _ := newPinsTestServer(t)
	resp, _ := pinsReq(t, ts, http.MethodGet, "/", "", srv.token)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("index при ui.enabled=false: %d", resp.StatusCode)
	}
	resp, _ = pinsReq(t, ts, http.MethodGet, "/app.js", "", srv.token)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("asset при ui.enabled=false: %d", resp.StatusCode)
	}
	resp, raw := pinsReq(t, ts, http.MethodGet, "/api/health", "", srv.token)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("health: %d %s", resp.StatusCode, raw)
	}
	resp, _ = pinsReq(t, ts, http.MethodGet, "/api/pins", "", srv.token)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("pins: %d", resp.StatusCode)
	}
}

func TestPinsTokenFile(t *testing.T) {
	srv, _, _ := newPinsTestServer(t)
	path := filepath.Join(os.Getenv("HOME"), ".godpack", "api-token")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(raw)) != srv.token {
		t.Fatalf("токен в файле не совпадает")
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("mode=%o", st.Mode().Perm())
	}
}

func TestPinsEventsReplay(t *testing.T) {
	srv, ts, bus := newPinsTestServer(t)
	j, err := pins.NewJournal(filepath.Join(t.TempDir(), "pins-events.jsonl"), 0)
	if err != nil {
		t.Fatal(err)
	}
	bus.SetJournal(j)

	ev1, err := bus.Emit(pins.Event{Pin: "in.agent.event", Payload: map[string]any{"event": "turn_start"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bus.Emit(pins.Event{Pin: "in.agent.event", Payload: map[string]any{"event": "turn_end"}}); err != nil {
		t.Fatal(err)
	}

	var got struct {
		Pin    string       `json:"pin"`
		Count  int          `json:"count"`
		Events []pins.Event `json:"events"`
	}
	resp, raw := pinsReq(t, ts, http.MethodGet, "/api/pins/events?pin=in.agent.event", "", srv.token)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("events: %d %s", resp.StatusCode, raw)
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got.Count != 2 || len(got.Events) != 2 || got.Events[0].PayloadMap()["event"] != "turn_start" {
		t.Fatalf("replay: %s", raw)
	}

	resp, raw = pinsReq(t, ts, http.MethodGet, "/api/pins/events?pin=in.agent.event&since="+ev1.ID, "", srv.token)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("since: %d %s", resp.StatusCode, raw)
	}
	got.Count, got.Events = 0, nil
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got.Count != 1 || got.Events[0].PayloadMap()["event"] != "turn_end" {
		t.Fatalf("since: %s", raw)
	}

	resp, raw = pinsReq(t, ts, http.MethodGet, "/api/pins/events?pin=in.agent.event&limit=1", "", srv.token)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("limit: %d %s", resp.StatusCode, raw)
	}
	got.Count, got.Events = 0, nil
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got.Count != 1 || got.Events[0].PayloadMap()["event"] != "turn_end" {
		t.Fatalf("limit: %s", raw)
	}
}

// TestAPITokenReusedAcrossRestart — токен из ~/.godpack/api-token
// переживает рестарт listener'а: открытые вкладки не получают 401 после
// деплоя (иначе UI висит до ручного обновления).
func TestAPITokenReusedAcrossRestart(t *testing.T) {
	home := isolateHome(t)
	t.Setenv("GODPACK_HOME", home)
	cfg := &tconfig.Config{Sessions: map[string]*tconfig.SessionInfo{}}

	s1, err := newWebUIServer(cfg)
	if err != nil {
		t.Fatal(err)
	}
	s2, err := newWebUIServer(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if s1.token == "" || s1.token != s2.token {
		t.Fatalf("токен не пережил рестарт: %q vs %q", s1.token, s2.token)
	}
	data, err := os.ReadFile(filepath.Join(home, ".godpack", "api-token"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(data)) != s1.token {
		t.Fatalf("файл токена не совпадает с сервером")
	}
}

// mtime файла токена не должен шевелиться без реальной смены токена:
// иначе «когда пропал доступ» не диагностируется по файлу.
func TestAPITokenFileNotRewrittenWhenUnchanged(t *testing.T) {
	home := isolateHome(t)
	t.Setenv("GODPACK_HOME", home)
	cfg := &tconfig.Config{Sessions: map[string]*tconfig.SessionInfo{}}

	if _, err := newWebUIServer(cfg); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, ".godpack", "api-token")
	st1, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	// Файловые системы с грубым разрешением mtime: гарантируем различие
	// потенциальных меток паузой, превышающей шаг (apfs — наносекунды,
	// но тест должен быть честен и на грубых ФС).
	time.Sleep(20 * time.Millisecond)
	if _, err := newWebUIServer(cfg); err != nil {
		t.Fatal(err)
	}
	st2, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !st1.ModTime().Equal(st2.ModTime()) {
		t.Fatalf("файл токена переписан без смены токена: %v → %v", st1.ModTime(), st2.ModTime())
	}
}

func TestPinsActionsCatalogEndpoint(t *testing.T) {
	srv, ts, _ := newPinsTestServer(t)
	old := PinsActions
	t.Cleanup(func() { PinsActions = old })
	PinsActions = func() any {
		return []map[string]any{{"name": "compact", "capabilities": []string{"session", "messages"}}}
	}

	resp, raw := pinsReq(t, ts, http.MethodGet, "/api/pins/actions", "", srv.token)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), `"compact"`) {
		t.Fatalf("actions: %d %s", resp.StatusCode, raw)
	}
	resp, _ = pinsReq(t, ts, http.MethodGet, "/api/pins/actions", "", "")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("без токена: %d", resp.StatusCode)
	}
	PinsActions = nil
	resp, _ = pinsReq(t, ts, http.MethodGet, "/api/pins/actions", "", srv.token)
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("без seam: %d", resp.StatusCode)
	}
}

func TestPinsEventsUnavailableWithoutJournal(t *testing.T) {
	srv, ts, _ := newPinsTestServer(t)
	resp, _ := pinsReq(t, ts, http.MethodGet, "/api/pins/events?pin=in.agent.event", "", srv.token)
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("без журнала: %d", resp.StatusCode)
	}
}

func TestPinsEventsValidation(t *testing.T) {
	srv, ts, bus := newPinsTestServer(t)
	j, err := pins.NewJournal(filepath.Join(t.TempDir(), "pins-events.jsonl"), 0)
	if err != nil {
		t.Fatal(err)
	}
	bus.SetJournal(j)

	cases := []struct {
		path string
		want int
	}{
		{"/api/pins/events", http.StatusBadRequest},
		{"/api/pins/events?pin=out.notify.text", http.StatusBadRequest},
		{"/api/pins/events?pin=in.session.state", http.StatusBadRequest},
		{"/api/pins/events?pin=in.nope", http.StatusNotFound},
	}
	for _, c := range cases {
		resp, raw := pinsReq(t, ts, http.MethodGet, c.path, "", srv.token)
		if resp.StatusCode != c.want {
			t.Errorf("%s: %d %s", c.path, resp.StatusCode, raw)
		}
	}
}

// TestPinsSSESnapshotSessionsPayload — e2e-контракт браузерного API
// (п.8): первый кадр state-пина — event: snapshot, в
// конверте лежит payload.sessions, а подписка браузера считается внешней
// (SubscriberCount=1). Именно на этом контракте живут api.state и панели.
func TestPinsSSESnapshotSessionsPayload(t *testing.T) {
	srv, ts, bus := newPinsTestServer(t)
	if _, err := bus.Emit(pins.Event{
		Pin: "in.sessions.snapshot", Source: "test",
		Payload: map[string]any{
			"sessions": []any{map[string]any{
				"session": "demo", "state": "working", "topic_id": 7,
			}},
			"at": "2026-11-09T12:00:00Z",
		},
	}); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		ts.URL+"/api/pins/stream?pin=in.sessions.snapshot", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Godpack-Token", srv.token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status=%d", resp.StatusCode)
	}
	if got := bus.SubscriberCount("in.sessions.snapshot"); got != 1 {
		t.Fatalf("внешних подписчиков=%d, want 1", got)
	}

	scanner := bufio.NewScanner(resp.Body)
	var event, data string
	for scanner.Scan() {
		line := scanner.Text()
		switch {
		case strings.HasPrefix(line, "event: "):
			event = strings.TrimPrefix(line, "event: ")
		case strings.HasPrefix(line, "data: "):
			data = strings.TrimPrefix(line, "data: ")
			if event != "snapshot" {
				continue
			}
			var ev struct {
				Pin     string         `json:"pin"`
				Payload map[string]any `json:"payload"`
			}
			if err := json.Unmarshal([]byte(data), &ev); err != nil {
				t.Fatal(err)
			}
			if ev.Pin != "in.sessions.snapshot" {
				t.Fatalf("pin=%q", ev.Pin)
			}
			sessions, ok := ev.Payload["sessions"].([]any)
			if !ok || len(sessions) != 1 {
				t.Fatalf("payload.sessions=%v", ev.Payload["sessions"])
			}
			row, _ := sessions[0].(map[string]any)
			if row["session"] != "demo" || row["state"] != "working" {
				t.Fatalf("row=%v", row)
			}
			return
		}
	}
	t.Fatalf("snapshot не пришёл; last event=%q data=%q err=%v", event, data, scanner.Err())
}

func TestCheckPinsCallScope(t *testing.T) {
	external := pins.Principal{Kind: pins.PrincipalExternal, ID: "tok", Projects: []string{"alpha"}}
	owner := pins.Principal{Kind: pins.PrincipalOwner, ID: "ui"}

	// external: session/project вне скоупа — отказ.
	if err := checkPinsCallScope(external, "beta", ""); err == nil {
		t.Fatal("session outside scope must fail")
	}
	if err := checkPinsCallScope(external, "", "beta"); err == nil {
		t.Fatal("project outside scope must fail")
	}
	// external: свои — ok; instance-ребёнок своего проекта — ok.
	if err := checkPinsCallScope(external, "alpha", ""); err != nil {
		t.Fatalf("own session: %v", err)
	}
	if err := checkPinsCallScope(external, "alpha--i001", ""); err != nil {
		t.Fatalf("child of own project: %v", err)
	}
	if err := checkPinsCallScope(external, "alpha--i001", "alpha"); err != nil {
		t.Fatalf("child + own project: %v", err)
	}
	// Ребёнок чужого проекта — отказ.
	if err := checkPinsCallScope(external, "beta--i002", ""); err == nil {
		t.Fatal("child of foreign project must fail")
	}
	// Пустые session/project — без проверки (привязка — на стороне провайдеров).
	if err := checkPinsCallScope(external, "", ""); err != nil {
		t.Fatalf("empty: %v", err)
	}
	// Owner — без ограничений.
	if err := checkPinsCallScope(owner, "beta", "gamma"); err != nil {
		t.Fatalf("owner: %v", err)
	}
}
