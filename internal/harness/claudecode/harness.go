package claudecode

// harness.go — реализация интерфейсов internal/harness для Claude Code
//. Session — tmux-pane с `godpack run` внутри (godpack run
// exec'ит claude с аргументами из launch.go) — тонкая обёртка над
// internal/tmuxx. Скелет проекта/топики/конфиг — забота ядра (main),
// не harness'а.

import (
	"time"

	"github.com/MaximShalankin/godpack/internal/harness"
	"github.com/MaximShalankin/godpack/internal/tmuxx"
)

// ClaudeCode — Harness Claude Code.
type ClaudeCode struct{}

// Compile-time проверка контрактов.
var (
	_ harness.Harness = ClaudeCode{}
	_ harness.Session = (*TmuxSession)(nil)
)

func (ClaudeCode) Name() string { return "claudecode" }

func (ClaudeCode) Detect() string { return FindBinary() }

func (ClaudeCode) Health() error { return Health() }

func (ClaudeCode) TranscriptDir(projectPath string) string { return TranscriptDir(projectPath) }

// TmuxSession — harness.Session поверх tmux-панели (:
// «те же tmux-панели с CLI»).
type TmuxSession struct {
	TmuxName     string // claude-<name>
	ShortName    string
	WorkDir      string
	GodpackPath  string // бинарь для `godpack run` внутри pane
	Transcript   string // известный путь транскрипта ("" — вычислить)
	continueSess bool
}

// NewTmuxSession — сессия Claude в tmux. continueSession = `claude -c`.
func NewTmuxSession(godpackPath, tmuxName, shortName, workDir string, continueSession bool) *TmuxSession {
	return &TmuxSession{
		TmuxName:     tmuxName,
		ShortName:    shortName,
		WorkDir:      workDir,
		GodpackPath:  godpackPath,
		continueSess: continueSession,
	}
}

// Start — создать pane (идемпотентно: существующая — ok) и дождаться
// готовности claude.
func (s *TmuxSession) Start() error {
	if !tmuxx.SessionExists(s.TmuxName) {
		if err := tmuxx.CreateSession(s.GodpackPath, s.TmuxName, s.ShortName, s.WorkDir, s.continueSess); err != nil {
			return err
		}
	}
	return tmuxx.WaitForClaude(s.TmuxName, 30*time.Second)
}

// Send — текст как ввод пользователя (paste+Enter семантика tmuxx).
func (s *TmuxSession) Send(text string) error { return tmuxx.SendText(s.TmuxName, text) }

// Stop — мягко: Ctrl-C не шлём (это Interrupt); сессия убивается целиком.
func (s *TmuxSession) Stop() error { return tmuxx.KillSessionAndWait(s.TmuxName, 30*time.Second) }

// Interrupt — Esc в pane (прервать текущий ход, сессия живёт).
func (s *TmuxSession) Interrupt() error { return tmuxx.SendKeys(s.TmuxName, "Escape") }

// TranscriptSource — путь транскрипта: явно заданный или свежайший в
// каталоге проекта.
func (s *TmuxSession) TranscriptSource() string {
	if s.Transcript != "" {
		return s.Transcript
	}
	return FindTranscriptPath(s.WorkDir)
}

// ContextInfo — снимок /context из буфера pane (nil, если не найден).
func (s *TmuxSession) ContextInfo() []string {
	// Полноценный разбор /context живёт в actions (/context-команда);
	// здесь — только «есть ли свежий снимок в буфере».
	return nil
}
