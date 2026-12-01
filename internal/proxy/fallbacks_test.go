package proxy

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/MaximShalankin/godpack/internal/config"
)

func TestParseFallbackMetrics(t *testing.T) {
	text := `# HELP litellm_deployment_successful_fallbacks successful
# TYPE litellm_deployment_successful_fallbacks counter
litellm_deployment_successful_fallbacks{requested_model="k3",fallback_model="glm-5.1",api_key_hash="",team="t1"} 2.0
litellm_deployment_successful_fallbacks{requested_model="k3",fallback_model="glm-5.1",api_key_hash="",team="t2"} 1.0
litellm_deployment_failed_fallbacks_total{requested_model="k3",fallback_model="deepseek-flash"} 4.0
litellm_deployment_successful_fallbacks_total{requested_model="a\"b",fallback_model="c\\d"} 7.0
litellm_deployment_successful_fallbacks_created{requested_model="a\"b",fallback_model="c\\d"} 1.795e+09
litellm_total_requests 999
`
	got := ParseFallbackMetrics(text)
	if len(got) != 3 {
		t.Fatalf("series = %d (%+v), want 3", len(got), got)
	}
	byKey := make(map[string]FallbackCounter)
	for _, c := range got {
		byKey[c.Key()] = c
	}
	ok := byKey[fallbackKey("k3", "glm-5.1", false)]
	if ok.Value != 3.0 {
		t.Fatalf("aggregated k3→glm-5.1 = %v, want 3", ok.Value)
	}
	failed := byKey[fallbackKey("k3", "deepseek-flash", true)]
	if !failed.Failed || failed.Value != 4.0 {
		t.Fatalf("failed series = %+v", failed)
	}
	esc := byKey[fallbackKey(`a"b`, `c\d`, false)]
	if esc.Value != 7.0 {
		t.Fatalf("escaped labels = %+v", esc)
	}
}

func metricsHandler(t *testing.T, mu *sync.Mutex, body *string) http.Handler {
	t.Helper()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/metrics/" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer master-test" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		mu.Lock()
		_, _ = w.Write([]byte(*body))
		mu.Unlock()
	})
}

func TestFallbackWatcherEmitsDeltas(t *testing.T) {
	var mu sync.Mutex
	body := ""
	srv := httptest.NewServer(metricsHandler(t, &mu, &body))
	defer srv.Close()

	cfg := &config.Config{Proxies: map[string]config.ProxyConfig{
		"litellm": {
			HealthURL: srv.URL + "/health/liveliness",
			Env:       map[string]string{"LITELLM_MASTER_KEY": "master-test"},
		},
	}}
	var events []FallbackEvent
	statePath := filepath.Join(t.TempDir(), "fallback-counters.json")
	w := &FallbackWatcher{
		Config:    func() *config.Config { return cfg },
		StatePath: statePath,
		Emit:      func(ev FallbackEvent) { events = append(events, ev) },
	}
	setBody := func(s string) {
		mu.Lock()
		body = s
		mu.Unlock()
	}

	// Первый опрос — только baseline, события не выдумываем.
	setBody(`litellm_deployment_successful_fallbacks{requested_model="k3",fallback_model="glm-5.1"} 2.0
litellm_deployment_failed_fallbacks{requested_model="k3",fallback_model="deepseek-flash"} 1.0
`)
	if err := w.Scan(context.Background()); err != nil {
		t.Fatalf("scan baseline: %v", err)
	}
	if len(events) != 0 {
		t.Fatalf("baseline emitted events: %+v", events)
	}
	if _, err := os.Stat(statePath); err != nil {
		t.Fatalf("state file: %v", err)
	}

	// Рост обоих счётчиков — два события с дельтами.
	setBody(`litellm_deployment_successful_fallbacks{requested_model="k3",fallback_model="glm-5.1"} 5.0
litellm_deployment_failed_fallbacks{requested_model="k3",fallback_model="deepseek-flash"} 1.0
`)
	if err := w.Scan(context.Background()); err != nil {
		t.Fatalf("scan growth: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("events = %+v, want 1", events)
	}
	if ev := events[0]; ev.Requested != "k3" || ev.Fallback != "glm-5.1" || ev.Count != 3 || ev.Failed {
		t.Fatalf("event = %+v, want k3→glm-5.1 count 3 success", ev)
	}

	// Без изменений — тишина.
	if err := w.Scan(context.Background()); err != nil {
		t.Fatalf("scan no change: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("no-change emitted events: %+v", events)
	}

	// Рестарт LiteLLM: счётчики меньше — baseline, не события.
	setBody(`litellm_deployment_successful_fallbacks{requested_model="k3",fallback_model="glm-5.1"} 1.0
`)
	events = nil
	if err := w.Scan(context.Background()); err != nil {
		t.Fatalf("scan reset: %v", err)
	}
	if len(events) != 0 {
		t.Fatalf("reset emitted events: %+v", events)
	}

	// После reset дельта считается от нового baseline.
	setBody(`litellm_deployment_successful_fallbacks{requested_model="k3",fallback_model="glm-5.1"} 2.0
`)
	if err := w.Scan(context.Background()); err != nil {
		t.Fatalf("scan after reset: %v", err)
	}
	if len(events) != 1 || events[0].Count != 1 {
		t.Fatalf("post-reset events = %+v, want one count=1", events)
	}
}

func TestFallbackWatcherErrors(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), "state.json")
	var lastSeen string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lastSeen = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()

	w := &FallbackWatcher{
		Config: func() *config.Config {
			return &config.Config{Proxies: map[string]config.ProxyConfig{
				"litellm": {HealthURL: srv.URL + "/health/liveliness",
					Env: map[string]string{"LITELLM_MASTER_KEY": "master-test"}},
			}}
		},
		StatePath: statePath,
	}
	if err := w.Scan(context.Background()); err == nil {
		t.Fatal("scan: expected metrics error, got nil")
	}
	if lastSeen != "Bearer master-test" {
		t.Fatalf("Authorization = %q", lastSeen)
	}
	if _, err := os.Stat(statePath); !os.IsNotExist(err) {
		t.Fatalf("state written on error: %v", err)
	}

	// Нет LITELLM_MASTER_KEY — явная ошибка, без сети.
	cfg := &config.Config{Proxies: map[string]config.ProxyConfig{
		"litellm": {HealthURL: srv.URL + "/health/liveliness"},
	}}
	w.Config = func() *config.Config { return cfg }
	if err := w.Scan(context.Background()); err == nil {
		t.Fatal("scan without master key: expected error")
	}

	// Нет прокси litellm — тихий no-op.
	cfg.Proxies = map[string]config.ProxyConfig{}
	if err := w.Scan(context.Background()); err != nil {
		t.Fatalf("scan without proxy: %v", err)
	}
}
