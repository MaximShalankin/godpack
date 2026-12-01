package main

// pins_emit_test.go — T6 fail-open: хук не блокируется
// недоступным pins API и не падает без токена.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	hooks "github.com/MaximShalankin/godpack/internal/harness/claudecode/hooks"
)

func TestEmitHookPinFailsOpenWithoutListener(t *testing.T) {
	home := isolateHome(t)
	dir := filepath.Join(home, ".godpack")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "api-token"), []byte("test-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{UI: UIConfig{Port: 1, Enabled: true}}
	start := time.Now()
	emitHookPin(cfg, hooks.PinEvent{
		Event: "tool_end", Session: "s", Source: "hook",
		Payload: map[string]any{"event": "tool_end"},
	})
	if d := time.Since(start); d > 500*time.Millisecond {
		t.Fatalf("emitHookPin blocked for %s", d)
	}
}

func TestEmitHookPinRoutesDedicatedPin(t *testing.T) {
	stubHostContainer(t)
	home := isolateHome(t)
	dir := filepath.Join(home, ".godpack")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "api-token"), []byte("test-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	var gotPath string
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		_ = json.NewDecoder(r.Body).Decode(&got)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil {
		t.Fatal(err)
	}

	emitHookPin(&Config{UI: UIConfig{Port: port, Enabled: true}}, hooks.PinEvent{
		Pin: "in.vault.note", Session: "s", Source: "hook",
		Payload: map[string]any{"path": "vault/x.md"},
	})

	if gotPath != "/api/pins/emit/in.vault.note" {
		t.Fatalf("path=%q", gotPath)
	}
	if got["session"] != "s" {
		t.Fatalf("body=%v", got)
	}
	payload, _ := got["payload"].(map[string]any)
	if payload["path"] != "vault/x.md" {
		t.Fatalf("payload=%v", got)
	}
	if _, ok := got["event"]; ok {
		t.Fatalf("лишний top-level event: %v", got)
	}
}

func TestEmitGitHookPinRoutesSession(t *testing.T) {
	stubHostContainer(t)
	home := isolateHome(t)
	dir := filepath.Join(home, ".godpack")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "api-token"), []byte("test-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()

	var gotPath string
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		_ = json.NewDecoder(r.Body).Decode(&got)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil {
		t.Fatal(err)
	}
	cfg := &Config{
		UI:       UIConfig{Port: port, Enabled: true},
		Sessions: map[string]*SessionInfo{"proj": {Path: root}},
	}

	emitGitHookPin(cfg, root, "pre-commit", map[string]any{"branch": "main", "paths": 2})

	if gotPath != "/api/pins/emit/in.git.hook" {
		t.Fatalf("path=%q", gotPath)
	}
	if got["session"] != "proj" || got["source"] != "git" {
		t.Fatalf("body=%v", got)
	}
	payload, _ := got["payload"].(map[string]any)
	if payload["hook"] != "pre-commit" || payload["branch"] != "main" ||
		payload["paths"] != float64(2) || payload["repo"] != filepath.Base(root) {
		t.Fatalf("payload=%v", payload)
	}
}

func TestEmitHookPinWithoutTokenIsNoop(t *testing.T) {
	isolateHome(t)
	start := time.Now()
	emitHookPin(&Config{}, hooks.PinEvent{Event: "tool_end", Session: "s"})
	if d := time.Since(start); d > 50*time.Millisecond {
		t.Fatalf("no-token path took %s", d)
	}
}
