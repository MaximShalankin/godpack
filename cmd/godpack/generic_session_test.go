package main

// generic_session_test.go — D1/D2 conformance на фейковом CLI:
// стартовый диалог закрывается startup_keys, готовность ловится по
// ready_regex, ввод доходит до процесса. Пропускается без tmux (CI).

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

func TestGenericSessionReadyStartupAndInput(t *testing.T) {
	if tmuxx.Bin() == "" {
		t.Skip("tmux not installed")
	}
	dir := t.TempDir()
	sess := fmt.Sprintf("gp-generic-test-%d", os.Getpid())
	script := `printf 'startup: Press Enter to continue\n'; read _; printf 'READY Ctrl+T transcript\n'; while read line; do printf 'GOT:%s\n' "$line"; done`
	p, err := generic.NewProfile("/bin/sh", []string{"-c", script},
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
	if err := exec.Command(tmuxx.Bin(), "send-keys", "-t", sess, "-l", "hello").Run(); err != nil {
		t.Fatal(err)
	}
	if err := exec.Command(tmuxx.Bin(), "send-keys", "-t", sess, "C-m").Run(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		screen, err := tmuxx.CapturePane(sess, 0)
		if err == nil && strings.Contains(screen, "GOT:hello") {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	screen, _ := tmuxx.CapturePane(sess, 0)
	t.Fatalf("input not observed; screen:\n%s", screen)
}
