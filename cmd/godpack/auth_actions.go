package main

// Общий auth-flow: Telegram /auth и web action `auth`.
// Интерактивность та же: start создаёт отдельную tmux-сессию claude-auth,
// вытаскивает OAuth URL; submit отправляет код и ждёт готовности.

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/MaximShalankin/godpack/internal/harness/claudecode"
	"github.com/MaximShalankin/godpack/internal/tmuxx"
)

func actionAuth(ctx *ActionContext, args string) error {
	arg := strings.TrimSpace(args)
	if strings.EqualFold(arg, "cancel") {
		return cancelAuthFlow(ctx.IO)
	}
	if arg != "" {
		return submitAuthCodeFlow(arg, ctx.IO)
	}
	return startAuthFlow(ctx.IO)
}

func init() {
	// Р4.1: фича регистрирует свою команду сама.
	RegisterAction("auth", "Re-authenticate Claude OAuth", actionAuth)
}

const authTimeout = 10 * time.Minute

func authCodeWaiting() bool {
	authStateMu.Lock()
	defer authStateMu.Unlock()
	return authWaitingCode
}

func cancelAuthFlow(out ActionIO) error {
	authStateMu.Lock()
	if !authWaitingCode {
		authStateMu.Unlock()
		out.Error("⚠️ No auth in progress")
		return fmt.Errorf("no auth in progress")
	}
	authWaitingCode = false
	authStateMu.Unlock()
	killTmuxSession(authTmuxSession)
	authInProgress.Unlock()
	out.Info("⏹ Auth cancelled")
	return nil
}

func authWatchdog(out ActionIO, started time.Time) {
	time.Sleep(authTimeout)
	authStateMu.Lock()
	if !authWaitingCode || !authStartedAt.Equal(started) {
		authStateMu.Unlock()
		return
	}
	authWaitingCode = false
	authStateMu.Unlock()
	killTmuxSession(authTmuxSession)
	authInProgress.Unlock()
	out.Info("⌛ Auth timeout (10m) — запусти /auth заново.")
}

func startAuthFlow(out ActionIO) error {
	if out == nil {
		return fmt.Errorf("no action IO")
	}
	if !authInProgress.TryLock() {
		out.Error("⚠️ Auth already in progress")
		return nil
	}
	out.Info("🔐 Starting Claude auth...")

	killTmuxSession(authTmuxSession)
	time.Sleep(500 * time.Millisecond)

	home, _ := os.UserHomeDir()
	if err := exec.Command(tmuxx.Bin(), "new-session", "-d", "-s", authTmuxSession, "-c", home).Run(); err != nil {
		out.Error(fmt.Sprintf("❌ Failed to create tmux session: %v", err))
		authInProgress.Unlock()
		return err
	}

	time.Sleep(500 * time.Millisecond)
	_ = exec.Command(tmuxx.Bin(), "send-keys", "-t", authTmuxSession, claudecode.InteractiveShellLine(), "C-m").Run()

	var oauthURL string
	for i := 0; i < 30; i++ {
		time.Sleep(500 * time.Millisecond)
		paneBytes, err := exec.Command(tmuxx.Bin(), "capture-pane", "-t", authTmuxSession, "-p", "-S", "-30").Output()
		if err != nil {
			continue
		}
		pane := string(paneBytes)

		if strings.Contains(pane, "Dark mode") || strings.Contains(pane, "❯") || strings.Contains(pane, "Welcome back") {
			out.Info("✅ Claude is already authenticated!")
			killTmuxSession(authTmuxSession)
			authInProgress.Unlock()
			return nil
		}

		if strings.Contains(pane, "claude.ai/oauth/authorize") {
			lines := strings.Split(pane, "\n")
			capturing := false
			for _, line := range lines {
				line = strings.TrimSpace(line)
				if strings.HasPrefix(line, "https://claude.ai/oauth/") {
					oauthURL = line
					capturing = true
				} else if capturing && line != "" && !strings.Contains(line, "Paste code") && !strings.Contains(line, "Browser") {
					oauthURL += line
				} else if capturing {
					capturing = false
				}
			}
			break
		}
	}

	if oauthURL == "" {
		out.Error("❌ Could not find OAuth URL. Try again.")
		killTmuxSession(authTmuxSession)
		authInProgress.Unlock()
		return fmt.Errorf("could not find OAuth URL")
	}

	authStateMu.Lock()
	authWaitingCode = true
	authStartedAt = time.Now()
	started := authStartedAt
	authStateMu.Unlock()
	go authWatchdog(out, started)
	out.Info(fmt.Sprintf("🔗 Open this URL and authorize:\n\n%s\n\nThen paste the code here.", oauthURL))
	return nil
}

func submitAuthCodeFlow(code string, out ActionIO) error {
	if out == nil {
		return fmt.Errorf("no action IO")
	}
	code = strings.TrimSpace(code)
	if code == "" {
		out.Error("❌ Empty auth code")
		return fmt.Errorf("empty auth code")
	}
	authStateMu.Lock()
	if !authWaitingCode {
		authStateMu.Unlock()
		out.Error("⚠️ No auth in progress — start /auth first")
		return fmt.Errorf("no auth in progress")
	}
	authWaitingCode = false
	authStateMu.Unlock()
	defer authInProgress.Unlock()

	out.Info("🔄 Sending code to Claude...")
	_ = exec.Command(tmuxx.Bin(), "send-keys", "-t", authTmuxSession, "-l", code).Run()
	time.Sleep(200 * time.Millisecond)
	_ = exec.Command(tmuxx.Bin(), "send-keys", "-t", authTmuxSession, "C-m").Run()

	for i := 0; i < 10; i++ {
		time.Sleep(2 * time.Second)
		paneBytes, _ := exec.Command(tmuxx.Bin(), "capture-pane", "-t", authTmuxSession, "-p").Output()
		pane := string(paneBytes)

		if strings.Contains(pane, "Yes, I accept") {
			_ = exec.Command(tmuxx.Bin(), "send-keys", "-t", authTmuxSession, "Down").Run()
			time.Sleep(200 * time.Millisecond)
			_ = exec.Command(tmuxx.Bin(), "send-keys", "-t", authTmuxSession, "C-m").Run()
			continue
		}
		if strings.Contains(pane, "Press Enter") || strings.Contains(pane, "Enter to confirm") {
			_ = exec.Command(tmuxx.Bin(), "send-keys", "-t", authTmuxSession, "C-m").Run()
			continue
		}
		if strings.Contains(pane, "❯") {
			out.Info("✅ Auth successful! Claude is ready.")
			killTmuxSession(authTmuxSession)
			return nil
		}
	}

	paneBytes, _ := exec.Command(tmuxx.Bin(), "capture-pane", "-t", authTmuxSession, "-p").Output()
	pane := string(paneBytes)
	if strings.Contains(pane, "Login successful") || strings.Contains(pane, "❯") {
		out.Info("✅ Auth successful!")
	} else {
		out.Info("⚠️ Auth may have failed. Check VPS manually.")
	}
	killTmuxSession(authTmuxSession)
	return nil
}
