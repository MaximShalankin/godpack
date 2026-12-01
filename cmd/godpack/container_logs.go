package main

// container_logs.go — мост наблюдаемости container-сессий (
// P2.1). Host-listener читает/пишет event log, last-sidecar, pending-user
// и usage-queue в per-session gp-home контейнера (этот же абсолютный путь
// смонтирован в контейнер), поэтому web UI/фиды/метрики видят сессию, а
// изоляция сохраняется: в контейнере нет доступа к логам других сессий.
//
// Внутри контейнера резолверы возвращают "" — там GODPACK_HOME уже
// per-session, и обычные paths дают те же файлы.

import (
	"path/filepath"

	"github.com/MaximShalankin/godpack/internal/container"
	"github.com/MaximShalankin/godpack/internal/eventlog"
	"github.com/MaximShalankin/godpack/internal/paths"
	"github.com/MaximShalankin/godpack/internal/sessions"
)

// containerSessionLogsRoot — host-путь per-session logs container-сессии.
func containerSessionLogsRoot(name string) string {
	_, gpHome, _ := container.SessionDirs(paths.Home(), name)
	return filepath.Join(gpHome, ".godpack-logs")
}

// containerSessionInfo — info сессии, если включён контейнерный режим.
func containerSessionInfo(name string) *SessionInfo {
	cfg := currentConfig()
	if cfg == nil {
		return nil
	}
	info := cfg.Sessions[name]
	if info == nil || !info.ContainerEnabled() {
		return nil
	}
	return info
}

// containerEventsDirForSession — eventlog.SessionDirResolver: events
// container-сессии. Внутри контейнера — "" (свой GODPACK_HOME уже
// per-session).
func containerEventsDirForSession(session string) string {
	if inContainerFn() || containerSessionInfo(session) == nil {
		return ""
	}
	return filepath.Join(containerSessionLogsRoot(session), "events")
}

// claudeHomeForSession — sessions.ClaudeHomeForSession: Claude HOME
// container-сессии для метрик/транскриптов на хосте.
func claudeHomeForSession(session string) string {
	if inContainerFn() || containerSessionInfo(session) == nil {
		return ""
	}
	_, _, home := container.SessionDirs(paths.Home(), session)
	return home
}

// containerSessionLogsRoots — корни логов всех container-сессий
// (cleanup pending-user/last и usage-очереди).
func containerSessionLogsRoots() []string {
	if inContainerFn() {
		return nil
	}
	cfg := currentConfig()
	if cfg == nil {
		return nil
	}
	var out []string
	for name, info := range cfg.Sessions {
		if info == nil || !info.ContainerEnabled() {
			continue
		}
		out = append(out, containerSessionLogsRoot(name))
	}
	return out
}

// containerUsageQueuePaths — очереди usage container-сессий: хуки в
// контейнере пишут в per-session logs, host-воркер их добирает.
func containerUsageQueuePaths() []string {
	roots := containerSessionLogsRoots()
	out := make([]string, 0, len(roots))
	for _, root := range roots {
		out = append(out, filepath.Join(root, "usage", "queue.jsonl"))
	}
	return out
}

// containerRunDirForSession — paths.RunDirResolver: каталог координации
// container-сессии (answering/answers/order/skip/pending вопросов).
// Внутри контейнера — "" (RunDir() уже per-session).
func containerRunDirForSession(session string) string {
	if inContainerFn() || containerSessionInfo(session) == nil {
		return ""
	}
	_, gpHome, _ := container.SessionDirs(paths.Home(), session)
	return filepath.Join(gpHome, ".godpack-run")
}

// initSessionDirResolvers — включает мосты; вызывается в listener'е.
func initSessionDirResolvers() {
	eventlog.SessionDirResolver = containerEventsDirForSession
	sessions.ClaudeHomeForSession = claudeHomeForSession
	paths.RunDirResolver = containerRunDirForSession
}
