package main

// Тесты вайринга opencode (порция 8б): доставка через REST,
// SSE-мост → eventlog/Telegram, adopt живого сервера.

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/MaximShalankin/godpack/internal/automation"
	"github.com/MaximShalankin/godpack/internal/eventlog"
	"github.com/MaximShalankin/godpack/internal/harness/opencode"
)

// fakeOCServer — минимальный opencode API для тестов вайринга.
func fakeOCServer(t *testing.T) (*httptest.Server, *map[string]string) {
	t.Helper()
	got := map[string]string{}
	mux := http.NewServeMux()
	mux.HandleFunc("/global/health", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("/session", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"id":"ses_fake1","title":"t","directory":"/tmp/x"}`)
	})
	mux.HandleFunc("/session/ses_fake/prompt_async", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		if parts, ok := body["parts"].([]any); ok && len(parts) > 0 {
			if p, ok := parts[0].(map[string]any); ok {
				got["prompt"] = fmt.Sprint(p["text"])
			}
		}
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("/session/ses_fake/message", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `[
		 {"info":{"id":"m1","role":"user"},"parts":[{"type":"text","text":"привет"}]},
		 {"info":{"id":"m2","role":"assistant"},"parts":[{"type":"text","text":"готово, босс"}]}
		]`)
	})
	mux.HandleFunc("/session/ses_fake/abort", func(w http.ResponseWriter, r *http.Request) {
		got["abort"] = "1"
		w.WriteHeader(http.StatusNoContent)
	})
	return httptest.NewServer(mux), &got
}

func fakeOCPort(t *testing.T, srv *httptest.Server) int {
	t.Helper()
	portStr, _ := strings.CutPrefix(srv.URL, "http://127.0.0.1:")
	port, err := strconv.Atoi(portStr)
	if err != nil {
		t.Fatalf("port from %q: %v", srv.URL, err)
	}
	return port
}

func markerExists(name string) bool {
	_, err := os.Stat(automation.BusyMarkerPath(name))
	return err == nil
}

// deliverUserText для opencode-сессии: prompt уходит на сервер, событие
// user_message в eventlog, busy-маркер поднят. Без tmux.
func TestDeliverToOpenCode(t *testing.T) {
	isolateHome(t)
	srv, got := fakeOCServer(t)
	defer srv.Close()
	port := fakeOCPort(t, srv)

	name := "octest" + strconv.FormatInt(time.Now().UnixNano()%100000, 10)
	cfg := &Config{
		BotToken: "x", ChatID: 1, GroupID: -100,
		Sessions: map[string]*SessionInfo{
			name: {TopicID: 7, Path: t.TempDir(), Harness: "opencode", AgentSessionID: "ses_fake", AgentPort: port},
		},
	}
	if err := saveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	defer automation.ClearBusy(name)

	res, err := deliverUserText(cfg, name, "сделай дело", eventlog.SourceTelegram, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Kind != DeliverySent {
		t.Fatalf("kind=%v", res.Kind)
	}
	if (*got)["prompt"] != "сделай дело" {
		t.Fatalf("prompt=%q", (*got)["prompt"])
	}
	// busy-маркер поднят (фида → working)
	if !markerExists(name) {
		t.Fatal("busy marker must exist after send")
	}
	// user_message записан в eventlog
	l, err := eventlog.Default()
	if err != nil {
		t.Fatal(err)
	}
	qr, err := l.Query(eventlog.Filter{Session: name, Types: []eventlog.Type{eventlog.TypeUserMessage}})
	if err != nil || len(qr.Events) != 1 {
		t.Fatalf("events: %v %+v", err, qr.Events)
	}
	// Детерминированно гасим reconcile-горутину моста: cancel + пауза,
	// чтобы она не пережила тест (ctx-гейт в ensureOCBridge).
	stopOCBridge(name)
	time.Sleep(50 * time.Millisecond)
}

// Мост: session.idle → последний assistant-текст в eventlog + notify;
// дедуп по тексту; busy снят.
func TestOCBridgeIdleDeliversAnswer(t *testing.T) {
	isolateHome(t)
	srv, _ := fakeOCServer(t)
	defer srv.Close()
	port := fakeOCPort(t, srv)
	base := srv.URL

	name := "ocbridge" + strconv.FormatInt(time.Now().UnixNano()%100000, 10)
	info := &SessionInfo{TopicID: 7, Path: "/tmp/x", Harness: "opencode", AgentSessionID: "ses_fake", AgentPort: port}

	// notifyOCTopic читает конфиг из store — кладём сессию на диск.
	cfg := &Config{
		BotToken: "x", ChatID: 1, GroupID: -100,
		Sessions: map[string]*SessionInfo{name: info},
	}
	if err := saveConfig(cfg); err != nil {
		t.Fatal(err)
	}

	var notified []string
	old := ocNotify
	ocNotify = func(cfg *Config, i *SessionInfo, text string) { notified = append(notified, text) }
	t.Cleanup(func() { ocNotify = old })

	automation.MarkBusy(name)
	defer automation.ClearBusy(name)

	handleOCEvent(name, info, base, opencode.Event{Type: "session.idle", Properties: json.RawMessage(`{"sessionID":"ses_fake"}`)})

	// busy снят
	if markerExists(name) {
		t.Fatal("busy marker must be cleared on idle")
	}
	// событие assistant_message в eventlog
	l, _ := eventlog.Default()
	qr, err := l.Query(eventlog.Filter{Session: name, Types: []eventlog.Type{eventlog.TypeAssistantMessage}})
	if err != nil || len(qr.Events) != 1 || qr.Events[0].Text != "готово, босс" {
		t.Fatalf("events: %v %+v", err, qr.Events)
	}
	// notify ушёл в топик
	if len(notified) != 1 || notified[0] != "готово, босс" {
		t.Fatalf("notified=%v", notified)
	}

	// повторный idle с тем же текстом — дедуп
	handleOCEvent(name, info, base, opencode.Event{Type: "session.idle", Properties: json.RawMessage(`{"sessionID":"ses_fake"}`)})
	if len(notified) != 1 {
		t.Fatalf("dedup: notified=%v", notified)
	}
	qr2, _ := l.Query(eventlog.Filter{Session: name, Types: []eventlog.Type{eventlog.TypeAssistantMessage}})
	if len(qr2.Events) != 1 {
		t.Fatalf("dedup events: %+v", qr2.Events)
	}
}

// Мост: session.status busy → busy-маркер.
func TestOCBridgeBusyStatus(t *testing.T) {
	isolateHome(t)
	name := "ocbusy" + strconv.FormatInt(time.Now().UnixNano()%100000, 10)
	info := &SessionInfo{TopicID: 1, Harness: "opencode"}
	defer automation.ClearBusy(name)

	handleOCEvent(name, info, "http://127.0.0.1:1", opencode.Event{
		Type:       "session.status",
		Properties: json.RawMessage(`{"sessionID":"ses_fake","status":{"type":"busy"}}`),
	})
	if !markerExists(name) {
		t.Fatal("busy marker after status busy")
	}
}

// Adopt: живой сервер подбирается по известному порту, мёртвый — нет.
func TestOCAdopt(t *testing.T) {
	srv, _ := fakeOCServer(t)
	defer srv.Close()
	port := fakeOCPort(t, srv)
	dir := t.TempDir()

	s, err := opencode.EnsureServerAdopt(dir, port)
	if err != nil {
		t.Fatal(err)
	}
	if s.BaseURL() != srv.URL {
		t.Fatalf("adopted %q, want %q", s.BaseURL(), srv.URL)
	}
	// мёртвый порт → ошибка (спавнить нечему — бинаря может не быть, но
	// adopt обязан сначала честно промахнуться)
	if _, ok := opencode.AdoptServer(t.TempDir(), "http://127.0.0.1:1"); ok {
		t.Fatal("dead port must not adopt")
	}
	opencode.StopServer(dir)
}
