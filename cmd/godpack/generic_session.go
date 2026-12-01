// generic_session.go — запуск generic CLI в tmux (D2).
//
// Профиль берётся из `harness.generic`; команда запускается как argv,
// готовность ждётся по ready_regex, стартовый диалог закрывается
// startup_keys (Codex trust-диалог). В отличие от first-class harness'ов
// здесь нет хуков/транскриптов: это T0/T1.
package main

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/MaximShalankin/godpack/internal/container"
	"github.com/MaximShalankin/godpack/internal/harness/generic"
	"github.com/MaximShalankin/godpack/internal/tmuxx"
)

const (
	genericReadyTimeout = 30 * time.Second
	genericPollEvery    = 300 * time.Millisecond
)

// Seams для тестов container-пути generic (P3).
var (
	containerGenericSessionFn = tmuxx.CreateContainerCommandSession
	containerEnsureRunFn      = container.EnsureRunning
)

// startContainerGenericPane — generic CLI в контейнере:
// ensure контейнер (без mount godpack — generic его не запускает), pane
// docker exec с profile.Bin/Args. Bin должен существовать В ОБРАЗЕ.
func startContainerGenericPane(cfg *Config, name, workDir string, profile generic.Profile, tm string) error {
	spec, err := containerSpecFor(cfg, name, workDir)
	if err != nil {
		return err
	}
	spec.LinuxBinary = "" // generic не запускает godpack внутри контейнера
	//: generic-путь обходил fail-closed гейт egress — при
	// egress=proxy спавн с лежачим прокси давал тихий no-network. Гейт
	// общий с claudecode-путём (ensureEgressBeforeContainer).
	if err := ensureEgressBeforeContainer(cfg, spec); err != nil {
		return err
	}
	if err := prepareContainerState(cfg, name, spec); err != nil {
		return err
	}
	if err := containerEnsureRunFn(spec.RunArgs()); err != nil {
		return err
	}
	//: тот же spawn-гейт «уровень применён», что на
	// claudecode-пути (generic в контейнере живёт в той же сети агентов).
	if err := egressSpawnGateFn(cfg, name); err != nil {
		return err
	}
	argv := append([]string{profile.Bin}, profile.Args...)
	return containerGenericSessionFn(tm, workDir, spec.ContainerName(), argv)
}

// startInstancePane — панель ребёнка-инстанса по harness'у из реестра
// (п4): claudecode — обычный путь (container или host), generic
// — profile.Bin/Args в tmux (контейнер — тот же ensure, CLI из образа).
// SessionInfo ребёнка сохранён в конфиг ДО старта панели, поэтому harness
// читается из cfg. opencode сюда не доходит: отсекается при создании.
func startInstancePane(cfg *Config, name, workDir, tmuxName string, continueSession bool) error {
	if cfg != nil {
		if info := cfg.Sessions[name]; info != nil && sessionHarness(info) == "generic" {
			profile, err := genericProfile(cfg)
			if err != nil {
				return err
			}
			if info.ContainerEnabled() {
				return startContainerGenericPane(cfg, name, workDir, profile, tmuxName)
			}
			return tmuxx.CreateCommandSession(tmuxName, workDir, profile.Bin, profile.Args)
		}
	}
	return startClaudePane(cfg, name, workDir, tmuxName, continueSession)
}

// startDetachedGeneric создаёт/пересоздаёт generic-сессию, ждёт
// готовности и отправляет стартовый prompt. backend — опционально:
// пусто = не менять сохранённый.
func startDetachedGeneric(name, workDir, prompt, backend string) error {
	cfg := currentConfig()
	if cfg == nil {
		return fmt.Errorf("failed to load config")
	}
	profile, err := genericProfile(cfg)
	if err != nil {
		return err
	}
	workDir = expandPath(workDir)
	if _, err := os.Stat(workDir); err != nil {
		return fmt.Errorf("generic session %q: workdir %q: %w", name, workDir, err)
	}
	//: generic-сессия может жить в контейнере (CLI из образа).
	containerMode := false
	if info := cfg.Sessions[name]; info != nil && info.ContainerEnabled() {
		containerMode = true
		if err := containerAvailableFn(); err != nil {
			return fmt.Errorf("generic session %q: %w", name, err)
		}
	}
	topicID, err := ensureTopicForSession(cfg, name)
	if err != nil {
		return fmt.Errorf("generic session %q: topic: %w", name, err)
	}

	tm := sessionName(name)
	if tmuxSessionExists(tm) {
		if err := killTmuxSessionAndWait(tm, 30*time.Second); err != nil {
			return fmt.Errorf("generic session %q: kill old pane: %w", name, err)
		}
		stopContainerForTmux(tm, cfg)
	}
	// Scaffold до pane (как в claudecode-пути): workdir должен существовать
	// для контейнерного mount.
	if err := os.MkdirAll(workDir, 0755); err != nil {
		return fmt.Errorf("generic session %q: mkdir workdir: %w", name, err)
	}
	ensureProjectScaffoldReason(workDir, prompt)
	if containerMode {
		if err := startContainerGenericPane(cfg, name, workDir, profile, tm); err != nil {
			return fmt.Errorf("generic session %q: container: %w", name, err)
		}
	} else if err := tmuxx.CreateCommandSession(tm, workDir, profile.Bin, profile.Args); err != nil {
		return fmt.Errorf("generic session %q: %w", name, err)
	}

	if err := withConfigUpdate(func(c *Config) error {
		if c.Sessions == nil {
			c.Sessions = make(map[string]*SessionInfo)
		}
		info := c.Sessions[name]
		if info == nil {
			info = &SessionInfo{}
			c.Sessions[name] = info
		}
		info.TopicID = topicID
		info.Path = workDir
		info.Harness = "generic"
		if backend != "" {
			info.Backend = backend
		}
		return nil
	}); err != nil {
		return fmt.Errorf("generic session %q: save config: %w", name, err)
	}

	if err := waitForGenericReady(tm, profile); err != nil {
		return fmt.Errorf("generic session %q: %w", name, err)
	}
	if prompt != "" {
		if err := sendToTmux(tm, prompt); err != nil {
			return fmt.Errorf("generic session %q: send prompt: %w", name, err)
		}
	}
	fmt.Printf("Generic session '%s' started in tmux '%s' with topic %d\n", name, tm, topicID)
	return nil
}

// waitForGenericReady — единый poll цикла: стартовые клавиши один раз,
// затем ready_regex. Последний экран попадает в ошибку таймаута, иначе
// диагностика generic-профиля невозможна.
func waitForGenericReady(session string, profile generic.Profile) error {
	deadline := time.Now().Add(genericReadyTimeout)
	startupSent := false
	var screen string
	for time.Now().Before(deadline) {
		if out, err := tmuxx.CapturePane(session, 0); err == nil {
			screen = out
			if !startupSent && profile.StartupMatches(screen) {
				for _, key := range profile.StartupKeys {
					sendGenericKey(session, key)
				}
				startupSent = true
				time.Sleep(genericPollEvery)
				continue
			}
			if profile.ReadyMatches(screen) {
				return nil
			}
		}
		time.Sleep(genericPollEvery)
	}
	return fmt.Errorf("ready_regex %q не совпал за %s; последний экран:\n%s",
		profile.Ready.String(), genericReadyTimeout, tailScreenLines(screen, 10))
}

func sendGenericKey(session, key string) {
	args := []string{"send-keys", "-t", session}
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "enter", "return":
		args = append(args, "C-m")
	case "escape", "esc":
		args = append(args, "Escape")
	case "tab":
		args = append(args, "Tab")
	case "space":
		args = append(args, "Space")
	default:
		if len([]rune(key)) == 1 {
			args = append(args, "-l", key)
		} else {
			args = append(args, key)
		}
	}
	_ = exec.Command(tmuxx.Bin(), args...).Run()
}

func tailScreenLines(screen string, n int) string {
	lines := strings.Split(strings.TrimRight(screen, "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}
