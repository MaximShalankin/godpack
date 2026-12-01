package webui

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/MaximShalankin/godpack/internal/actions"
	tconfig "github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/eventlog"
	"github.com/MaximShalankin/godpack/internal/paths"
	"github.com/MaximShalankin/godpack/internal/statusfeed"
)

func newTestWebUI(t *testing.T) (*webUIServer, *httptest.Server) {
	t.Helper()
	home := isolateHome(t)
	alpha := filepath.Join(home, "alpha")
	beta := filepath.Join(home, "beta")
	for _, d := range []string{alpha, beta} {
		if err := os.MkdirAll(d, 0755); err != nil {
			t.Fatal(err)
		}
	}

	cfg := &tconfig.Config{
		BotToken:       "x",
		ChatID:         1,
		GroupID:        -100,
		Enabled:        false, // web UI должен работать и без Telegram
		UI:             tconfig.UIConfig{Enabled: true},
		DefaultBackend: "ds",
		Backends: map[string]map[string]string{
			"ds": {}, "glm": {}, "kimi": {},
		},
		Sessions: map[string]*tconfig.SessionInfo{
			"alpha": {TopicID: 1, Path: alpha},
			"beta":  {TopicID: 2, Path: beta, Backend: "kimi"},
		},
	}
	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".godpack.json"), data, 0600); err != nil {
		t.Fatal(err)
	}

	now := time.Now()
	snap := statusfeed.Snapshot{
		SchemaVersion: 1,
		GeneratedAt:   now,
		Sessions: []statusfeed.SessionStatus{
			{SessionID: "alpha", TopicID: 1, State: statusfeed.StateWorking, StateSince: now, Backend: "ds", Signals: statusfeed.Signals{TmuxAlive: true}},
			{SessionID: "beta", TopicID: 2, State: statusfeed.StateQuestion, StateSince: now, Backend: "kimi", Signals: statusfeed.Signals{TmuxAlive: true, Pending: true}},
		},
	}
	feedData, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(statusFeedPath(), feedData, 0644); err != nil {
		t.Fatal(err)
	}

	appendSessionEvent("alpha", eventlog.Event{Source: eventlog.SourceHook, Type: eventlog.TypeUserMessage, Role: eventlog.RoleUser, Text: "hi"})
	appendSessionEvent("alpha", eventlog.Event{Source: eventlog.SourceHook, Type: eventlog.TypeAssistantMessage, Role: eventlog.RoleAssistant, Text: "result alpha", Meta: map[string]any{"final": true}})

	srv, err := newWebUIServer(cfg)
	if err != nil {
		t.Fatal(err)
	}
	//: под isolateHome bindPort=0 (эфемерный); здесь listen'а нет,
	// поэтому фиксируем порт вручную — как после реального bind.
	srv.port = defaultUIPort
	ts := httptest.NewServer(srv.routes())
	t.Cleanup(ts.Close)
	return srv, ts
}

func webReq(t *testing.T, ts *httptest.Server, method, path, body, token, origin, contentType string) (*http.Response, []byte) {
	t.Helper()
	req, err := http.NewRequest(method, ts.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("X-Tgtmux-Token", token)
	}
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	return resp, data
}

func TestWebUIListAndSecurity(t *testing.T) {
	srv, ts := newTestWebUI(t)
	origin := "http://127.0.0.1:8787"

	resp, _ := webReq(t, ts, http.MethodGet, "/api/sessions", "", "", "", "")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("no token: status=%d", resp.StatusCode)
	}

	resp, body := webReq(t, ts, http.MethodGet, "/api/sessions", "", srv.token, origin, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list: status=%d body=%s", resp.StatusCode, body)
	}
	var list webSessionsResponse
	if err := json.Unmarshal(body, &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Sessions) != 2 {
		t.Fatalf("sessions=%d: %+v", len(list.Sessions), list.Sessions)
	}
	// attention-first: beta(question) раньше alpha(working).
	if list.Sessions[0].Session != "beta" || list.Sessions[1].Session != "alpha" {
		t.Fatalf("order: %+v", list.Sessions)
	}
	if list.Sessions[1].LastResult != "result alpha" {
		t.Errorf("alpha last_result=%q", list.Sessions[1].LastResult)
	}
	if list.Feed.Status != "ok" {
		t.Errorf("feed=%+v", list.Feed)
	}

	// Чужой Host и Origin — 403.
	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/sessions", nil)
	req.Host = "evil.example"
	req.Header.Set("X-Tgtmux-Token", srv.token)
	resp2, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp2.Body.Close()
	if resp2.StatusCode != http.StatusForbidden {
		t.Fatalf("evil host: status=%d", resp2.StatusCode)
	}

	resp, _ = webReq(t, ts, http.MethodGet, "/api/sessions", "", srv.token, "https://evil.example", "")
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("evil origin: status=%d", resp.StatusCode)
	}
}

func TestWebUIDetailAndEvents(t *testing.T) {
	srv, ts := newTestWebUI(t)
	sid := eventlog.SID("alpha")

	resp, body := webReq(t, ts, http.MethodGet, "/api/sessions/"+sid, "", srv.token, "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("detail: status=%d body=%s", resp.StatusCode, body)
	}
	var detail webDetailResponse
	if err := json.Unmarshal(body, &detail); err != nil {
		t.Fatal(err)
	}
	if detail.Session.Session != "alpha" || detail.Session.State != statusfeed.StateWorking {
		t.Fatalf("detail: %+v", detail)
	}

	resp, body = webReq(t, ts, http.MethodGet, "/api/sessions/"+sid+"/events?limit=50", "", srv.token, "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("events: status=%d body=%s", resp.StatusCode, body)
	}
	var events webEventsResponse
	if err := json.Unmarshal(body, &events); err != nil {
		t.Fatal(err)
	}
	if len(events.Events) != 2 || events.LastSeq != 2 {
		t.Fatalf("events: %+v", events)
	}

	resp, _ = webReq(t, ts, http.MethodGet, "/api/sessions/"+sid+"/events?after_seq=2", "", srv.token, "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("after: status=%d", resp.StatusCode)
	}
	resp, body = webReq(t, ts, http.MethodGet, "/api/sessions/"+sid+"/events?before_seq=2&limit=10", "", srv.token, "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("before: status=%d body=%s", resp.StatusCode, body)
	}
	var before webEventsResponse
	if err := json.Unmarshal(body, &before); err != nil {
		t.Fatal(err)
	}
	if len(before.Events) != 1 || before.Events[0].Seq != 1 {
		t.Fatalf("before events=%+v", before.Events)
	}
	resp, _ = webReq(t, ts, http.MethodGet, "/api/sessions/"+sid+"/events?after_seq=oops", "", srv.token, "", "")
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad after_seq: status=%d", resp.StatusCode)
	}

	// Порция 4.2: фильтр types по HTTP — курсор last_seq
	// остаётся сырым (отфильтрованные события не теряются).
	resp, body = webReq(t, ts, http.MethodGet, "/api/sessions/"+sid+"/events?types=assistant_message", "", srv.token, "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("types filter: status=%d", resp.StatusCode)
	}
	var filtered webEventsResponse
	if err := json.Unmarshal(body, &filtered); err != nil {
		t.Fatal(err)
	}
	if len(filtered.Events) != 1 || filtered.Events[0].Type != eventlog.TypeAssistantMessage {
		t.Fatalf("filtered events=%+v", filtered.Events)
	}
	if filtered.LastSeq != 2 {
		t.Fatalf("cursor must stay raw: last_seq=%d", filtered.LastSeq)
	}
	resp, body = webReq(t, ts, http.MethodGet, "/api/sessions/"+sid+"/events?types=tool_started", "", srv.token, "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("types filter empty: status=%d", resp.StatusCode)
	}
	if err := json.Unmarshal(body, &filtered); err != nil {
		t.Fatal(err)
	}
	if len(filtered.Events) != 0 || filtered.LastSeq != 2 {
		t.Fatalf("empty filter result must keep raw cursor: %+v", filtered)
	}

	resp, _ = webReq(t, ts, http.MethodGet, "/api/sessions/unknown", "", srv.token, "", "")
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown sid: status=%d", resp.StatusCode)
	}
}

func TestWebUIListResultPreviewTruncated(t *testing.T) {
	srv, ts := newTestWebUI(t)
	long := strings.Repeat("Полный ответ. ", 80)
	appendSessionEvent("alpha", eventlog.Event{
		Source: eventlog.SourceHook,
		Type:   eventlog.TypeAssistantMessage,
		Role:   eventlog.RoleAssistant,
		Text:   long,
		Meta:   map[string]any{"final": true},
	})

	resp, body := webReq(t, ts, http.MethodGet, "/api/sessions", "", srv.token, "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list: status=%d", resp.StatusCode)
	}
	var list webSessionsResponse
	if err := json.Unmarshal(body, &list); err != nil {
		t.Fatal(err)
	}
	for _, s := range list.Sessions {
		if s.Session == "alpha" {
			if s.LastResult == long || len(s.LastResult) >= len(long) {
				t.Fatalf("list preview not truncated: len=%d", len(s.LastResult))
			}
			return
		}
	}
	t.Fatal("alpha not found")
}

func TestWebUISendAnsweringMode(t *testing.T) {
	srv, ts := newTestWebUI(t)
	sid := eventlog.SID("alpha")
	marker := paths.RunFileFor("alpha", "godpack-answering-alpha")
	answers := paths.RunFileFor("alpha", "godpack-answers-alpha")
	os.RemoveAll(answers)
	defer os.Remove(marker)
	defer os.RemoveAll(answers)
	if err := os.MkdirAll(filepath.Dir(marker), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(marker, []byte(strconv.FormatInt(time.Now().Unix(), 10)), 0600); err != nil {
		t.Fatal(err)
	}
	origin := "http://127.0.0.1:8787"

	// Неверный Content-Type — 415.
	resp, _ := webReq(t, ts, http.MethodPost, "/api/sessions/"+sid+"/send", `{"text":"hi"}`, srv.token, origin, "text/plain")
	if resp.StatusCode != http.StatusUnsupportedMediaType {
		t.Fatalf("content type: status=%d", resp.StatusCode)
	}
	// Без токена — 401.
	resp, _ = webReq(t, ts, http.MethodPost, "/api/sessions/"+sid+"/send", `{"text":"hi"}`, "", origin, "application/json")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("no token: status=%d", resp.StatusCode)
	}

	resp, body := webReq(t, ts, http.MethodPost, "/api/sessions/"+sid+"/send", `{"text":"my answer"}`, srv.token, origin, "application/json")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("send: status=%d body=%s", resp.StatusCode, body)
	}
	var out map[string]any
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatal(err)
	}
	if out["delivery"] != "answer_saved" {
		t.Fatalf("send response: %+v", out)
	}
	data, err := os.ReadFile(filepath.Join(answers, "q0"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "my answer" {
		t.Fatalf("answer=%q", data)
	}
}

func TestWebUIPreviewNotOverwrittenByBackfill(t *testing.T) {
	srv, ts := newTestWebUI(t)
	path := writeTranscript(t,
		`{"type":"assistant","timestamp":"2020-01-01T00:00:00Z","message":{"content":[{"type":"text","text":"old history"}]}}`,
	)
	backfillStub(t, "alpha", path)
	resp, body := webReq(t, ts, http.MethodGet, "/api/sessions", "", srv.token, "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list: status=%d body=%s", resp.StatusCode, body)
	}
	var list webSessionsResponse
	if err := json.Unmarshal(body, &list); err != nil {
		t.Fatal(err)
	}
	for _, s := range list.Sessions {
		if s.Session == "alpha" {
			if s.LastResult != "result alpha" {
				t.Fatalf("backfill overwrote live preview: %q", s.LastResult)
			}
			return
		}
	}
	t.Fatalf("alpha not found: %+v", list.Sessions)
}

func TestWebUIIndexAndHealth(t *testing.T) {
	srv, ts := newTestWebUI(t)
	resp, body := webReq(t, ts, http.MethodGet, "/", "", "", "", "")
	//: owner-токен НЕ встраивается в HTML (bootstrap — #token /
	// localStorage / логин в app.js).
	if resp.StatusCode != http.StatusOK || bytes.Contains(body, []byte(srv.token)) {
		t.Fatalf("index: status=%d token_leak=%v", resp.StatusCode, bytes.Contains(body, []byte(srv.token)))
	}
	if resp.Header.Get("Content-Security-Policy") == "" {
		t.Errorf("CSP header missing")
	}
	resp, body = webReq(t, ts, http.MethodGet, "/app.js", "", "", "", "")
	if resp.StatusCode != http.StatusOK || len(body) == 0 {
		t.Fatalf("app.js: status=%d len=%d", resp.StatusCode, len(body))
	}
	resp, body = webReq(t, ts, http.MethodGet, "/api/health", "", srv.token, "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("health: status=%d body=%s", resp.StatusCode, body)
	}
}

func TestWebUIActionPwdAndJob(t *testing.T) {
	srv, ts := newTestWebUI(t)
	sid := eventlog.SID("alpha")
	resp, body := webReq(t, ts, http.MethodPost, "/api/sessions/"+sid+"/actions/pwd", `{}`, srv.token, "", "application/json")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("action: status=%d body=%s", resp.StatusCode, body)
	}
	var act webActionResponse
	if err := json.Unmarshal(body, &act); err != nil {
		t.Fatal(err)
	}
	if !act.OK || !act.Done || act.JobID == "" {
		t.Fatalf("action response: %+v", act)
	}
	wantPath := filepath.Join(os.Getenv("HOME"), "alpha")
	found := false
	for _, m := range act.Messages {
		if strings.Contains(m, wantPath) {
			found = true
		}
	}
	if !found {
		t.Fatalf("messages=%v, want path %s", act.Messages, wantPath)
	}

	resp, body = webReq(t, ts, http.MethodGet, "/api/jobs/"+act.JobID, "", srv.token, "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("job: status=%d body=%s", resp.StatusCode, body)
	}
	var job webJob
	if err := json.Unmarshal(body, &job); err != nil {
		t.Fatal(err)
	}
	if !job.Done || job.ID != act.JobID {
		t.Fatalf("job=%+v", job)
	}
}

func TestWebUIActionUnknown(t *testing.T) {
	srv, ts := newTestWebUI(t)
	sid := eventlog.SID("alpha")
	resp, _ := webReq(t, ts, http.MethodPost, "/api/sessions/"+sid+"/actions/nope", `{}`, srv.token, "", "application/json")
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown action: status=%d", resp.StatusCode)
	}
	resp, _ = webReq(t, ts, http.MethodGet, "/api/jobs/no-such-job", "", srv.token, "", "")
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown job: status=%d", resp.StatusCode)
	}
}

func TestWebUIQuestionAnswer(t *testing.T) {
	srv, ts := newTestWebUI(t)
	sid := eventlog.SID("alpha")
	marker := paths.RunFileFor("alpha", "godpack-answering-alpha")
	answers := paths.RunFileFor("alpha", "godpack-answers-alpha")
	os.RemoveAll(answers)
	os.Remove(paths.RunFileFor("alpha", "godpack-skip-alpha"))
	defer os.Remove(marker)
	defer os.RemoveAll(answers)
	defer os.Remove(paths.RunFileFor("alpha", "godpack-skip-alpha"))
	if err := os.MkdirAll(filepath.Dir(marker), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(marker, []byte(strconv.FormatInt(time.Now().Unix(), 10)), 0600); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	for i := 0; i < 2; i++ {
		appendSessionEvent("alpha", eventlog.Event{
			Source: eventlog.SourceHook,
			Type:   eventlog.TypeQuestion,
			Role:   eventlog.RoleSystem,
			Text:   "Вопрос " + strconv.Itoa(i),
			TS:     now,
			Meta: map[string]any{
				"index":        i,
				"total":        2,
				"header":       "H",
				"multi_select": false,
				"options": []any{
					map[string]any{"label": "A"},
					map[string]any{"label": "B"},
				},
			},
		})
	}

	resp, body := webReq(t, ts, http.MethodGet, "/api/sessions/"+sid, "", srv.token, "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("detail: %d %s", resp.StatusCode, body)
	}
	var detail webDetailResponse
	if err := json.Unmarshal(body, &detail); err != nil {
		t.Fatal(err)
	}
	if detail.Pending == nil || detail.Pending.Index != 0 || detail.Pending.Total != 2 {
		t.Fatalf("pending=%+v", detail.Pending)
	}

	// Отвечаем на q0 вариантом 1.
	resp, body = webReq(t, ts, http.MethodPost, "/api/sessions/"+sid+"/answer", `{"question_index":0,"option_index":1}`, srv.token, "", "application/json")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("answer q0: %d %s", resp.StatusCode, body)
	}
	if data, err := os.ReadFile(filepath.Join(answers, "q0")); err != nil || string(data) != "1" {
		t.Fatalf("q0=%q err=%v", data, err)
	}

	// Следующий pending — q1.
	resp, body = webReq(t, ts, http.MethodGet, "/api/sessions/"+sid, "", srv.token, "", "")
	if err := json.Unmarshal(body, &detail); err != nil {
		t.Fatal(err)
	}
	if detail.Pending == nil || detail.Pending.Index != 1 {
		t.Fatalf("next pending=%+v", detail.Pending)
	}
	resp, body = webReq(t, ts, http.MethodPost, "/api/sessions/"+sid+"/answer", `{"question_index":1,"text":"свободный ответ"}`, srv.token, "", "application/json")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("answer q1: %d %s", resp.StatusCode, body)
	}
	if data, err := os.ReadFile(filepath.Join(answers, "q1")); err != nil || string(data) != "свободный ответ" {
		t.Fatalf("q1=%q err=%v", data, err)
	}

	resp, body = webReq(t, ts, http.MethodGet, "/api/sessions/"+sid, "", srv.token, "", "")
	detail = webDetailResponse{}
	if err := json.Unmarshal(body, &detail); err != nil {
		t.Fatal(err)
	}
	if detail.Pending != nil {
		t.Fatalf("pending should be nil, got %+v", detail.Pending)
	}
}

func TestWebUIQuestionSkip(t *testing.T) {
	srv, ts := newTestWebUI(t)
	sid := eventlog.SID("alpha")
	marker := paths.RunFileFor("alpha", "godpack-answering-alpha")
	answers := paths.RunFileFor("alpha", "godpack-answers-alpha")
	os.RemoveAll(answers)
	defer os.Remove(marker)
	defer os.RemoveAll(answers)
	defer os.Remove(paths.RunFileFor("alpha", "godpack-skip-alpha"))
	if err := os.MkdirAll(filepath.Dir(marker), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(marker, []byte(strconv.FormatInt(time.Now().Unix(), 10)), 0600); err != nil {
		t.Fatal(err)
	}
	appendSessionEvent("alpha", eventlog.Event{
		Source: eventlog.SourceHook, Type: eventlog.TypeQuestion, Role: eventlog.RoleSystem,
		Text: "Вопрос", TS: time.Now(),
		Meta: map[string]any{"index": 0, "total": 1, "options": []any{map[string]any{"label": "A"}}},
	})
	resp, body := webReq(t, ts, http.MethodPost, "/api/sessions/"+sid+"/answer", `{"skip":true}`, srv.token, "", "application/json")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("skip: %d %s", resp.StatusCode, body)
	}
	if _, err := os.Stat(paths.RunFileFor("alpha", "godpack-skip-alpha")); err != nil {
		t.Fatalf("skip marker missing: %v", err)
	}
}

func TestWebUIUpload(t *testing.T) {
	srv, ts := newTestWebUI(t)
	sid := eventlog.SID("alpha")
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, err := mw.CreateFormFile("file", "note.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write([]byte("hello upload")); err != nil {
		t.Fatal(err)
	}
	mw.Close()
	req, err := http.NewRequest(http.MethodPost, ts.URL+"/api/sessions/"+sid+"/upload", &buf)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Tgtmux-Token", srv.token)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("upload: status=%d body=%s", resp.StatusCode, body)
	}
	var out struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(out.Path)
	if err != nil || string(data) != "hello upload" {
		t.Fatalf("saved file: %q err=%v", data, err)
	}
	defer os.Remove(out.Path)
	if !strings.Contains(out.Path, filepath.Join(os.Getenv("HOME"), "alpha", "user_attachments")) {
		t.Fatalf("path outside project: %s", out.Path)
	}
}

func TestWebUIGlobalActionStats(t *testing.T) {
	srv, ts := newTestWebUI(t)
	// /stats регистрирует main (actions.go); здесь проверяем plumbing
	// глобального action API — регистрируем минимальный стаб.
	actions.Register("stats", "test stub", func(ctx *actions.Context, args string) error {
		ctx.Infof("stats ok")
		return nil
	})
	resp, body := webReq(t, ts, http.MethodPost, "/api/actions/stats", `{}`, srv.token, "", "application/json")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("global stats: status=%d body=%s", resp.StatusCode, body)
	}
	var act webActionResponse
	if err := json.Unmarshal(body, &act); err != nil {
		t.Fatal(err)
	}
	if !act.OK || !act.Done || len(act.Messages) == 0 {
		t.Fatalf("response: %+v", act)
	}
	resp, _ = webReq(t, ts, http.MethodPost, "/api/actions/nope", `{}`, srv.token, "", "application/json")
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown global action: status=%d", resp.StatusCode)
	}

	//: web-действие owner-токена аудируется с actor=owner.
	lg := eventlog.New(filepath.Join(paths.Home(), ".godpack-logs", "events"))
	rr, err := lg.ReadTail(eventlog.SystemSession, 50)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, ev := range rr.Events {
		if ev.Type != eventlog.TypeAction || ev.Meta["action"] != "stats" {
			continue
		}
		found = true
		if got := ev.Meta["actor"]; got != eventlog.ActorOwner {
			t.Fatalf("actor=%v, want %q", got, eventlog.ActorOwner)
		}
	}
	if !found {
		t.Fatal("аудит-событие действия stats не найдено")
	}
}

func TestWebUISettings(t *testing.T) {
	srv, ts := newTestWebUI(t)
	resp, body := webReq(t, ts, http.MethodGet, "/api/settings", "", srv.token, "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("settings GET: %d %s", resp.StatusCode, body)
	}
	var st webSettings
	if err := json.Unmarshal(body, &st); err != nil {
		t.Fatal(err)
	}
	if st.Enabled || st.DefaultBackend != "ds" || len(st.Backends) != 3 || st.PID == 0 || st.Version == "" {
		t.Fatalf("settings=%+v", st)
	}

	resp, body = webReq(t, ts, http.MethodPost, "/api/settings", `{"enabled":true,"default_backend":"glm"}`, srv.token, "", "application/json")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("settings POST: %d %s", resp.StatusCode, body)
	}
	if err := json.Unmarshal(body, &st); err != nil {
		t.Fatal(err)
	}
	if !st.Enabled || st.DefaultBackend != "glm" {
		t.Fatalf("settings after save=%+v", st)
	}
	cfg, err := tconfig.Load()
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Enabled || cfg.DefaultBackend != "glm" {
		t.Fatalf("config after save enabled=%v backend=%q", cfg.Enabled, cfg.DefaultBackend)
	}

	resp, _ = webReq(t, ts, http.MethodPost, "/api/settings", `{"default_backend":"nope"}`, srv.token, "", "application/json")
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("unknown backend: status=%d", resp.StatusCode)
	}
}

func TestWebUIThemeAsset(t *testing.T) {
	srv, ts := newTestWebUI(t)
	resp, body := webReq(t, ts, http.MethodGet, "/theme.js", "", "", "", "")
	if resp.StatusCode != http.StatusOK || !bytes.Contains(body, []byte("godpack.theme")) {
		t.Fatalf("theme.js: status=%d body=%s", resp.StatusCode, body)
	}
	_ = srv
}

func TestWebUIJobAudio(t *testing.T) {
	srv, ts := newTestWebUI(t)
	job := srv.jobs.create("alpha", "audio_medium")
	path := audioJobPath(job.ID)
	if path == "" {
		t.Fatal("no audio path")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("OggS-fake"), 0600); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(path)
	resp, body := webReq(t, ts, http.MethodGet, "/api/jobs/"+job.ID+"/audio", "", srv.token, "", "")
	if resp.StatusCode != http.StatusOK || !bytes.Contains(body, []byte("OggS-fake")) {
		t.Fatalf("audio: status=%d body=%q", resp.StatusCode, body)
	}
	// Токен в query больше не принимается (fetch→blob с заголовком).
	resp, _ = webReq(t, ts, http.MethodGet, "/api/jobs/"+job.ID+"/audio?token="+srv.token, "", "", "", "")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("audio query token: status=%d", resp.StatusCode)
	}
	resp, _ = webReq(t, ts, http.MethodGet, "/api/jobs/"+job.ID+"/audio", "", "", "", "")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("audio no token: status=%d", resp.StatusCode)
	}
}

func TestWebUISendDispatchesKnownCommand(t *testing.T) {
	srv, ts := newTestWebUI(t)
	sid := eventlog.SID("alpha")
	origin := "http://127.0.0.1:8787"
	resp, body := webReq(t, ts, http.MethodPost, "/api/sessions/"+sid+"/send", `{"text":"/pwd"}`, srv.token, origin, "application/json")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status=%d body=%s", resp.StatusCode, body)
	}
	var out struct {
		Delivery string   `json:"delivery"`
		Action   string   `json:"action"`
		Done     bool     `json:"done"`
		Messages []string `json:"messages"`
		Error    string   `json:"error"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatal(err)
	}
	if out.Delivery != "action" || out.Action != "pwd" || !out.Done || out.Error != "" {
		t.Fatalf("response=%+v", out)
	}
	if len(out.Messages) != 1 || !strings.Contains(out.Messages[0], "alpha") {
		t.Fatalf("pwd messages=%v", out.Messages)
	}

	// Неизвестная slash-команда остаётся текстом и уходит обычной доставкой
	// (в тестовой среде tmux не поднят — проверяем только классификацию).
	resp, body = webReq(t, ts, http.MethodPost, "/api/sessions/"+sid+"/send", `{"text":"/unknown thing"}`, srv.token, origin, "application/json")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("unknown status=%d body=%s", resp.StatusCode, body)
	}
	var raw map[string]any
	if err := json.Unmarshal(body, &raw); err != nil {
		t.Fatal(err)
	}
	if raw["delivery"] == "action" {
		t.Fatalf("unknown command dispatched: %+v", raw)
	}
}

func TestWebUIMarkdownAsset(t *testing.T) {
	_, ts := newTestWebUI(t)
	resp, body := webReq(t, ts, http.MethodGet, "/markdown.js", "", "", "", "")
	if resp.StatusCode != http.StatusOK || !bytes.Contains(body, []byte("renderMarkdown")) {
		t.Fatalf("markdown.js: status=%d body=%s", resp.StatusCode, body)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "javascript") {
		t.Fatalf("markdown.js content-type=%q", ct)
	}
}

// : mascot/city/fleetclock/runs вынесены в дисковые аддоны.
// Тесты ассетов теперь используют instances (встроенный page-аддон).
func TestWebUIInstancesAssets(t *testing.T) {
	_, ts := newTestWebUI(t)
	resp, body := webReq(t, ts, http.MethodGet, "/addons/instances/panel.js", "", "", "", "")
	if resp.StatusCode != http.StatusOK || len(body) == 0 {
		t.Fatalf("instances panel.js: status=%d len=%d", resp.StatusCode, len(body))
	}
	if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "javascript") {
		t.Fatalf("panel.js content-type=%q", ct)
	}
	resp, _ = webReq(t, ts, http.MethodGet, "/addons/instances/nope.txt", "", "", "", "")
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown asset: status=%d", resp.StatusCode)
	}
}

// Р4.5: аддоны — /api/addons, переключатель с сохранением в конфиг, гейт
// статики (ядро не ломается: выключенный аддон → 404).
// : тест использует instances (встроенный page-аддон).
func TestWebUIAddons(t *testing.T) {
	srv, ts := newTestWebUI(t)

	// список: instances зарегистрирован и включён по умолчанию
	resp, body := webReq(t, ts, http.MethodGet, "/api/addons", "", srv.token, "", "")
	_ = resp
	var list struct {
		Addons []struct {
			ID      string `json:"id"`
			Enabled bool   `json:"enabled"`
		} `json:"addons"`
	}
	if err := json.Unmarshal(body, &list); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, a := range list.Addons {
		if a.ID == "instances" {
			found = true
			if !a.Enabled {
				t.Fatal("instances must be enabled by default")
			}
		}
	}
	if !found {
		t.Fatalf("instances not in addons: %+v", list.Addons)
	}

	// panel.js отдаётся пока аддон включён
	resp, _ = webReq(t, ts, http.MethodGet, "/addons/instances/panel.js", "", srv.token, "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("instances asset: status=%d", resp.StatusCode)
	}

	// выключаем
	resp, body = webReq(t, ts, http.MethodPost, "/api/addons/instances", `{"enabled":false}`, srv.token, "", "application/json")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("toggle: status=%d body=%s", resp.StatusCode, body)
	}
	// персистентность: конфиг на диске содержит addons.instances.enabled=false
	cfg, err := tconfig.Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Addons["instances"].Enabled == nil || *cfg.Addons["instances"].Enabled {
		t.Fatalf("config addons=%+v", cfg.Addons)
	}

	// гейт: /instances/ → 404, ядро (/) живо
	resp, _ = webReq(t, ts, http.MethodGet, "/addons/instances/panel.js", "", srv.token, "", "")
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("instances disabled: status=%d, want 404", resp.StatusCode)
	}
	resp, _ = webReq(t, ts, http.MethodGet, "/", "", srv.token, "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("index must survive disabled addon: status=%d", resp.StatusCode)
	}

	// включаем обратно
	resp, _ = webReq(t, ts, http.MethodPost, "/api/addons/instances", `{"enabled":true}`, srv.token, "", "application/json")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("re-enable: status=%d", resp.StatusCode)
	}
	resp, _ = webReq(t, ts, http.MethodGet, "/addons/instances/panel.js", "", srv.token, "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("re-enabled instances: status=%d", resp.StatusCode)
	}

	// неизвестный аддон — 404
	resp, _ = webReq(t, ts, http.MethodPost, "/api/addons/nope", `{"enabled":true}`, srv.token, "", "application/json")
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown addon: status=%d", resp.StatusCode)
	}
}

// Порция 4.1: панели в /api/addons + универсальная отдача
// статики /addons/<id>/* с гейтом enabled (ядро не ломается).
// : тест использует instances (встроенный page-аддон).
func TestWebUIAddonPanels(t *testing.T) {
	srv, ts := newTestWebUI(t)

	// instances зарегистрирован с панелью page/panel.js
	resp, body := webReq(t, ts, http.MethodGet, "/api/addons", "", srv.token, "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("addons: status=%d", resp.StatusCode)
	}
	var list struct {
		Addons []struct {
			ID      string `json:"id"`
			Enabled bool   `json:"enabled"`
			Panels  []struct {
				Slot  string `json:"slot"`
				Entry string `json:"entry"`
			} `json:"panels"`
		} `json:"addons"`
	}
	if err := json.Unmarshal(body, &list); err != nil {
		t.Fatal(err)
	}
	var inst *struct {
		ID      string `json:"id"`
		Enabled bool   `json:"enabled"`
		Panels  []struct {
			Slot  string `json:"slot"`
			Entry string `json:"entry"`
		} `json:"panels"`
	}
	for i := range list.Addons {
		if list.Addons[i].ID == "instances" {
			inst = &list.Addons[i]
		}
	}
	if inst == nil || len(inst.Panels) != 1 ||
		inst.Panels[0].Slot != "page" || inst.Panels[0].Entry != "panel.js" {
		t.Fatalf("instances panels: %+v", inst)
	}

	// статика отдаётся
	resp, _ = webReq(t, ts, http.MethodGet, "/addons/instances/panel.js", "", srv.token, "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("instances panel.js: status=%d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "javascript") {
		t.Fatalf("panel.js content-type=%q", ct)
	}

	// посторонние имена и неизвестный аддон — 404
	resp, _ = webReq(t, ts, http.MethodGet, "/addons/instances/evil.js", "", srv.token, "", "")
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("non-whitelisted asset: status=%d", resp.StatusCode)
	}
	resp, _ = webReq(t, ts, http.MethodGet, "/addons/nope/panel.js", "", srv.token, "", "")
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown addon asset: status=%d", resp.StatusCode)
	}

	// выключаем — статика 404, ядро живо
	resp, _ = webReq(t, ts, http.MethodPost, "/api/addons/instances", `{"enabled":false}`, srv.token, "", "application/json")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("toggle instances: status=%d", resp.StatusCode)
	}
	resp, _ = webReq(t, ts, http.MethodGet, "/addons/instances/panel.js", "", srv.token, "", "")
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("disabled addon asset: status=%d, want 404", resp.StatusCode)
	}
	resp, _ = webReq(t, ts, http.MethodGet, "/", "", srv.token, "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("index must survive disabled addon: status=%d", resp.StatusCode)
	}

	// включаем обратно (не оставляем выключенным для других тестов)
	resp, _ = webReq(t, ts, http.MethodPost, "/api/addons/instances", `{"enabled":true}`, srv.token, "", "application/json")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("re-enable instances: status=%d", resp.StatusCode)
	}
	resp, _ = webReq(t, ts, http.MethodGet, "/addons/instances/panel.js", "", srv.token, "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("re-enabled addon asset: status=%d", resp.StatusCode)
	}
}
