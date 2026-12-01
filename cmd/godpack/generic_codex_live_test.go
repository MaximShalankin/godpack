package main

// generic_codex_live_test.go — живая приёмка D2: Codex в
// OSS-режиме через тот же tmux/ready/startup путь, что и адаптер.
// По умолчанию skip; запуск:
//
//	GODPACK_LIVE_GENERIC=1 go test ./cmd/godpack -run CodexLive -v

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/MaximShalankin/godpack/internal/harness/generic"
	"github.com/MaximShalankin/godpack/internal/tmuxx"
)

func TestGenericCodexLive(t *testing.T) {
	if os.Getenv("GODPACK_LIVE_GENERIC") == "" {
		t.Skip("set GODPACK_LIVE_GENERIC=1 for live Codex test")
	}
	if tmuxx.Bin() == "" {
		t.Skip("tmux not installed")
	}
	if _, err := exec.LookPath("codex"); err != nil {
		t.Skip("codex not installed")
	}
	dir := t.TempDir()
	sess := fmt.Sprintf("gp-codex-live-%d", os.Getpid())
	p, err := generic.NewProfile("codex",
		[]string{"--oss", "-m", "qwen3:4b-instruct-2507-q4_K_M"},
		`Ctrl\+T transcript`, `Press Enter to continue`, []string{"Enter"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := tmuxx.CreateCommandSession(sess, dir, p.Bin, p.Args); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = exec.Command(tmuxx.Bin(), "kill-session", "-t", sess).Run() })

	if err := waitForGenericReady(sess, p); err != nil {
		t.Fatalf("ready: %v", err)
	}
	// Тот же путь, что у deliverUserText: bracketed paste + Enter.
	if err := tmuxx.SendText(sess, "Reply with exactly SPIKE_OK and nothing else. Do not run tools."); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	deadline := time.Now().Add(45 * time.Second)
	for time.Now().Before(deadline) {
		screen, err := tmuxx.CapturePane(sess, 0)
		if err == nil && hasScreenLine(screen, "> SPIKE_OK") {
			t.Logf("SPIKE_OK observed after %s", time.Since(start))
			return
		}
		time.Sleep(300 * time.Millisecond)
	}
	screen, _ := tmuxx.CapturePane(sess, 0)
	t.Fatalf("response not observed; screen:\n%s", screen)
}

func hasScreenLine(screen, want string) bool {
	for _, line := range strings.Split(screen, "\n") {
		if strings.TrimSpace(line) == want {
			return true
		}
	}
	return false
}
