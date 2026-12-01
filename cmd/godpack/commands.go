package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	cfgpkg "github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/eventlog"
	"github.com/MaximShalankin/godpack/internal/harness/claudecode"
	"github.com/MaximShalankin/godpack/internal/paths"
)

var authInProgress sync.Mutex
var authWaitingCode bool
var authStateMu sync.Mutex
var authStartedAt time.Time

// TTS paths: разрешаются из конфига tts.*; дефолт —
// <godpack-home>/.godpack-tts (установка — docs/tts.md).
var (
	ffmpegPath string
	ollamaPath string
)

type ttsPaths struct{ python, script, ref string }

func resolveTTSPaths(cfg *Config) ttsPaths {
	var dir string
	if cfg != nil {
		dir = cfg.TTS.Dir
	}
	if dir == "" {
		dir = filepath.Join(paths.Home(), ".godpack-tts")
	}
	p := ttsPaths{
		python: filepath.Join(dir, ".venv", "bin", "python3"),
		script: filepath.Join(dir, "tts_generate.py"),
		ref:    filepath.Join(dir, "ref_voice.m4a"),
	}
	if cfg != nil {
		if cfg.TTS.Python != "" {
			p.python = cfg.TTS.Python
		}
		if cfg.TTS.Script != "" {
			p.script = cfg.TTS.Script
		}
		if cfg.TTS.Ref != "" {
			p.ref = cfg.TTS.Ref
		}
	}
	return p
}

func initTTSPaths() {
	ollamaPath = "/usr/local/bin/ollama"
	// ffmpeg
	if p, err := exec.LookPath("ffmpeg"); err == nil {
		ffmpegPath = p
	} else {
		for _, p := range []string{"/opt/homebrew/bin/ffmpeg", "/usr/local/bin/ffmpeg"} {
			if _, err := os.Stat(p); err == nil {
				ffmpegPath = p
				break
			}
		}
	}
}

// answeringMarkerTTL / isAnsweringMarkerStale переехали в internal/hooks
// (маркер принадлежит AskUser-потоку; волна 11) — шим в
// hooks_shim.go.

// cleanupStaleAnsweringMarker removes stale answering marker and associated files for a session.
func cleanupStaleAnsweringMarker(sessionName string) {
	marker := paths.RunFileFor(sessionName, "godpack-answering-"+sessionName)
	if isAnsweringMarkerStale(marker) {
		os.Remove(marker)
		os.RemoveAll(paths.RunFileFor(sessionName, "godpack-answers-"+sessionName))
		os.Remove(paths.RunFileFor(sessionName, "godpack-answer-order-"+sessionName+".txt"))
		fmt.Printf("[DEBUG] Cleaned up stale answering marker for session %s\n", sessionName)
	}
}

// getSystemStats returns machine stats (works on Linux and macOS)
// downloadTelegramFileToTemp скачивает файл Telegram во временный каталог;
// раскладку в user_attachments/ проекта делает out.session.attach
// . Вызывающий удаляет каталог после переноса.
func downloadTelegramFileToTemp(config *Config, fileID string) (string, error) {
	dir, err := os.MkdirTemp("", "godpack-attach-")
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, "upload")
	if err := downloadTelegramFile(config, fileID, path); err != nil {
		os.RemoveAll(dir)
		return "", err
	}
	return path, nil
}

// getProjectPathForSession returns the project path for a session, with validated fallback.
func getProjectPathForSession(config *Config, sessionName string) (string, error) {
	info := config.Sessions[sessionName]
	if info != nil && info.Path != "" {
		return info.Path, nil
	}
	return resolveProjectPathValidated(config, sessionName)
}

func getSystemStats() string {
	var sb strings.Builder
	hostname, _ := os.Hostname()
	sb.WriteString(fmt.Sprintf("🖥 %s\n\n", hostname))

	// Uptime
	if out, err := exec.Command("uptime").Output(); err == nil {
		sb.WriteString(fmt.Sprintf("⏱ %s\n", strings.TrimSpace(string(out))))
	}

	// CPU info
	if out, err := exec.Command("uname", "-m").Output(); err == nil {
		arch := strings.TrimSpace(string(out))
		// Count cores: nproc on Linux, sysctl on macOS
		var cores string
		if c, err := exec.Command("nproc").Output(); err == nil {
			cores = strings.TrimSpace(string(c))
		} else if c, err := exec.Command("sysctl", "-n", "hw.ncpu").Output(); err == nil {
			cores = strings.TrimSpace(string(c))
		}
		sb.WriteString(fmt.Sprintf("🧠 CPU: %s cores (%s)\n", cores, arch))
	}

	// Memory: Linux uses free, macOS uses vm_stat + sysctl
	if out, err := exec.Command("free", "-h").Output(); err == nil {
		// Linux
		lines := strings.Split(string(out), "\n")
		for _, l := range lines {
			if strings.HasPrefix(l, "Mem:") {
				fields := strings.Fields(l)
				if len(fields) >= 4 {
					sb.WriteString(fmt.Sprintf("💾 RAM: %s used / %s total (available: %s)\n", fields[2], fields[1], fields[6]))
				}
				break
			}
		}
	} else {
		// macOS fallback
		total, _ := exec.Command("sysctl", "-n", "hw.memsize").Output()
		if len(total) > 0 {
			totalBytes := strings.TrimSpace(string(total))
			// Parse and convert to GB
			if tb, err := strconv.ParseUint(totalBytes, 10, 64); err == nil {
				totalGB := float64(tb) / (1024 * 1024 * 1024)
				sb.WriteString(fmt.Sprintf("💾 RAM: %.1f GB total\n", totalGB))
			}
		}
	}

	// Disk usage
	if out, err := exec.Command("df", "-h", "/").Output(); err == nil {
		lines := strings.Split(string(out), "\n")
		if len(lines) >= 2 {
			fields := strings.Fields(lines[1])
			if len(fields) >= 5 {
				sb.WriteString(fmt.Sprintf("💿 Disk /: %s used / %s (%s)\n", fields[2], fields[1], fields[4]))
			}
		}
	}
	if out, err := exec.Command("df", "-h", "/home").Output(); err == nil {
		lines := strings.Split(string(out), "\n")
		if len(lines) >= 2 {
			fields := strings.Fields(lines[1])
			if len(fields) >= 5 {
				// Only show if different from /
				sb.WriteString(fmt.Sprintf("💿 Disk /home: %s used / %s (%s)\n", fields[2], fields[1], fields[4]))
			}
		}
	}

	// Tmux sessions
	if out, err := exec.Command("tmux", "list-sessions").Output(); err == nil {
		sessions := strings.TrimSpace(string(out))
		if sessions != "" {
			count := len(strings.Split(sessions, "\n"))
			sb.WriteString(fmt.Sprintf("\n📟 Tmux sessions: %d\n", count))
			sb.WriteString(sessions)
		}
	}

	return sb.String()
}

// getOptionLabel extracts the option label from callback data for display
func getOptionLabel(callbackData string) string {
	_, _, _, optionIndex, ok := parseCallbackData(callbackData)
	if !ok {
		return "Unknown"
	}
	// Map option index to display (1-based)
	return fmt.Sprintf("Option %d", optionIndex+1)
}

// parseCallbackData parses callback_data from inline keyboard buttons.
// Supports formats:
// - session:questionIndex:optionIndex (3 parts, legacy)
// - session:questionIndex:totalQuestions:optionIndex (4 parts)
// - session:questionIndex:totalQuestions:optionIndex:multiSelect (5 parts, for MultiSelect toggle)
//
// Returns (sessionName, questionIndex, totalQuestions, optionIndex, ok).
func parseCallbackData(data string) (sessionName string, questionIndex, totalQuestions, optionIndex int, ok bool) {
	parts := strings.Split(data, ":")
	switch len(parts) {
	case 5:
		// MultiSelect format: session:questionIndex:totalQuestions:optionIndex:multiSelect
		sessionName = parts[0]
		questionIndex, _ = strconv.Atoi(parts[1])
		totalQuestions, _ = strconv.Atoi(parts[2])
		optionIndex, _ = strconv.Atoi(parts[3])
		// parts[4] is multiSelect flag, ignored here
		return sessionName, questionIndex, totalQuestions, optionIndex, true
	case 4:
		sessionName = parts[0]
		questionIndex, _ = strconv.Atoi(parts[1])
		totalQuestions, _ = strconv.Atoi(parts[2])
		optionIndex, _ = strconv.Atoi(parts[3])
		return sessionName, questionIndex, totalQuestions, optionIndex, true
	case 3:
		sessionName = parts[0]
		questionIndex, _ = strconv.Atoi(parts[1])
		optionIndex, _ = strconv.Atoi(parts[2])
		return sessionName, questionIndex, 0, optionIndex, true
	}
	return "", 0, 0, 0, false
}

// One-shot Claude run (for private chat)
func runClaude(prompt string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	home, _ := os.UserHomeDir()
	workDir := home

	words := strings.Fields(prompt)
	if len(words) > 0 {
		firstWord := words[0]
		// Sanitize first word to prevent path traversal attacks
		safeFirst := sanitizeFileName(firstWord)
		if safeFirst == "" || safeFirst == "." || safeFirst == ".." {
			safeFirst = "."
		}
		potentialDir := filepath.Join(home, safeFirst)
		if info, err := os.Stat(potentialDir); err == nil && info.IsDir() {
			workDir = potentialDir
			prompt = strings.TrimSpace(strings.TrimPrefix(prompt, firstWord))
			if prompt == "" {
				return "Error: no prompt provided after directory name", nil
			}
		}
	}

	if claudePath == "" {
		return "Error: claude binary not found", fmt.Errorf("claude not found")
	}
	// one-shot в личке: skip-permissions + -p без лимита ходов (Р4.4:
	// сам запуск — в claudecode).
	args := []string{"--dangerously-skip-permissions", "-p", prompt}
	stdout, stderr, err := claudecode.ExecHeadless(ctx, args, workDir, nil)

	output := stdout
	if stderr != "" {
		if output != "" {
			output += "\n"
		}
		output += stderr
	}

	if output == "" {
		if err != nil {
			output = fmt.Sprintf("Error: %v", err)
		} else {
			output = "(no output)"
		}
	}

	return strings.TrimSpace(output), err
}

// Send notification (only if away)
func send(message string) error {
	config, err := loadConfig()
	if err != nil {
		return fmt.Errorf("not configured. Run: godpack setup <bot_token>")
	}

	if !config.Away {
		fmt.Println("Away mode off, skipping notification.")
		return nil
	}

	// Try to send to session topic if we're in a session directory
	if config.GroupID != 0 {
		cwd, _ := os.Getwd()
		for name, info := range config.Sessions {
			if info == nil {
				continue
			}
			// Match against saved path, subdirectories of saved path, or suffix
			if cwd == info.Path || strings.HasPrefix(cwd, info.Path+"/") || strings.HasSuffix(cwd, "/"+name) {
				return sendMessage(config, config.GroupID, info.TopicID, message)
			}
		}
	}

	// Fallback to private chat
	return sendMessage(config, config.ChatID, 0, message)
}

// callOllama sends a prompt to Ollama /api/generate and returns the response text.
// Blocks on HTTP — must be called from within a goroutine.
func callOllama(prompt string) (string, error) {
	ollamaReq := map[string]interface{}{
		"model":  "gemma4:12b-mlx",
		"prompt": prompt,
		"stream": false,
		"options": map[string]interface{}{
			"num_predict": 8192,
		},
	}
	ollamaReqBody, err := json.Marshal(ollamaReq)
	if err != nil {
		return "", fmt.Errorf("marshal: %w", err)
	}

	httpClient := &http.Client{Timeout: 15 * time.Minute}
	resp, err := httpClient.Post("http://localhost:11434/api/generate", "application/json", bytes.NewReader(ollamaReqBody))
	if err != nil {
		return "", fmt.Errorf("API: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", fmt.Errorf("read: %w", err)
	}

	var result struct {
		Response string `json:"response"`
		Done     bool   `json:"done"`
		Error    string `json:"error"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return "", fmt.Errorf("parse: %w", err)
	}
	if result.Error != "" {
		return "", fmt.Errorf("model: %s", result.Error)
	}

	text := strings.TrimSpace(result.Response)
	if text == "" {
		return "", fmt.Errorf("empty response")
	}
	return text, nil
}

// Main listen loop
func listen() error {
	// Small random delay to avoid race conditions when multiple instances start
	time.Sleep(time.Duration(os.Getpid()%500) * time.Millisecond)

	// Use a lock file to ensure only one instance runs (Р3.2: GODPACK_HOME)
	lockPath := dataFile(".godpack.lock")
	lockFile, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return fmt.Errorf("failed to open lock file: %w", err)
	}
	defer lockFile.Close()

	// Try to acquire exclusive lock (non-blocking)
	if err := syscall.Flock(int(lockFile.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		fmt.Println("Another godpack listen instance is already running, exiting quietly")
		os.Exit(0) // Exit with 0 so launchd doesn't restart
	}
	defer syscall.Flock(int(lockFile.Fd()), syscall.LOCK_UN)

	// Write our PID to the lock file
	lockFile.Truncate(0)
	lockFile.Seek(0, 0)
	fmt.Fprintf(lockFile, "%d\n", os.Getpid())

	//: конфиг слушателя живёт в configStore; локальная
	// переменная — снапшот, обновляется refreshConfigStore в цикле.
	config, err := initConfigStoreOrFail()
	if err != nil {
		return fmt.Errorf("not configured. Run: godpack setup <bot_token>")
	}
	//: мост наблюдаемости container-сессий — event log,
	// last-sidecar, pending-user и usage читаются/пишутся в per-session
	// gp-home (host-listener); внутри контейнера резолверы молчат.
	initSessionDirResolvers()

	fmt.Printf("Bot listening... (chat: %d, group: %d)\n", config.ChatID, config.GroupID)
	fmt.Printf("Active sessions: %d\n", len(config.Sessions))
	fmt.Println("Press Ctrl+C to stop")

	//: in-process эмиттеры пинов включаются только в listener'е.
	startPinsBus(config)
	setBotCommands(config.BotToken)

	// Р2.2: фон listener'а (errorwatch, фида, event log, web UI,
	// интерпретатор, автоматизации, inbox) — startBackgroundWorkers.
	startBackgroundWorkers(config)

	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)

	offset := 0

	go func() {
		<-sigChan
		fmt.Println("\nShutting down...")
		os.Exit(0)
	}()

	for {
		// S4 +: единый владелец конфига —
		// configStore. Refresh по флагу (web-настройки/actions) или по
		// mtime (ручные правки файла); локальный указатель — снапшот.
		// Р3.1в: воркеры (automation/interp) читают store сами через
		// currentConfig() — пуш им больше не нужен.
		config = maybeRefreshConfig(config)

		// URL poll'а (с allowed_updates=[] reset против) собирает
		// internal/telegram.GetUpdatesURL — обоснование фильтра там.
		reqURL := telegramGetUpdatesURL(config.BotToken, offset, 30)
		resp, err := telegramClientGet(telegramPollClient, config.BotToken, reqURL)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Network error: %v (retrying...)\n", err)
			time.Sleep(3 * time.Second)
			continue
		}

		body, _ := io.ReadAll(io.LimitReader(resp.Body, maxResponseSize))
		resp.Body.Close()

		var updates TelegramUpdate
		if err := json.Unmarshal(body, &updates); err != nil {
			fmt.Fprintf(os.Stderr, "Parse error: %v\n", err)
			time.Sleep(time.Second)
			continue
		}

		if !updates.OK {
			fmt.Fprintf(os.Stderr, "Telegram API error: %s\n", updates.Description)
			time.Sleep(5 * time.Second)
			continue
		}

		// Debug: log all received updates and their types
		if len(updates.Result) > 0 {
			for _, u := range updates.Result {
				hasCallback := u.CallbackQuery != nil
				hasMsg := u.Message.MessageID != 0
				fmt.Printf("[update] id=%d callback=%v message=%v\n", u.UpdateID, hasCallback, hasMsg)
			}
		}

		// Р2.2: диспетчеризация апдейтов — telegram_updates.go.
		for _, update := range updates.Result {
			offset = update.UpdateID + 1
			if fresh := handleUpdate(config, update); fresh != nil {
				config = fresh
			}
		}
	}
}

func printHelp() {
	fmt.Printf(`godpack v%s

One interface. Multiple coding agents.

USAGE:
    godpack                 Start/attach tmux session in current directory
    godpack -c              Continue previous session
    godpack <message>       Send notification (if away mode is on)

COMMANDS:
    setup <token>           Complete setup (bot, hook, service - all in one!)
    migrate                 Migrate legacy godpack state to godpack paths
    doctor                  Check all dependencies and configuration
    config                  Show/set configuration values
    config projects-dir <path>  Set base directory for projects
    config oauth-token <token>  Set OAuth token
    setgroup                Configure Telegram group for topics (if skipped during setup)
    listen                  Start the Telegram bot listener manually
    ui                      Open local web UI (ui.enabled=true)
    install                 Install Claude hook manually
    run                     Run Claude directly (used by tmux sessions)
    instance new|request|list  Sub-harness control plane 
    pins list|watch|call    Local pins API 
    proxy list|status|start|stop|logs  Local API gateways 
    access show             Access policy: project -> session -> defaults
    hook                    Handle Claude hook (internal)

TELEGRAM COMMANDS:
    /new <name>             Create new session with topic (in projects_dir)
    /new ~/path/name        Create session with custom path
    /new                    Restart session in current topic
    /photo <path> [caption]  Send image from server (JPEG/PNG)
    /file  <path> [caption]  Send any file from server (max 50MB)
    /instance <task> --zone P  Create next sub-harness with task and write zone
    /instance list          Show instance history
    /instance claims        Show active write/read zones
    /instance finish <id>   Retire merged instance (archive/remove worktree)
    /instance delete <id>   Retire without merge
    /instance reconcile     Find registry/claim/worktree drift
    /compact                Compact conversation to reduce context

FLAGS:
    -h, --help              Show this help
    -v, --version           Show version
`, version)
}

// === MultiSelect Support (Part 3) ===

// handleMultiSelectToggle handles toggle of options in MultiSelect questions
func handleMultiSelectToggle(config *Config, sessionName string, questionIndex, optionIndex int, cb *CallbackQuery) {
	logDebug("[multiselect] toggle: session=%s q=%d opt=%d", sessionName, questionIndex, optionIndex)

	// Get or create state from FILE (inter-process communication)
	state, err := loadMultiSelectStateFromFile(sessionName, questionIndex)
	if err != nil {
		logDebug("[multiselect] ERROR: no state file found: %v, creating empty", err)
		state = &MultiSelectState{
			Session:       sessionName,
			QuestionIndex: questionIndex,
			Selected:      []int{},
		}
	}

	// Handle Submit button (optionIndex == -1)
	if optionIndex == -1 {
		// === /: F-ms-guard ===
		// AskUserQuestion already completed in Claude Code: drop the submit silently.
		if askUserDoneMarkerExists(sessionName) {
			logDebug("[multiselect] AskUserQuestion already closed, ignoring submit q%d (session=%s)", questionIndex, sessionName)
			answerCallbackQuery(config, cb.ID)
			if cb.Message != nil {
				editMessageRemoveKeyboard(config, cb.Message.Chat.ID, cb.Message.MessageID, "⏹ Вопрос уже закрыт")
			}
			return
		}
		if len(state.Selected) == 0 {
			answerCallbackQuery(config, cb.ID)
			return
		}
		// Save answer and cleanup
		answer := formatMultiSelectAnswer(state.Selected)
		answersDir := paths.RunFileFor(sessionName, "godpack-answers-"+sessionName)
		os.MkdirAll(answersDir, 0700)
		answerFile := filepath.Join(answersDir, fmt.Sprintf("q%d", questionIndex))
		os.WriteFile(answerFile, []byte(answer), 0600)
		emitQuestionAnsweredMulti(sessionName, questionIndex, eventlog.SourceTelegram)
		appendSessionEvent(sessionName, eventlog.Event{
			Source: eventlog.SourceTelegram,
			Type:   eventlog.TypeAnswer,
			Role:   eventlog.RoleUser,
			Text:   answer,
			Meta: map[string]any{
				"question_index": questionIndex,
				"multi_select":   true,
			},
		})
		deleteMultiSelectStateFile(sessionName, questionIndex)

		// Edit message to show final selection
		if cb.Message != nil {
			originalText := cb.Message.Text
			if idx := strings.Index(originalText, "\n\n"); idx > 0 {
				originalText = originalText[:idx]
			}
			newText := fmt.Sprintf("%s\n\n✓ Selected: %s", originalText, answer)
			editMessageRemoveKeyboard(config, cb.Message.Chat.ID, cb.Message.MessageID, newText)
		}
		answerCallbackQuery(config, cb.ID)
		return
	}

	// Toggle option
	state.Selected = toggleOption(state.Selected, optionIndex)
	logDebug("[multiselect] after toggle: selected=%v", state.Selected)

	// Save state to FILE (inter-process communication)
	saveMultiSelectStateToFile(state)

	// Update message
	if cb.Message != nil {
		updateMultiSelectMessage(config, cb.Message.Chat.ID, cb.Message.MessageID, cb.Message.Text, state)
	}
	answerCallbackQuery(config, cb.ID)
}

// updateMultiSelectMessage updates the Telegram message to show current selections
func updateMultiSelectMessage(config *Config, chatID int64, messageID int, originalText string, state *MultiSelectState) {
	logDebug("[multiselect] updateMultiSelectMessage: Labels=%d Selected=%v", len(state.OptionLabels), state.Selected)

	// Extract base text (remove previous selection marker if any)
	if idx := strings.Index(originalText, "\n\n"); idx > 0 {
		originalText = originalText[:idx]
	}

	// Build selection indicator
	var selectedStr string
	if len(state.Selected) > 0 {
		var parts []string
		for _, idx := range state.Selected {
			parts = append(parts, strconv.Itoa(idx+1))
		}
		selectedStr = fmt.Sprintf(" [%s]", strings.Join(parts, ","))
	}

	newText := fmt.Sprintf("%s\n\n☑️ Select multiple:%s", originalText, selectedStr)

	// Build keyboard with checkboxes using new format: ms:session:qIdx:optIdx
	var buttons [][]InlineKeyboardButton
	for i := 0; i < len(state.OptionLabels); i++ {
		isSelected := false
		for _, sel := range state.Selected {
			if sel == i {
				isSelected = true
				break
			}
		}

		var prefix string
		if isSelected {
			prefix = "☑ "
		} else {
			prefix = "☐ "
		}

		label := state.OptionLabels[i]
		if label == "" {
			label = "Option " + strconv.Itoa(i+1)
		}

		// New callback format: ms:session:qIdx:optIdx
		callbackData := fmt.Sprintf("ms:%s:%d:%d", state.Session, state.QuestionIndex, i)
		if len(callbackData) > 64 {
			callbackData = callbackData[:64]
		}

		buttons = append(buttons, []InlineKeyboardButton{
			{Text: prefix + label, CallbackData: callbackData},
		})
	}

	// Add Submit button: ms:session:qIdx:-1
	submitData := fmt.Sprintf("ms:%s:%d:-1", state.Session, state.QuestionIndex)
	buttons = append(buttons, []InlineKeyboardButton{
		{Text: "✓ Submit", CallbackData: submitData},
	})

	// Edit message with new keyboard (: через пакетный
	// EditMessageWithKeyboard — сохраняет rate-limit retry и сплит длинных
	// текстов, сырой telegramAPI editMessageText убран).
	keyboard := map[string][][]InlineKeyboardButton{
		"inline_keyboard": buttons,
	}
	keyboardJSON, _ := json.Marshal(keyboard)

	editMessageWithKeyboard(config, chatID, messageID, newText, string(keyboardJSON))
}

const authTmuxSession = "claude-auth"

func handleAuth(config *Config, chatID, threadID int64) {
	io := &telegramActionIO{config: config, chatID: chatID, threadID: threadID}
	if err := startAuthFlow(io); err != nil {
		logDebug("auth start: %v", err)
	}
}

func handleAuthCode(config *Config, chatID, threadID int64, code string) {
	io := &telegramActionIO{config: config, chatID: chatID, threadID: threadID}
	if err := submitAuthCodeFlow(code, io); err != nil {
		logDebug("auth code: %v", err)
	}
}

// restartSession kills the existing tmux session (if any), cleans up hook state
// files, and creates a fresh tmux session for the given session name. Sends
// progress/error messages to (chatID, threadID). Used by /new (no args) and
// /backend. No-op safe: if the session is not currently running, just starts it.
// formatBackendStatus returns a multi-line Telegram message describing the
// backend currently effective for the session and the list of available backends.
// Peak status is computed at call time.
func formatBackendStatus(config *Config, sessionName string) string {
	return formatBackendStatusAt(config, sessionName, time.Now())
}

// formatBackendStatusAt builds the same message as formatBackendStatus with an
// explicit timestamp — peak status depends on time, injected here for tests.
func formatBackendStatusAt(config *Config, sessionName string, now time.Time) string {
	current := "(none)"
	source := "default"
	if info, ok := config.Sessions[sessionName]; ok && info != nil && info.Backend != "" {
		current = info.Backend
		source = "session"
	} else if config.DefaultBackend != "" {
		current = config.DefaultBackend
	} else {
		source = "(no default)"
	}

	var b strings.Builder
	fmt.Fprintf(&b, "🔌 Backend: %s", current)
	if cfgpkg.BackendKnown(config, current) {
		fmt.Fprintf(&b, " %s", backendPeakEmoji(config, current, now))
	}
	if status := getPeakStatus(config, sessionName, now); status != "" {
		fmt.Fprintf(&b, " (%s)", status)
	}
	b.WriteString("\n")
	fmt.Fprintf(&b, "Source: %s (default: %s)\n", source, config.DefaultBackend)
	if line := proxyBackendStatusFn(config, current); line != "" {
		b.WriteString(line + "\n")
	}

	if len(config.Backends) == 0 {
		b.WriteString("\nNo backends configured. Add 'backends' to ~/.godpack.json.")
		return b.String()
	}

	b.WriteString("\nAvailable:\n")
	keys := make([]string, 0, len(config.Backends))
	for k := range config.Backends {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		env := config.Backends[k]
		url := env["ANTHROPIC_BASE_URL"]
		model := env["ANTHROPIC_DEFAULT_SONNET_MODEL"]
		if model == "" {
			model = env["ANTHROPIC_MODEL"]
		}
		fmt.Fprintf(&b, "• %s %s — %s (%s)", k, backendPeakEmoji(config, k, now), url, model)
		if status := peakStatusForBackend(config, k, now); status != "" {
			fmt.Fprintf(&b, " (%s)", status)
		}
		b.WriteString("\n")
		// Градация «провайдер → модель»: под бэкендом — его
		// модели; адрес для выбора — "backend/alias".
		for _, alias := range cfgpkg.BackendModelAliases(config, k) {
			menv := cfgpkg.ResolveBackendEnvByName(config, k+"/"+alias)
			mmodel := menv["ANTHROPIC_DEFAULT_SONNET_MODEL"]
			if mmodel == "" {
				mmodel = menv["ANTHROPIC_MODEL"]
			}
			fmt.Fprintf(&b, "  · %s — %s (адрес: %s/%s)\n", alias, mmodel, k, alias)
		}
	}
	return b.String()
}
