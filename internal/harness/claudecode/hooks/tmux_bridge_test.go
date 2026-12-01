package hooks

// tmux_bridge_test.go — контейнерная симуляция: tmux внутри нет, ответы
// исполняет host-сторона через файловый мост.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MaximShalankin/godpack/internal/paths"
)

func containerTestHome(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GODPACK_HOME", home)
	t.Setenv("TGTMUX_HOME", "")
	t.Setenv("GODPACK_CONTAINER", "1")
}

// fakeBridgeHost — эмуляция listener'а: отвечает на запросы в run-dir.
func fakeBridgeHost(t *testing.T, handle func(req tmuxBridgeRequest) tmuxBridgeResponse) (stop func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		for {
			select {
			case <-done:
				return
			default:
			}
			entries, _ := os.ReadDir(paths.RunDir())
			for _, e := range entries {
				name := e.Name()
				if !strings.HasPrefix(name, "tmux-bridge-") || !strings.HasSuffix(name, ".json") {
					continue
				}
				path := filepath.Join(paths.RunDir(), name)
				data, err := os.ReadFile(path)
				if err != nil {
					continue
				}
				var req tmuxBridgeRequest
				if json.Unmarshal(data, &req) != nil {
					continue
				}
				resp := handle(req)
				out, _ := json.Marshal(resp)
				_ = os.WriteFile(path+".resp", out, 0600)
				os.Remove(path)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	return func() { close(done) }
}

func TestTmuxBridgeContainerRoundTrip(t *testing.T) {
	containerTestHome(t)
	var mu sync.Mutex
	var got []tmuxBridgeRequest
	stop := fakeBridgeHost(t, func(req tmuxBridgeRequest) tmuxBridgeResponse {
		mu.Lock()
		got = append(got, req)
		mu.Unlock()
		if req.Op == "exists" {
			return tmuxBridgeResponse{OK: true, Exists: true}
		}
		return tmuxBridgeResponse{OK: true}
	})
	defer stop()

	if !tmuxExistsForHook("claude-s") {
		t.Fatal("exists: want true via bridge")
	}
	if err := tmuxSendKeysForHook("claude-s", "2"); err != nil {
		t.Fatalf("send_keys: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(got) != 2 {
		t.Fatalf("requests = %+v", got)
	}
	if got[0].Op != "exists" || got[0].Tmux != "claude-s" {
		t.Fatalf("exists request = %+v", got[0])
	}
	if got[1].Op != "send_keys" || got[1].Keys != "2" || got[1].Tmux != "claude-s" {
		t.Fatalf("send request = %+v", got[1])
	}

	entries, _ := os.ReadDir(paths.RunDir())
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "tmux-bridge-") {
			t.Fatalf("leftover bridge file %s", e.Name())
		}
	}
}

func TestTmuxBridgeExistsTimeoutFailOpen(t *testing.T) {
	containerTestHome(t)
	old := tmuxBridgeExistsTimeout
	tmuxBridgeExistsTimeout = 100 * time.Millisecond
	defer func() { tmuxBridgeExistsTimeout = old }()

	if !tmuxExistsForHook("claude-s") {
		t.Fatal("timeout must fail open (true), not abort wait-loop")
	}
}

func TestTmuxBridgeSendKeysTimeoutError(t *testing.T) {
	containerTestHome(t)
	old := tmuxBridgeSendKeysTimeout
	tmuxBridgeSendKeysTimeout = 100 * time.Millisecond
	defer func() { tmuxBridgeSendKeysTimeout = old }()

	if err := tmuxSendKeysForHook("claude-s", "2"); err == nil {
		t.Fatal("want timeout error for send_keys")
	}
}

func TestTmuxBridgeHostModeDirect(t *testing.T) {
	//: в настоящем контейнере мост активен по /.dockerenv
	// (независимо от GODPACK_CONTAINER) — host-режим здесь не проверить.
	if _, err := os.Stat("/.dockerenv"); err == nil {
		t.Skip("host-mode тест: в контейнере мост активен по /.dockerenv")
	}
	// Без GODPACK_CONTAINER мост не используется: в тестовой среде tmux
	// нет, SessionExists вернёт false напрямую (без файлов).
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GODPACK_HOME", home)
	t.Setenv("TGTMUX_HOME", "")
	t.Setenv("GODPACK_CONTAINER", "")
	t.Setenv("PATH", "/nonexistent") // tmux заведомо не найден
	if tmuxExistsForHook("no-such-session") {
		t.Fatal("host mode must use direct tmuxx (false here)")
	}
}
