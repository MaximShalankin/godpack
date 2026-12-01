package main

// session_spawn.go — реализация выхода out.session.spawn[harness]
//: создать или пересоздать сессию — топик, tmux-панель
// (или opencode-сервер), ожидание готовности CLI, стартовый промпт.
//
// Поведение — прежний automationSpawn, вынесенный из
// автоматизации: уведомление «⏰ запуск» остаётся у вызывающего, потому
// что его текст и момент отправки — дело сценария, а не harness'а.
//
// Занятую сессию (busy/draft) спавн не убивает никогда — возвращает
// ошибку: пересоздание панели под живым ходом потеряло бы работу.

import (
	"fmt"
	"os"
	"time"

	"github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/features"
)

// SpawnRequest — вход out.session.spawn.
type SpawnRequest struct {
	Session string // имя сессии (short name)
	Prompt  string // стартовый промпт; пусто — сессия ждёт ввода
	Workdir string // рабочий каталог; пусто — сохранённый Path сессии
	Backend string // backend для SessionInfo; пусто — не менять
	Harness string // claudecode (default) | opencode
}

// SpawnResult — результат спавна.
type SpawnResult struct {
	TopicID   int64
	Harness   string
	Restarted bool // прежняя tmux-панель была убита и пересоздана
}

// spawnSessionImpl — сам спавн. Потребители в listener'е ходят через
// адаптер spawnSession (pins_session.go), который зовёт пин.
func spawnSessionImpl(cfg *Config, req SpawnRequest) (SpawnResult, error) {
	var out SpawnResult
	if cfg == nil {
		return out, fmt.Errorf("no config")
	}
	name := req.Session
	if name == "" {
		return out, fmt.Errorf("empty session")
	}
	if req.Backend != "" && !config.BackendKnown(cfg, req.Backend) {
		return out, fmt.Errorf("unknown backend %q", req.Backend)
	}
	// порция 2: канон-окружение в первом промпте — здесь
	// один раз для всех harness-веток (claude sendToTmux / opencode
	// Send / generic sendToTmux ниже получают один и тот же req.Prompt).
	req.Prompt = withSessionPreamble(req.Prompt)
	// Гвард ДО generic/opencode-веток (review P1.3): container+иной
	// harness должен падать, а не запускаться host-процессом.
	if err := containerHarnessErrorFor(cfg.Sessions[name], req.Harness); err != nil {
		return out, err
	}

	harness := req.Harness
	if harness == "" {
		harness = sessionHarness(cfg.Sessions[name])
	}
	switch harness {
	case "claudecode", "opencode", "generic":
	default:
		return out, fmt.Errorf("unknown harness %q", harness)
	}
	out.Harness = harness

	workDir := req.Workdir
	if workDir == "" && cfg.Sessions[name] != nil {
		workDir = cfg.Sessions[name].Path
	}
	if workDir == "" {
		return out, fmt.Errorf("session %q: workdir не задан", name)
	}
	//: workdir из automation-конфига может быть "~/…"; без
	// раскрытия tmux создаёт сессию в $HOME, и хуки ошибочно привязывают
	// её к домашней сессии (сообщения уходят в чужой топик).
	workDir = expandPath(workDir)
	if _, err := os.Stat(workDir); err != nil {
		// Раньше tmux молча открывался в $HOME: сессия
		// повисала в домашнем каталоге и перехватывала хуки домашней
		// сессии. Каталог обязателен и должен существовать — контракт
		// automation-spawn (тесты session_spawn_test). Новый проект
		// создаётся через startDetachedHarness, где MkdirAll + scaffold
		// идут до pane (review P1.3, блокер 3).
		return out, fmt.Errorf("session %q: workdir %q: %w", name, workDir, err)
	}

	// v2: у harness'ов без SessionStart-хука включённые фичи
	// доезжают преамбулой спавна; claudecode получает тот же блок хуком
	// (без дубля).
	if harness != "claudecode" && req.Prompt != "" {
		req.Prompt = features.WithPreamble(req.Prompt, workDir, cfg.Features.Defaults)
	}

	if harness == "opencode" {
		// opencode: adopt/спавн сервера, ensure сессии, prompt (мост SSE).
		topicID, err := ensureTopicForSession(cfg, name)
		if err != nil {
			return out, fmt.Errorf("topic: %w", err)
		}
		out.TopicID = topicID
		if err := startDetachedOpenCode(name, workDir, req.Prompt); err != nil {
			return out, err
		}
		return out, nil
	}
	if harness == "generic" {
		tm := sessionName(name)
		if tmuxSessionExists(tm) {
			// Занятую generic-сессию не убиваем (как и Claude): текущий
			// ход — чужая работа. Проверки best-effort: pane-маркеры
			// Claude/Codex различаются.
			if isClaudeBusy(name) || paneHasDraft(tm) {
				return out, fmt.Errorf("session became busy between tick and execution — will not kill it")
			}
			out.Restarted = true
		}
		topicID, err := ensureTopicForSession(cfg, name)
		if err != nil {
			return out, fmt.Errorf("topic: %w", err)
		}
		out.TopicID = topicID
		if err := startDetachedGeneric(name, workDir, req.Prompt, req.Backend); err != nil {
			return out, err
		}
		return out, nil
	}

	tm := sessionName(name)
	if harness == "claudecode" {
		if err := proxyEnsureSession(cfg, name); err != nil {
			return out, fmt.Errorf("backend proxy: %w", err)
		}
	}
	if tmuxSessionExists(tm) {
		// Re-check under the run mutex: deferral was evaluated at tick time.
		if isClaudeBusy(name) || paneHasDraft(tm) {
			return out, fmt.Errorf("session became busy between tick and execution — will not kill it")
		}
		if err := killTmuxSessionAndWait(tm, 30*time.Second); err != nil {
			return out, fmt.Errorf("kill old session: %w", err)
		}
		//: процесс в контейнере переживает tmux kill.
		stopContainerForTmux(tm, cfg)
		out.Restarted = true
	}

	topicID, err := ensureTopicForSession(cfg, name)
	if err != nil {
		return out, fmt.Errorf("topic: %w", err)
	}
	out.TopicID = topicID

	// Persist session info BEFORE creating the tmux session (backend env is
	// resolved by cwd↔Path match inside the pane's `godpack run`).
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
		if req.Backend != "" {
			info.Backend = req.Backend
		}
		if req.Harness == "claudecode" {
			// Явный harness перебивает прежний opencode.
			info.Harness = "claudecode"
		}
		return nil
	}); err != nil {
		return out, fmt.Errorf("save session info: %w", err)
	}

	// Scaffold ДО pane (review P1.3, блокер 3): workdir и per-session HOME
	// контейнера должны существовать до mount/подготовки.
	ensureProjectScaffoldReason(workDir, req.Prompt)

	//: единый helper — container (docker exec) или host tmux.
	if err := startClaudePane(currentConfig(), name, workDir, tm, false); err != nil {
		return out, fmt.Errorf("create session: %w", err)
	}

	if err := waitForClaude(tm, 30*time.Second); err != nil {
		return out, fmt.Errorf("claude did not start: %w", err)
	}
	// Пустой промпт — ничего не шлём: paste-buffer падает на пустом тексте,
	// сессия просто ждёт ввода.
	if req.Prompt != "" {
		if err := sendToTmux(tm, req.Prompt); err != nil {
			return out, fmt.Errorf("send prompt: %w", err)
		}
	}
	return out, nil
}
