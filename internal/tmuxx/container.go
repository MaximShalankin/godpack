package tmuxx

// container.go — pane для Docker-сессии: tmux остаётся
// на хосте, а процесс pane'а — `docker exec -it` в контейнер. Весь
// tmux-транспорт (send-keys, capture-pane, kill) не меняется — это и есть
// причина выбранной архитектуры A.

import (
	"fmt"
	"log"
	"os/exec"
	"strings"
)

// containerRunArg — команда pane'а: docker exec -it -w <workdir> <ctr>
// <godpackPath> run [-c]. Аргументы shell-quote'ятся.
func containerRunArg(containerName, workDir, godpackPath string, continueSession bool) string {
	run := fmt.Sprintf("docker exec -it -w %s %s %s run",
		ShellQuote(workDir), ShellQuote(containerName), ShellQuote(godpackPath))
	if continueSession {
		run += " -c"
	}
	return run
}

// containerCommandRunArg — команда pane'а для произвольного CLI в
// контейнере (generic harness): docker exec -it -w <workdir> <ctr> argv…
func containerCommandRunArg(containerName, workDir string, argv []string) string {
	parts := []string{"docker", "exec", "-it", "-w", ShellQuote(workDir), ShellQuote(containerName)}
	for _, a := range argv {
		parts = append(parts, ShellQuote(a))
	}
	return strings.Join(parts, " ")
}

// CreateContainerCommandSession — pane запускает произвольную команду в
// контейнере (generic CLI из harness.generic;). Бинарь
// argv[0] должен существовать В ОБРАЗЕ контейнера.
func CreateContainerCommandSession(name, workDir, containerName string, argv []string) error {
	if name == "" || workDir == "" || containerName == "" || len(argv) == 0 || argv[0] == "" {
		return fmt.Errorf("tmux: empty container command session argument")
	}
	runArg := containerCommandRunArg(containerName, workDir, argv)
	args := []string{"new-session", "-d", "-s", name, "-c", workDir, LoginShell(), "-l", "-c", runArg}
	if err := exec.Command(Bin(), args...).Run(); err != nil {
		return fmt.Errorf("tmux new-session (container %s): %w", containerName, err)
	}
	exec.Command(Bin(), "set-option", "-t", name, "remain-on-exit", "on").Run()
	exec.Command(Bin(), "set-option", "-t", name, "mouse", "on").Run()
	return nil
}

// CreateContainerSession создаёт detached tmux-сессию, pane которой
// запускает godpack в контейнере. Сеть хоста не ждём: docker exec —
// локальная операция (в отличие от CreateSession на boot/wake).
func CreateContainerSession(name, shortName, workDir, containerName, godpackPath string, continueSession bool) error {
	if name == "" || containerName == "" || workDir == "" || godpackPath == "" {
		return fmt.Errorf("tmux: empty container session argument")
	}
	log.Printf("[godpack] Creating container tmux session '%s' -> %s in %s", shortName, containerName, workDir)
	runArg := containerRunArg(containerName, workDir, godpackPath, continueSession)
	args := []string{"new-session", "-d", "-s", name, "-c", workDir, LoginShell(), "-l", "-c", runArg}
	if err := exec.Command(Bin(), args...).Run(); err != nil {
		return fmt.Errorf("tmux new-session (container %s): %w", containerName, err)
	}
	exec.Command(Bin(), "set-option", "-t", name, "remain-on-exit", "on").Run()
	exec.Command(Bin(), "set-option", "-t", name, "mouse", "on").Run()
	return nil
}
