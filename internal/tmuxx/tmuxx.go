package tmuxx

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/MaximShalankin/godpack/internal/keyedlocks"
)

// bin — путь к бинарю tmux, найденный Init (: пути
// godpack/claude остались в main, здесь — только tmux).
var bin string

// Init находит бинарь tmux (PATH → типовые места установки).
func Init() {
	bin = ""
	if path, err := exec.LookPath("tmux"); err == nil {
		bin = path
		return
	}
	for _, p := range []string{"/opt/homebrew/bin/tmux", "/usr/local/bin/tmux", "/usr/bin/tmux"} {
		if _, err := os.Stat(p); err == nil {
			bin = p
			return
		}
	}
}

// Bin — найденный путь к tmux ("" если не найден).
func Bin() string { return bin }

// waitForNetwork waits for network to be ready before creating tmux session.
// This prevents tmux from starting with broken network state on macOS boot/wake.
func waitForNetwork() error {
	const maxRetries = 60 // 60 seconds max wait
	const retryInterval = 1 * time.Second
	const logInterval = 10 // Log every 10 seconds
	const probeTimeout = 2 * time.Second

	log.Printf("[godpack] Waiting for network...")

	for i := 0; i < maxRetries; i++ {
		// Try TCP connect to public DNS servers (reliable connectivity check)
		for _, addr := range []string{"8.8.8.8:53", "1.1.1.1:53"} {
			conn, err := net.DialTimeout("tcp", addr, probeTimeout)
			if err == nil {
				conn.Close()
				elapsed := i + 1
				log.Printf("[godpack] Network ready after %ds (connected to %s)", elapsed, addr)
				return nil
			}
		}

		if i%logInterval == 0 && i > 0 {
			log.Printf("[godpack] Still waiting for network... (%d/%d)", i, maxRetries)
		}
		time.Sleep(retryInterval)
	}

	return fmt.Errorf("network timeout after %ds", maxRetries)
}

func SessionExists(name string) bool {
	cmd := exec.Command(bin, "has-session", "-t", name)
	return cmd.Run() == nil
}

// escapeShellEnv escapes a value for embedding in `bash -c "VAR=\"<value>\""`.
// Backslashes and double quotes are escaped to prevent both corruption and command injection.
func escapeShellEnv(s string) string {
	s = strings.ReplaceAll(s, "\\", "\\\\")
	s = strings.ReplaceAll(s, "\"", "\\\"")
	return s
}

// sessionRunArg — команда pane'а. PATH дополняется ~/bin: шим vault-core и
// прочие пользовательские инструменты иначе не видны в сессиях.
// Имя сессии передаётся argv'ом (F5): при дубле path backend резолвится
// детерминированно, без угадывания по cwd.
func sessionRunArg(godpackPath, shortName string, continueSession bool) string {
	run := godpackPath + " run"
	if shortName != "" {
		run += " --session " + shellQuote(shortName)
	}
	if continueSession {
		run += " -c"
	}
	//: идентичность сессии в окружении панели — прогоны сценариев
	// проверяют владельца (GODPACK_SESSION) и отказывают чужим сессиям.
	env := ""
	if shortName != "" {
		env = "export GODPACK_SESSION=" + shellQuote(shortName) + "; "
	}
	return fmt.Sprintf("export PATH=\"$HOME/bin:$PATH\"; %s%s; exec bash", env, run)
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func CreateSession(godpackPath, name, shortName, workDir string, continueSession bool) error {
	// Wait for network before creating session (prevents broken network state on macOS boot/wake)
	if err := waitForNetwork(); err != nil {
		return fmt.Errorf("network not ready: %w", err)
	}

	// Backend env and OAuth token are NO LONGER injected through the shell command.
	// The in-tmux `godpack run` process resolves them directly from ~/.godpack.json
	// (see runClaudeRaw / resolveBackendEnvForCwd). Passing values through the tmux
	// tty corrupted model names with special characters.
	log.Printf("[godpack] Creating tmux session '%s' in %s", shortName, workDir)
	runArg := sessionRunArg(godpackPath, shortName, continueSession)

	// п.1: the command runs as the pane's own process instead of being
	// typed into a login shell. zsh -l keeps .zprofile (brew PATH) while staying
	// non-interactive: .zshrc/oh-my-zsh never runs, so no interactive prompt can
	// eat buffered keystrokes, and there is no 200ms race with shell init.
	args := []string{"new-session", "-d", "-s", name, "-c", workDir, LoginShell(), "-l", "-c", runArg}
	cmd := exec.Command(bin, args...)
	if err := cmd.Run(); err != nil {
		return err
	}

	// Enable remain-on-exit to keep pane open if process crashes
	exec.Command(bin, "set-option", "-t", name, "remain-on-exit", "on").Run()

	// Enable mouse mode for this session
	exec.Command(bin, "set-option", "-t", name, "mouse", "on").Run()

	// п.1: wait for Claude's input prompt to appear, auto-accepting the
	// folder-trust dialog on sight. Replaces the blind sleep(8s)+Enter pair, which
	// blocked the listener for ~9s per session and missed dialogs that rendered
	// earlier or later than the fixed window.
	if err := waitForClaudeReady(name, 30*time.Second); err != nil {
		// Not fatal: the session is up; ensureClaudeReady() re-checks at send time.
		log.Printf("[godpack] %v (session %s left running)", err, name)
	}
	return nil
}

// waitForClaudeReady polls the pane until Claude's input prompt ("❯") appears,
// sending Enter when the "trust this folder?" dialog shows up (rising edge only,
// so a dialog that stays on screen is not accepted twice). Timeout is an error,
// but the caller keeps the session running: ensureClaudeReady() re-checks at
// send time.
func waitForClaudeReady(session string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	dialogSeen := false
	for time.Now().Before(deadline) {
		out, err := exec.Command(bin, "capture-pane", "-t", session, "-p").Output()
		if err == nil {
			content := string(out)
			hasDialog := strings.Contains(content, "trust this folder") || strings.Contains(content, "Do you trust")
			if hasDialog {
				if !dialogSeen {
					dialogSeen = true
					log.Printf("[godpack] Trust dialog detected in %s, accepting...", session)
					time.Sleep(500 * time.Millisecond) // let the dialog finish rendering
					exec.Command(bin, "send-keys", "-t", session, "C-m").Run()
					time.Sleep(300 * time.Millisecond)
					exec.Command(bin, "send-keys", "-t", session, "C-m").Run()
				}
			} else {
				dialogSeen = false
				// "❯" doubles as the trust dialog's selection marker
				// ("❯ 1. Yes, I trust this folder"), so the prompt only counts
				// when no dialog is on screen.
				if strings.Contains(content, "❯") {
					return nil
				}
			}
		}
		time.Sleep(500 * time.Millisecond)
	}
	return fmt.Errorf("timeout waiting for Claude prompt in %s", session)
}

// WaitForClaude polls the tmux pane until Claude Code's input prompt appears
func WaitForClaude(session string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		cmd := exec.Command(bin, "capture-pane", "-t", session, "-p")
		out, err := cmd.Output()
		if err == nil {
			content := string(out)
			// Claude Code shows "❯" when ready for input
			if strings.Contains(content, "❯") {
				return nil
			}
		}
		time.Sleep(500 * time.Millisecond)
	}
	return fmt.Errorf("timeout waiting for Claude to start")
}

// pasteSettleDelay is the fixed pause between the bracketed paste and the
// submitting Enter: the TUI needs a moment to register the pasted block.
// Replaces the old per-character typing delay of send-keys (0.5 ms/char),
// which is meaningless for an atomic paste.
const pasteSettleDelay = 150 * time.Millisecond

// sendLocks serializes everything written into a session's pane
// (подводные камни п.2): the tmux buffer stack is global to the
// server, and interleaved send-keys/paste from concurrent goroutines (user
// message vs automation worker vs hook answers) would mix texts. Lock covers
// the whole ensureClaudeReady → send → Enter path.
// Р2.6: пер-ключевые мьютексы — через internal/keyedlocks.
var sendLocks keyedlocks.Locks

func sessionSendMutex(session string) *sync.Mutex {
	return sendLocks.Mutex(session)
}

// sanitizePasteText strips control characters that could break out of the
// bracketed paste (most importantly ESC — the paste-end marker is ESC[201~)
// while preserving newlines and tabs, which are legitimate prompt formatting.
func sanitizePasteText(text string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
			return -1
		}
		return r
	}, text)
}

func SendText(session string, text string) error {
	lock := sessionSendMutex(session)
	lock.Lock()
	defer lock.Unlock()

	// First, ensure Claude is ready (not stuck on trust dialog)
	ensureClaudeReady(session)
	return pasteToTmuxLocked(session, text)
}

// pasteToTmuxLocked delivers text as a bracketed paste (Phase 1):
// the whole text enters Claude Code's input as ONE block — newlines, quotes,
// backticks and emoji are safe, unlike byte-wise send-keys typing where a
// newline could act as submit. Caller must hold sessionSendMutex(session).
func pasteToTmuxLocked(session string, text string) error {
	// Check if session exists first
	checkCmd := exec.Command(bin, "has-session", "-t", session)
	if checkCmd.Run() != nil {
		return fmt.Errorf("tmux session '%s' not found", session)
	}

	// Named per-session buffer: the default buffer stack is global to the tmux
	// server, so concurrent load/paste pairs would race. `-d` deletes the
	// buffer right after pasting; the deferred delete covers the paste-error
	// path so buffers never leak (default buffer-limit would fill up silently).
	bufName := "godpack-" + session
	load := exec.Command(bin, "load-buffer", "-b", bufName, "-")
	load.Stdin = strings.NewReader(sanitizePasteText(text))
	if err := load.Run(); err != nil {
		return fmt.Errorf("load-buffer: %w", err)
	}
	defer exec.Command(bin, "delete-buffer", "-b", bufName).Run()

	// -p wraps the content in bracketed-paste escapes (only if the pane app
	// enabled mode 2004 — Claude Code does; otherwise tmux sends raw text,
	// degrading to the old behavior instead of breaking).
	if err := exec.Command(bin, "paste-buffer", "-p", "-d", "-b", bufName, "-t", session).Run(); err != nil {
		return fmt.Errorf("paste-buffer: %w", err)
	}

	// Let the TUI register the paste before Enter.
	time.Sleep(pasteSettleDelay)

	// Single Enter: the double Enter was a send-keys workaround; a bracketed
	// paste registers atomically. If live regression shows missed submits,
	// restore the second C-m here (Phase 1).
	cmd := exec.Command(bin, "send-keys", "-t", session, "C-m")
	return cmd.Run()
}

// SendKeys sends text as literal keystrokes (`send-keys -l`), NOT as a
// bracketed paste. Used for AskUserQuestion answers (hooks.go): the selection
// dialog is not a text field — bytes like \t and \n must arrive as real
// Tab/Enter key events (see formatMultiSelectAnswer, telegram.go) and digits
// act as option shortcuts. Pasting would insert literal characters instead.
func SendKeys(session string, text string) error {
	lock := sessionSendMutex(session)
	lock.Lock()
	defer lock.Unlock()

	ensureClaudeReady(session)

	// Check if session exists first
	checkCmd := exec.Command(bin, "has-session", "-t", session)
	if checkCmd.Run() != nil {
		return fmt.Errorf("tmux session '%s' not found", session)
	}

	// Send text literally
	cmd := exec.Command(bin, "send-keys", "-t", session, "-l", text)
	if err := cmd.Run(); err != nil {
		return err
	}

	// Wait for the TUI to process the keystrokes (0.5 ms per char, capped)
	delay := 50*time.Millisecond + time.Duration(len(text))*500*time.Microsecond
	if delay > 5*time.Second {
		delay = 5 * time.Second
	}
	time.Sleep(delay)

	// Send Enter twice (Claude Code needs double Enter with send-keys)
	cmd = exec.Command(bin, "send-keys", "-t", session, "C-m")
	if err := cmd.Run(); err != nil {
		return err
	}
	time.Sleep(50 * time.Millisecond)
	cmd = exec.Command(bin, "send-keys", "-t", session, "C-m")
	return cmd.Run()
}

// CapturePane отдаёт текущий экран панели (ANSI снят). lines > 0 —
// захватить последние N строк истории, иначе видимую область.
func CapturePane(session string, lines int) (string, error) {
	args := []string{"capture-pane", "-t", session, "-p"}
	if lines > 0 {
		args = append(args, "-S", strconv.Itoa(-lines))
	}
	out, err := exec.Command(bin, args...).Output()
	if err != nil {
		return "", err
	}
	return stripAnsi(string(out)), nil
}

// ensureClaudeReady checks if Claude is ready and auto-accepts trust dialog if needed
func ensureClaudeReady(session string) {
	// Capture current pane content
	cmd := exec.Command(bin, "capture-pane", "-t", session, "-p", "-S", "-20")
	output, err := cmd.Output()
	if err != nil {
		return
	}

	content := string(output)

	// Check if trust dialog is showing
	if strings.Contains(content, "trust this folder") || strings.Contains(content, "Do you trust") {
		log.Printf("[godpack] Trust dialog detected in session %s, auto-accepting...", session)
		// Wait a moment for dialog to be fully rendered
		time.Sleep(500 * time.Millisecond)
		acceptTrustDialog(session, content)
		log.Printf("[godpack] Trust dialog accepted for %s", session)
	}
}

// acceptTrustDialog выбирает «Yes, I trust this folder» и подтверждает.
// В новых версиях Claude Code это «Quick safety check» с предвыбранным
// «No, exit» — Enter без стрелки вниз убивает сессию (live, 2026-11-10).
func acceptTrustDialog(session, content string) {
	if strings.Contains(content, "Quick safety check") ||
		strings.Contains(content, "Is this a project you created or one you trust") {
		exec.Command(bin, "send-keys", "-t", session, "Down").Run()
		time.Sleep(150 * time.Millisecond)
	}
	exec.Command(bin, "send-keys", "-t", session, "C-m").Run()
}

func KillSession(name string) error {
	cmd := exec.Command(bin, "kill-session", "-t", name)
	return cmd.Run()
}

// KillSessionAndWait kills the session and then waits until every process
// that held one of its pane ttys has exited (п.6: recreating right
// after kill-session raced the dying old claude, which could still be flushing
// ~/.claude.json while the new instance started — EPERM at startup). Uses
// `ps -t`: the pty device node disappears only after its last holder exits, and
// a ttysN name cannot be handed to a new session while the old processes keep
// it open, so this cannot see the recreated session's processes.
func KillSessionAndWait(name string, timeout time.Duration) error {
	var ttys []string
	if out, err := exec.Command(bin, "list-panes", "-s", "-t", name, "-F", "#{pane_tty}").Output(); err == nil {
		ttys = strings.Fields(string(out))
	}
	if err := KillSession(name); err != nil {
		return err
	}
	if len(ttys) == 0 {
		return nil // nothing observable to wait for
	}
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		alive := 0
		for _, tty := range ttys {
			// ps errors once the pty device is gone — that means nothing holds it.
			if out, err := exec.Command("ps", "-o", "pid=", "-t", tty).Output(); err == nil && len(strings.Fields(string(out))) > 0 {
				alive++
			}
		}
		if alive == 0 {
			time.Sleep(300 * time.Millisecond) // settle: let last state writes land
			return nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	return fmt.Errorf("processes still hold pane ttys %v after kill-session (%s)", ttys, timeout)
}

func listTmuxSessions() ([]string, error) {
	cmd := exec.Command(bin, "list-sessions", "-F", "#{session_name}")
	out, err := cmd.Output()
	if err != nil {
		return nil, err
	}

	var sessions []string
	scanner := bufio.NewScanner(bytes.NewReader(out))
	for scanner.Scan() {
		name := scanner.Text()
		if strings.HasPrefix(name, "claude-") {
			sessions = append(sessions, strings.TrimPrefix(name, "claude-"))
		}
	}
	return sessions, nil
}

// monitorCompacting watches tmux output for compacting completion and updates status message
// --- /context support ---

// ansiRe matches ANSI CSI sequences (colors/styles) embedded in the transcript
// stdout of local commands. Unicode box-drawing and block characters (⛶ ⛁ ╭ ─)
// are intentionally kept — they render fine in Telegram monospace.
var ansiRe = regexp.MustCompile(`\x1b\[[0-9;]*[A-Za-z]`)

// stripAnsi removes ANSI CSI sequences from s.
func stripAnsi(s string) string {
	return ansiRe.ReplaceAllString(s, "")
}

// extractContextOutput scans transcript JSONL lines appended since `since` for
// the /context local command output: the entry with
// `<local-command-stdout>...</local-command-stdout>` produced by the CLI's
// /context slash command. Returns the ANSI-stripped, trimmed stdout text.
// ok=false when not (yet) found. Pure function (testable).
func extractContextOutput(lines []string, since time.Time) (string, bool) {
	for _, l := range lines {
		var entry struct {
			Type      string `json:"type"`
			Subtype   string `json:"subtype"`
			Content   string `json:"content"`
			Timestamp string `json:"timestamp"`
		}
		if err := json.Unmarshal([]byte(l), &entry); err != nil {
			continue // partial or non-JSON line — next poll completes it
		}
		if entry.Subtype != "local_command" || !strings.Contains(entry.Content, "<local-command-stdout>") {
			continue
		}
		ts, err := time.Parse(time.RFC3339, entry.Timestamp)
		if err != nil || ts.Before(since) {
			continue // older /context output — not ours
		}
		start := strings.Index(entry.Content, "<local-command-stdout>") + len("<local-command-stdout>")
		end := strings.Index(entry.Content, "</local-command-stdout>")
		if start < 0 || end < start {
			continue
		}
		return strings.TrimSpace(stripAnsi(entry.Content[start:end])), true
	}
	return "", false
}

// FindContextInBuf splits a raw transcript tail buffer into lines and searches
// it for the /context local-command stdout since `since`. Pure helper of the
// monitorContext poll loop, extracted so the race (output already in
// the buffer when the monitor starts) is unit-testable.
func FindContextInBuf(buf []byte, since time.Time) (string, bool) {
	return extractContextOutput(strings.Split(string(buf), "\n"), since)
}

// --- compact /context summary ---

var (
	// ctxTotalRe matches the usage total line ("300.5k/1m tokens (30%)").
	ctxTotalRe = regexp.MustCompile(`^.*?(\S+/\S+ tokens \(\d+%\))\s*$`)
	// ctxCatRe matches category rows ("⛁ System prompt: 2.3k tokens (0.2%)").
	// Unanchored — real rows carry a grid-prefix before the category marker.
	ctxCatRe = regexp.MustCompile(`[⛀⛁⛶]\s*(System prompt|System tools|Memory files|Skills|Messages|Free space):\s*([\d.,]+[km]?)\s*(?:tokens)?\s*(?:\((\d+(?:\.\d+)?)%\))?`)
	// ctxMemRe matches memory-file rows ("├ CLAUDE.md: 1.1k tokens"). Skill
	// rows ("~360 tokens") don't match — the "~" is outside [\d.,].
	ctxMemRe = regexp.MustCompile(`^[├└]\s*(.+?):\s*([\d.,]+[km]?)\s*tokens`)
)

// FormatContextSummary parses the ANSI-stripped /context stdout and builds a
// compact Telegram-friendly summary: model + total, one line per category,
// memory files collapsed into the Memory files row, skills detail dropped.
// ok=false when the expected structure is not found — the caller falls back
// to the raw text.
func FormatContextSummary(stdout string) (string, bool) {
	lines := strings.Split(stdout, "\n")
	model, total := "", ""
	var cats []string
	var mems []string
	for i, l := range lines {
		l = strings.TrimSpace(l)
		if m := ctxTotalRe.FindStringSubmatch(l); m != nil && total == "" {
			total = m[1]
			// The model name is the last token of the previous non-empty
			// line (the grid row above the total). Field-based — model IDs
			// may contain slashes (qwen/qwen3.8-27b).
			for j := i - 1; j >= 0; j-- {
				prev := strings.TrimSpace(lines[j])
				if prev == "" {
					continue
				}
				if f := strings.Fields(prev); len(f) > 0 {
					model = f[len(f)-1]
				}
				break
			}
			continue
		}
		if m := ctxCatRe.FindStringSubmatch(l); m != nil {
			name, val, pct := m[1], m[2], m[3]
			if pct != "" {
				cats = append(cats, fmt.Sprintf("• %s: %s (%s%%)", name, val, pct))
			} else {
				cats = append(cats, fmt.Sprintf("• %s: %s", name, val))
			}
			continue
		}
		if m := ctxMemRe.FindStringSubmatch(l); m != nil {
			name := m[1]
			if i := strings.LastIndex(name, "/"); i >= 0 {
				name = name[i+1:] // keep only the basename
			}
			mems = append(mems, fmt.Sprintf("%s %s", name, m[2]))
		}
	}
	if total == "" && len(cats) == 0 {
		return stdout, false
	}
	var b strings.Builder
	if model != "" {
		fmt.Fprintf(&b, "📊 %s — %s\n", model, total)
	} else {
		fmt.Fprintf(&b, "📊 %s\n", total)
	}
	for _, c := range cats {
		b.WriteString(c)
		if len(mems) > 0 && strings.HasPrefix(c, "• Memory files:") {
			b.WriteString(" [" + strings.Join(mems, ", ") + "]")
		}
		b.WriteString("\n")
	}
	return strings.TrimRight(b.String(), "\n"), true
}

// ReadTranscriptTailFrom reads the transcript file from `offset` to EOF and
// returns the new bytes plus the updated offset. On file shrink/rotation it
// re-anchors at the new EOF (returns nil, newSize) — the caller rescans from
// scratch with its timestamp cutoff.
func ReadTranscriptTailFrom(path string, offset int64) ([]byte, int64) {
	f, err := os.Open(path)
	if err != nil {
		return nil, offset
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, offset
	}
	if st.Size() < offset {
		return nil, st.Size() // rotated/reset — re-anchor
	}
	if st.Size() == offset {
		return nil, offset
	}
	buf := make([]byte, st.Size()-offset)
	if _, err := f.ReadAt(buf, offset); err != nil {
		return nil, offset
	}
	return buf, st.Size()
}
