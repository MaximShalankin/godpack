// Package paths resolves godpack data file locations (
// ). GODPACK_HOME overrides the data root — for tests and
// non-standard installs; the legacy TGTMUX_HOME is still honored during
// migration. By default everything lives in the user's home directory:
// ~/.godpack.json, ~/.godpack-logs/, ~/.godpack.lock, … OS-level unit
// locations (~/Library/LaunchAgents, ~/.config/systemd) are NOT data
// paths and stay in the real home.
package paths

import (
	"os"
	"path/filepath"
)

// Home returns the data root: $GODPACK_HOME, legacy $TGTMUX_HOME, else
// the user home.
func Home() string {
	if d := os.Getenv("GODPACK_HOME"); d != "" {
		return d
	}
	if d := os.Getenv("TGTMUX_HOME"); d != "" {
		return d
	}
	h, _ := os.UserHomeDir()
	return h
}

// Isolated reports whether the data root was overridden from the
// environment ($GODPACK_HOME or legacy $TGTMUX_HOME). Isolated runs
// (acceptance scratch, containers, tests) must not touch machine-wide
// state: launchd/systemd jobs carry a global label, and the legacy debug
// log lives in a shared /tmp — both are the other contours' (/071).
func Isolated() bool {
	return os.Getenv("GODPACK_HOME") != "" || os.Getenv("TGTMUX_HOME") != ""
}

// DebugLog returns the hook debug log path: inside the isolated data root
// when Isolated(), otherwise the legacy shared /tmp file — kept for tail
// habits and reboot-TTL. One resolver for every debug writer;
// main.logDebug calls it.
func DebugLog() string {
	if Isolated() {
		return filepath.Join(Home(), "godpack-hook-debug.log")
	}
	return "/tmp/godpack-hook-debug.log"
}

// LegacyFile returns Home()/name for reading pre-rename files
// (: config/state fallback during migration).
func LegacyFile(name string) string {
	return filepath.Join(Home(), name)
}

// File returns Home()/name for a dotfile living in the data root
// (e.g. ".godpack.json", ".godpack.lock").
func File(name string) string {
	return filepath.Join(Home(), name)
}

// Logs returns the logs root: Home()/.godpack-logs.
func Logs() string {
	return filepath.Join(Home(), ".godpack-logs")
}

// LogsJoin returns a path inside the logs root.
func LogsJoin(elem ...string) string {
	return filepath.Join(append([]string{Logs()}, elem...)...)
}

// AddonsD returns the disk addons root: Home()/.godpack-addons
// (порция 5.1) — пользовательские JS-аддоны без пересборки
// ядра. Имя — в стиле соседних dotfile-путей (~/.godpack-logs).
func AddonsD() string {
	return filepath.Join(Home(), ".godpack-addons")
}

// RecipesD returns the global recipes root: Home()/.godpack-recipes
// . Устанавливаются через `godpack run install <git-url>`;
// при резолве имени рецепта project-каталог имеет приоритет над global.
func RecipesD() string {
	return filepath.Join(Home(), ".godpack-recipes")
}

// LegacyAddonsD returns the pre-rename disk addons root, used as a
// read-only fallback until `godpack migrate` copies it.
func LegacyAddonsD() string {
	return filepath.Join(Home(), ".tgtmux-addons")
}

// RunDir — каталог рантайм-координации сессии (answering-маркеры,
// answers, answer-order, skip, askuser-done, pending-файлы вопросов,
// ). Для host-сессии — ~/.godpack-run; для container-сессии
// GODPACK_HOME=gp-home, и тот же абсолютный путь смонтирован в контейнер.
func RunDir() string {
	return filepath.Join(Home(), ".godpack-run")
}

// RunFile — файл внутри RunDir.
func RunFile(name string) string {
	return filepath.Join(RunDir(), name)
}

// RunDirResolver — shim из main: per-session каталог координации для
// container-сессии (host-сторона). "" — RunDir(). Внутри контейнера
// резолвер не ставится: GODPACK_HOME уже per-session.
var RunDirResolver func(session string) string

// RunDirFor — каталог координации конкретной сессии.
func RunDirFor(session string) string {
	if RunDirResolver != nil {
		if d := RunDirResolver(session); d != "" {
			return d
		}
	}
	return RunDir()
}

// RunFileFor — файл в каталоге координации сессии.
func RunFileFor(session, name string) string {
	return filepath.Join(RunDirFor(session), name)
}

// EnsureRunDir создаёт каталог координации сессии (0700).
func EnsureRunDir(session string) error {
	return os.MkdirAll(RunDirFor(session), 0700)
}

// ResolveBestEffort resolves symlinks along the longest existing ancestor of p.
// The target file may not exist yet (a Write target), so EvalSymlinks on p
// itself fails — the tail is appended to the resolved parent instead. Shared
// by the inbox/vault path gates (/051).
func ResolveBestEffort(p string) string {
	if p == "" {
		return ""
	}
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	dir, rest := filepath.Split(p)
	if dir == "" || dir == string(filepath.Separator) || dir == "./" {
		return filepath.Clean(p)
	}
	return filepath.Join(ResolveBestEffort(filepath.Clean(dir)), rest)
}
