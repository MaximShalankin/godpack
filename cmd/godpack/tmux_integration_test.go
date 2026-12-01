package main

// Integration tests for the tmux session lifecycle (п.1/п.2).
// They drive a real tmux server and — in TestCreateSessionMechanics — a real
// claude instance, so they are skipped unless TGTMUX_INTEGRATION=1:
//
//	TGTMUX_INTEGRATION=1 go test -run TestCreateSessionMechanics -v -timeout 120s
//	TGTMUX_INTEGRATION=1 go test -run TestKillWaitsForLingerer -v -timeout 60s

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MaximShalankin/godpack/internal/tmuxx"
)

func requireIntegration(t *testing.T) {
	t.Helper()
	if os.Getenv("TGTMUX_INTEGRATION") == "" {
		t.Skip("set TGTMUX_INTEGRATION=1 to run tmux/claude integration tests")
	}
	initPaths()
	if tmuxx.Bin() == "" || godpackPath == "" {
		t.Skip("tmux/godpack not found")
	}
}

func tmuxOutput(t *testing.T, args ...string) string {
	t.Helper()
	out, err := exec.Command(tmuxx.Bin(), args...).Output()
	if err != nil {
		t.Fatalf("tmux %v: %v", args, err)
	}
	return string(out)
}

// TestCreateSessionMechanics exercises the full п.1 flow: a fresh
// workdir (untrusted → trust dialog), direct pane command, dialog accepted on
// sight, and createTmuxSession returning only once the real input prompt is up.
func TestCreateSessionMechanics(t *testing.T) {
	requireIntegration(t)

	dir, err := os.MkdirTemp("", "tgtmux-mech")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)

	const sess = "claude-zzmech"
	start := time.Now()
	if err := createTmuxSession(sess, "zzmech", dir, false); err != nil {
		t.Fatalf("createTmuxSession: %v", err)
	}
	t.Logf("createTmuxSession returned in %s", time.Since(start))

	if !tmuxSessionExists(sess) {
		t.Fatal("session does not exist after create")
	}
	startCmd := tmuxOutput(t, "list-panes", "-s", "-t", sess, "-F", "#{pane_start_command}")
	t.Logf("pane_start_command: %s", strings.TrimSpace(startCmd))
	if !strings.Contains(startCmd, "zsh -l -c") {
		t.Errorf("pane_start_command lacks 'zsh -l -c': %s", startCmd)
	}

	pane := tmuxOutput(t, "capture-pane", "-t", sess, "-p", "-S", "-30")
	t.Logf("pane content after create:\n%s", pane)
	// "❯" alone is also the trust dialog's selection marker; after the fix the
	// function only returns on the real prompt, so plain "❯ " (input line)
	// without dialog text must be visible here.
	if strings.Contains(pane, "trust this folder") || strings.Contains(pane, "Do you trust") {
		t.Errorf("trust dialog still on screen after createTmuxSession returned")
	}
	if !strings.Contains(pane, "❯") {
		t.Errorf("claude prompt ❯ not visible after createTmuxSession")
	}

	// п.2: kill with wait — pane processes must be gone on return.
	if err := killTmuxSessionAndWait(sess, 10*time.Second); err != nil {
		t.Fatalf("killTmuxSessionAndWait: %v", err)
	}
	if tmuxSessionExists(sess) {
		t.Error("session still exists after kill+wait")
	}
}

// TestKillWaitsForLingerer verifies the wait actually waits: a process that
// ignores SIGHUP keeps the pty busy, so killTmuxSessionAndWait must hit its
// timeout and report survivors instead of returning early.
func TestKillWaitsForLingerer(t *testing.T) {
	requireIntegration(t)

	const sess = "claude-zzlinger"
	if err := exec.Command(tmuxx.Bin(), "new-session", "-d", "-s", sess,
		"/bin/zsh", "-l", "-c", "trap '' HUP; exec sleep 30").Run(); err != nil {
		t.Fatal(err)
	}
	// Capture the tty while the session still exists; killTmuxSessionAndWait
	// destroys it, so the deferred cleanup must not query tmux again.
	tty := strings.TrimSpace(tmuxOutput(t, "list-panes", "-s", "-t", sess, "-F", "#{pane_tty}"))
	defer func() {
		exec.Command(tmuxx.Bin(), "kill-session", "-t", sess).Run() // no-op if gone
		if out, err := exec.Command("ps", "-o", "pid=", "-t", tty).Output(); err == nil {
			for _, p := range strings.Fields(string(out)) {
				exec.Command("kill", p).Run()
			}
		}
	}()
	time.Sleep(500 * time.Millisecond) // let the pane spawn

	err := killTmuxSessionAndWait(sess, 2*time.Second)
	if err == nil {
		t.Fatal("expected timeout error for SIGHUP-ignoring process, got nil")
	}
	if !strings.Contains(err.Error(), "still hold") {
		t.Errorf("error does not mention survivors: %v", err)
	}
}

// TestPasteBufferMechanics exercises the Phase 1 paste path against
// a real tmux server: two scratch sessions running `tee` into files receive
// concurrent multiline payloads with quotes/backticks/emoji. Each file must
// contain exactly its own session's payloads (named per-session buffers +
// per-session mutex — no cross-talk), and no tgtmux-* buffer may leak.
func TestPasteBufferMechanics(t *testing.T) {
	requireIntegration(t)

	dir := t.TempDir()
	sessA, sessB := "claude-zzpaste-a", "claude-zzpaste-b"
	fileA := dir + "/a.txt"
	fileB := dir + "/b.txt"

	for _, tc := range [][2]string{{sessA, fileA}, {sessB, fileB}} {
		if err := exec.Command(tmuxx.Bin(), "new-session", "-d", "-s", tc[0], "tee", tc[1]).Run(); err != nil {
			t.Fatalf("new-session %s: %v", tc[0], err)
		}
		defer exec.Command(tmuxx.Bin(), "kill-session", "-t", tc[0]).Run()
	}
	time.Sleep(500 * time.Millisecond) // let tee start

	payload := func(tag rune, i int) string {
		return fmt.Sprintf("PAYLOAD-%c-%d-begin\nmiddle 'quotes' `bt` $VAR ❯ 🔥\nend-%c-%d", tag, i, tag, i)
	}

	const n = 4
	var wg sync.WaitGroup
	for _, tc := range []struct {
		sess string
		tag  rune
	}{{sessA, 'A'}, {sessB, 'B'}} {
		for i := 0; i < n; i++ {
			wg.Add(1)
			go func(sess string, tag rune, i int) {
				defer wg.Done()
				if err := sendToTmux(sess, payload(tag, i)); err != nil {
					t.Errorf("sendToTmux(%s): %v", sess, err)
				}
			}(tc.sess, tc.tag, i)
		}
	}
	wg.Wait()
	time.Sleep(500 * time.Millisecond) // let tee flush

	for _, tc := range []struct {
		file  string
		self  rune
		other rune
	}{{fileA, 'A', 'B'}, {fileB, 'B', 'A'}} {
		data, err := os.ReadFile(tc.file)
		if err != nil {
			t.Fatalf("read %s: %v", tc.file, err)
		}
		content := string(data)
		if got := strings.Count(content, fmt.Sprintf("PAYLOAD-%c-", tc.self)); got != n {
			t.Errorf("%s: own payload count = %d, want %d\ncontent:\n%s", tc.file, got, n, content)
		}
		if strings.Contains(content, fmt.Sprintf("PAYLOAD-%c-", tc.other)) {
			t.Errorf("%s: cross-contamination from other session\ncontent:\n%s", tc.file, content)
		}
		if strings.Contains(content, "middle 'quotes' `bt` $VAR ❯ 🔥") == false {
			t.Errorf("%s: special chars distorted\ncontent:\n%s", tc.file, content)
		}
	}

	// No buffer leak: -d deletes after paste, deferred delete covers errors.
	if out, err := exec.Command(tmuxx.Bin(), "list-buffers").Output(); err == nil {
		if strings.Contains(string(out), "godpack-") {
			t.Errorf("tgtmux-* buffers leaked:\n%s", out)
		}
	}
}

// TestPaneHasDraft verifies the unsubmitted-input heuristic used by the
// automation spawn policy (камень п.7б): a visible ❯-line with
// content = draft (don't kill), empty/absent = safe. A missing session must
// report "draft" — the safe side.
func TestPaneHasDraft(t *testing.T) {
	requireIntegration(t)

	if !paneHasDraft("claude-zzdraft-nonexistent") {
		t.Error("missing session must report draft=true (safe side)")
	}

	const sess = "claude-zzdraft"
	// cat echoes input via the tty line discipline (bash --norc strips ❯ in a
	// non-UTF-8 locale — verified 2026-09-18; that broke this simulation).
	if err := exec.Command(tmuxx.Bin(), "new-session", "-d", "-s", sess, "cat").Run(); err != nil {
		t.Fatal(err)
	}
	defer exec.Command(tmuxx.Bin(), "kill-session", "-t", sess).Run()
	time.Sleep(400 * time.Millisecond)

	if paneHasDraft(sess) {
		t.Error("clean pane must not look like a draft")
	}

	// Simulate Claude's input line with unsubmitted text.
	exec.Command(tmuxx.Bin(), "send-keys", "-t", sess, "-l", "❯ draft text").Run()
	time.Sleep(200 * time.Millisecond)
	if !paneHasDraft(sess) {
		t.Error("typed text after ❯ must be detected as draft")
	}

	// Clear the line (C-u) — no draft anymore.
	exec.Command(tmuxx.Bin(), "send-keys", "-t", sess, "C-u").Run()
	time.Sleep(200 * time.Millisecond)
	if paneHasDraft(sess) {
		t.Error("cleared input line must not be a draft")
	}
}
