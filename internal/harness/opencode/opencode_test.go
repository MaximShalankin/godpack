package opencode

// Тесты opencode-harness (порция 8а): клиент, SSE-парсер и
// мост — против httptest-фейка; реальный opencode в тестах не гоняем.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

// fakeServer — минимальный opencode API для тестов.
func fakeServer(t *testing.T) (*httptest.Server, *map[string]string) {
	t.Helper()
	got := map[string]string{}
	mux := http.NewServeMux()
	mux.HandleFunc("/global/health", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("/session", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"id":"ses_test1","title":"t","directory":"/tmp/x"}`)
	})
	mux.HandleFunc("/session/ses_test1/prompt_async", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		if parts, ok := body["parts"].([]any); ok && len(parts) > 0 {
			if p, ok := parts[0].(map[string]any); ok {
				got["prompt"] = fmt.Sprint(p["text"])
			}
		}
		if m, ok := body["model"].(map[string]any); ok {
			got["model"] = fmt.Sprint(m["providerID"]) + "/" + fmt.Sprint(m["modelID"])
		}
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("/session/ses_test1/abort", func(w http.ResponseWriter, r *http.Request) {
		got["abort"] = "1"
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("/session/ses_test1/message", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `[
		 {"info":{"id":"m1","role":"user"},"parts":[{"type":"text","text":"привет"}]},
		 {"info":{"id":"m2","role":"assistant","tokens":{"total":10,"input":7,"output":3}},"parts":[{"type":"text","text":"ок"}]}
		]`)
	})
	mux.HandleFunc("/event", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fl := w.(http.Flusher)
		for _, line := range []string{
			`{"type":"server.connected","properties":{}}`,
			`{"type":"message.updated","properties":{"sessionID":"ses_other","info":{"id":"x"}}}`,
			`{"type":"message.part.updated","properties":{"sessionID":"ses_test1"}}`,
			`{"type":"session.idle","properties":{"sessionID":"ses_test1"}}`,
		} {
			fmt.Fprintf(w, "data: %s\n\n", line)
			fl.Flush()
		}
		<-r.Context().Done() // держим поток открытым, как настоящий SSE
	})
	return httptest.NewServer(mux), &got
}

func TestClientBasics(t *testing.T) {
	srv, got := fakeServer(t)
	defer srv.Close()
	c := NewClient(srv.URL)

	if err := c.Health(); err != nil {
		t.Fatal(err)
	}
	oc, err := c.CreateSession("test")
	if err != nil || oc.ID != "ses_test1" {
		t.Fatalf("create: %+v %v", oc, err)
	}
	if err := c.PromptAsync(oc.ID, "привет", &ModelRef{ProviderID: "mlinside", ID: "deepseek/v4"}); err != nil {
		t.Fatal(err)
	}
	if (*got)["prompt"] != "привет" || (*got)["model"] != "mlinside/deepseek/v4" {
		t.Fatalf("prompt body: %+v", *got)
	}
	if err := c.Abort(oc.ID); err != nil || (*got)["abort"] != "1" {
		t.Fatalf("abort: %v %v", err, *got)
	}
	text, tok, err := c.LastAssistantText(oc.ID)
	if err != nil || text != "ок" {
		t.Fatalf("last assistant: %q %v", text, err)
	}
	if tok == nil || tok.Output != 3 || tok.Input != 7 {
		t.Fatalf("tokens: %+v", tok)
	}
}

func TestSSEBridgeFilter(t *testing.T) {
	srv, _ := fakeServer(t)
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var got []Event
	done := make(chan struct{})
	go func() {
		defer close(done)
		RunBridge(ctx, srv.URL, "ses_test1", func(ev Event) {
			got = append(got, ev)
			if ev.Type == "session.idle" {
				cancel()
			}
		})
	}()
	<-done

	var types []string
	for _, ev := range got {
		types = append(types, ev.Type)
	}
	joined := strings.Join(types, ",")
	// ses_other отфильтрован, server.connected (без sessionID) проходит
	if !strings.Contains(joined, "server.connected") ||
		!strings.Contains(joined, "message.part.updated") ||
		!strings.Contains(joined, "session.idle") {
		t.Fatalf("events: %v", types)
	}
	if strings.Contains(joined, "message.updated") {
		t.Fatalf("чужая сессия должна фильтроваться: %v", types)
	}
}

func TestListenRegexp(t *testing.T) {
	m := listenRe.FindStringSubmatch("opencode server listening on http://127.0.0.1:14099")
	if len(m) != 2 || m[1] != "http://127.0.0.1:14099" {
		t.Fatalf("listenRe: %v", m)
	}
	s := &Server{Base: "http://127.0.0.1:14099"}
	if s.Port() != "14099" {
		t.Fatalf("port=%q", s.Port())
	}
}

func TestHarnessContract(t *testing.T) {
	var h OpenCode
	if h.Name() != "opencode" {
		t.Fatal(h.Name())
	}
	if h.TranscriptDir("/x") != "" {
		t.Fatal("transcript dir must be empty (API, не файлы)")
	}
	s := NewServerSession("/tmp/x", "t", nil)
	if s.TranscriptSource() != "" {
		t.Fatal("no file transcript")
	}
	if err := s.Send("hi"); err == nil {
		t.Fatal("send before start must fail")
	}
}

// TestLiveServerSpawn — ручной прогон против настоящего бинаря
// (TGTMUX_LIVE_OPENCODE=1 go test ./internal/harness/opencode -run Live).
// По умолчанию пропускается: требует установленный opencode.
func TestLiveServerSpawn(t *testing.T) {
	if os.Getenv("TGTMUX_LIVE_OPENCODE") == "" {
		t.Skip("live-тест: TGTMUX_LIVE_OPENCODE=1")
	}
	if FindBinary() == "" {
		t.Skip("opencode не установлен")
	}
	dir := t.TempDir()
	sess := NewServerSession(dir, "tgtmux-spike", nil)
	if err := sess.Start(); err != nil {
		t.Fatal(err)
	}
	if sess.SessionID() == "" || sess.BaseURL() == "" {
		t.Fatalf("session=%q base=%q", sess.SessionID(), sess.BaseURL())
	}
	defer StopServer(dir)
	// повторный Start — идемпотентен (тот же сервер из реестра)
	sess2 := NewServerSession(dir, "tgtmux-spike-2", nil)
	if err := sess2.Start(); err != nil {
		t.Fatal(err)
	}
	if sess2.BaseURL() != sess.BaseURL() {
		t.Fatalf("registry: разные серверы: %q vs %q", sess2.BaseURL(), sess.BaseURL())
	}
	if err := StopServer(dir); err != nil {
		t.Fatal(err)
	}
	if err := NewClient(sess.BaseURL()).Health(); err == nil {
		t.Fatal("сервер должен умереть после StopServer")
	}
}
