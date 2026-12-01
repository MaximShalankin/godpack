// Package generic — конфиг-управляемый адаптер для любого TUI-CLI
// (workstream D): запуск в tmux по bin/args, ожидание
// готовности по regex, стартовые клавиши для trust-диалогов.
//
// Это T0/T1: транспорт и жизненный цикл. Хуков, permissions, точных
// метрик и транскриптов у generic нет — не выдаём их за first-class.
package generic

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	harnesspkg "github.com/MaximShalankin/godpack/internal/harness"
)

// Profile — проверенный generic-профиль из конфига.
type Profile struct {
	Bin           string
	Args          []string
	Ready         *regexp.Regexp
	Startup       *regexp.Regexp
	StartupKeys   []string
	TranscriptDir string
}

// NewProfile валидирует конфиг и компилирует regex'ы. ReadyRegex
// обязателен: без него нельзя отличить «CLI поднялся» от «ещё грузится».
func NewProfile(bin string, args []string, readyRegex, startupRegex string, startupKeys []string, transcriptDir string) (Profile, error) {
	bin = strings.TrimSpace(bin)
	if bin == "" {
		return Profile{}, fmt.Errorf("generic harness: bin is required")
	}
	if strings.ContainsAny(bin, " \t\n") {
		return Profile{}, fmt.Errorf("generic harness: bin must be a single path/name, got %q", bin)
	}
	readyRegex = strings.TrimSpace(readyRegex)
	if readyRegex == "" {
		return Profile{}, fmt.Errorf("generic harness: ready_regex is required")
	}
	ready, err := regexp.Compile(readyRegex)
	if err != nil {
		return Profile{}, fmt.Errorf("generic harness: ready_regex: %w", err)
	}
	var startup *regexp.Regexp
	if strings.TrimSpace(startupRegex) != "" {
		startup, err = regexp.Compile(startupRegex)
		if err != nil {
			return Profile{}, fmt.Errorf("generic harness: startup_regex: %w", err)
		}
		if len(startupKeys) == 0 {
			startupKeys = []string{"Enter"}
		}
	}
	return Profile{
		Bin:           bin,
		Args:          append([]string(nil), args...),
		Ready:         ready,
		Startup:       startup,
		StartupKeys:   append([]string(nil), startupKeys...),
		TranscriptDir: transcriptDir,
	}, nil
}

// CommandLine — argv для tmux new-session (bin + args, без shell).
func (p Profile) CommandLine() []string {
	out := make([]string, 0, 1+len(p.Args))
	out = append(out, p.Bin)
	out = append(out, p.Args...)
	return out
}

// ReadyMatches проверяет, что экран панели дошёл до готовности.
func (p Profile) ReadyMatches(screen string) bool {
	return p.Ready != nil && p.Ready.MatchString(screen)
}

// StartupMatches — на экране стартовый диалог, который нужно закрыть.
func (p Profile) StartupMatches(screen string) bool {
	return p.Startup != nil && p.Startup.MatchString(screen)
}

// Harness реализует harness.Harness без привязки к tmux: Detect/Health
// нужны doctor'у, TranscriptDir — будущим метрикам.
type Harness struct {
	Profile Profile
}

var _ harnesspkg.Harness = Harness{}

func (h Harness) Name() string { return "generic" }

func (h Harness) Detect() string {
	path, err := exec.LookPath(h.Profile.Bin)
	if err != nil {
		return ""
	}
	return path
}

func (h Harness) Health() error {
	if h.Profile.Bin == "" {
		return fmt.Errorf("generic harness: bin is not configured")
	}
	if h.Detect() == "" {
		return fmt.Errorf("generic harness: binary %q not found in PATH", h.Profile.Bin)
	}
	if h.Profile.Ready == nil {
		return fmt.Errorf("generic harness: ready_regex is not configured")
	}
	return nil
}

func (h Harness) TranscriptDir(string) string {
	dir := h.Profile.TranscriptDir
	if dir == "" {
		return ""
	}
	if strings.HasPrefix(dir, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, strings.TrimPrefix(dir, "~/"))
		}
	}
	return dir
}
