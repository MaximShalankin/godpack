package tmuxx

// generic.go — запуск произвольной TUI-команды в tmux.
// Claude-путь остаётся в tmuxx.go (CreateSession + waitForClaude); здесь
// только транспорт: команда, workdir, remain-on-exit/mouse. Готовность
// (ready_regex) ждёт вызывающий слой — она harness-специфична.

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// CreateCommandSession создаёт detached tmux-сессию с заданной командой.
// bin и args передаются как argv (без разбора пользовательской строки):
// bin с пробелами отклоняется, каждый аргумент shell-quote'ится.
func CreateCommandSession(name, workDir, command string, args []string) error {
	if name == "" || command == "" {
		return fmt.Errorf("tmux: empty session or command")
	}
	if strings.ContainsAny(command, " \t\n") {
		return fmt.Errorf("tmux: command must be a single path/name, got %q", command)
	}
	if workDir == "" {
		return fmt.Errorf("tmux: empty workdir")
	}
	if _, err := os.Stat(workDir); err != nil {
		return fmt.Errorf("tmux: workdir %q: %w", workDir, err)
	}

	parts := make([]string, 0, 1+len(args))
	parts = append(parts, ShellQuote(command))
	for _, a := range args {
		parts = append(parts, ShellQuote(a))
	}
	runArg := "exec " + strings.Join(parts, " ")

	argv := []string{"new-session", "-d", "-s", name, "-c", workDir, LoginShell(), "-l", "-c", runArg}
	if err := exec.Command(Bin(), argv...).Run(); err != nil {
		return fmt.Errorf("tmux new-session: %w", err)
	}
	exec.Command(Bin(), "set-option", "-t", name, "remain-on-exit", "on").Run()
	exec.Command(Bin(), "set-option", "-t", name, "mouse", "on").Run()
	return nil
}

// ShellQuote — POSIX single-quote экранирование аргумента.
func ShellQuote(s string) string {
	if s == "" {
		return "''"
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// LoginShell возвращает POSIX-совместимый login shell. $SHELL
// используется, только если это zsh/bash/sh/dash/ksh и файл существует:
// fish/другие оболочки не понимают `-l -c` в нужном виде (E8).
func LoginShell() string {
	if sh := os.Getenv("SHELL"); filepath.IsAbs(sh) {
		base := filepath.Base(sh)
		switch base {
		case "zsh", "bash", "sh", "dash", "ksh":
			if _, err := os.Stat(sh); err == nil {
				return sh
			}
		}
	}
	for _, sh := range []string{"/bin/zsh", "/bin/bash", "/bin/sh"} {
		if _, err := os.Stat(sh); err == nil {
			return sh
		}
	}
	return "/bin/sh"
}
