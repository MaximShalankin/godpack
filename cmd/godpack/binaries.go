package main

// Поиск бинарей установки (: tmux-часть уехала в
// internal/tmuxx; Claude-специфика — в internal/harness/claudecode (Р4.4):
// обнаружение бинаря, аргументы, settings-инъекция, OAuth-правило).
// Здесь остаётся godpackPath и тонкий запуск процесса.

import (
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/harness/claudecode"
	"github.com/MaximShalankin/godpack/internal/paths"
	"github.com/MaximShalankin/godpack/internal/permissions"
	"github.com/MaximShalankin/godpack/internal/sessions"
	"github.com/MaximShalankin/godpack/internal/tmuxx"
)

var (
	godpackPath string
	claudePath  string
)

func initPaths() {
	tmuxx.Init()

	// Find the godpack binary — prefer ~/bin/godpack (canonical install
	// path), then PATH, then legacy ~/bin/tgtmux (migration), then the
	// current executable as last resort.
	home, _ := os.UserHomeDir()
	binGodpack := home + "/bin/godpack"
	binLegacy := home + "/bin/tgtmux"
	if _, err := os.Stat(binGodpack); err == nil {
		godpackPath = binGodpack
	} else if path, err := exec.LookPath("godpack"); err == nil {
		godpackPath = path
	} else if _, err := os.Stat(binLegacy); err == nil {
		godpackPath = binLegacy
	} else if path, err := exec.LookPath("tgtmux"); err == nil {
		godpackPath = path
	} else if exe, err := os.Executable(); err == nil {
		godpackPath = exe
	}

	claudePath = claudecode.FindBinary()

}

// launchOptionsForCwd — режим запуска claude по access-политике сессии:
// дефолт full (skip-флаг), gated — manual без skip, чтобы
// PermissionRequest-хук показал карточку, а Claude — свой диалог.
// /P3: host-child наследует политику mother через
// permissions.Autonomy (base-резолв).
func launchOptionsForCwd(cfg *Config, cwd string) claudecode.LaunchOptions {
	opts := claudecode.LaunchOptions{SkipPermissions: true}
	if cfg == nil {
		return opts
	}
	name, _, found := sessions.FindByCwd(cfg, cwd)
	if !found {
		return opts
	}
	if mode, _ := permissions.FromConfig(cfg).Autonomy(name, name); mode == permissions.AutonomyGated {
		return claudecode.LaunchOptions{PermissionMode: "manual"}
	}
	return opts
}

// runClaudeRaw runs claude directly (used inside tmux sessions).
// sessionName приходит из pane (`godpack run --session <name>`) и делает
// резолв backend'а детерминированным при дубле path (F5).
func runClaudeRaw(continueSession bool, sessionName string) error {
	// Resolve the backend directly from config: the in-tmux process
	// reads ~/.godpack.json itself instead of inheriting env vars injected through
	// the tmux tty, which corrupted model names containing special characters.
	cfg, _ := loadConfig()
	cwd, _ := os.Getwd()
	backendEnvMap := resolveBackendEnvForCwd(cfg, cwd)
	if sessionName != "" {
		if env := resolveBackendEnv(cfg, sessionName); len(env) > 0 {
			backendEnvMap = env
		}
	}

	// P2: контейнер не должен ходить в loopback-прокси; host — Ensure.
	if inContainerFn() {
		backend := proxyBackendForCwd(cfg, cwd)
		if sessionName != "" {
			backend = proxyBackendForSession(cfg, sessionName)
		}
		if cfg != nil {
			if _, mode := config.BackendProxyMode(cfg, backend); mode != config.BackendModeDirect {
				return fmt.Errorf("backend %q использует loopback LiteLLM-прокси — в контейнере недоступен (P3)", backend)
			}
		}
	} else if err := proxyEnsureCwd(cfg, cwd, sessionName); err != nil {
		return err
	}

	opts := launchOptionsForCwd(cfg, cwd)
	crossSession := instanceCrossSessionForCwd(cwd)
	//: settings — файлом, не inline в argv (токен backend'а
	// виден в /proc/*/cmdline и ps aux). Файл — per-session run-dir 0600;
	// в контейнере это gp-home (та же граница, что filtered config).
	args := claudecode.InteractiveArgsWithOptions(backendEnvMap, continueSession,
		crossSession, opts)
	if len(backendEnvMap) > 0 || crossSession == "off" || crossSession == "inbound" {
		settingsJSON := claudecode.SettingsJSONWithPolicy(claudecode.MergeAnthropicEnv(backendEnvMap), crossSession)
		settingsPath, err := writeClaudeSettingsFile(settingsJSON)
		if err != nil {
			return fmt.Errorf("claude settings file: %w", err)
		}
		args = claudecode.InteractiveArgsWithOptionsFile(backendEnvMap, continueSession,
			crossSession, opts, settingsPath)
	}

	//: capability-контракт MCP. В контейнере проектный
	// .mcp.json пропагатируется как есть — host-exec-серверы (vault) падают
	// ENOENT. Запускаем claude со строгим фильтрованным конфигом: скрытые
	// серверы не спавнятся, SessionStart честно объявляет их недоступными.
	// Host-сессии этот путь не меняет (регресс: ничего не фильтруется).
	if inContainerFn() {
		var override map[string]string
		if cfg != nil {
			override = cfg.McpRequires
		}
		if filtered, hidden, err := claudecode.FilterProjectMcp(cwd, override); err != nil {
			log.Printf("[godpack] WARNING: container mcp filter: %v (запуск с проектным .mcp.json)", err)
		} else if filtered != nil {
			mcpPath, err := writeContainerMcpConfig(filtered)
			if err != nil {
				return fmt.Errorf("container mcp config: %w", err)
			}
			args = append(args, "--strict-mcp-config", "--mcp-config", mcpPath)
			log.Printf("[godpack] container: MCP hidden (host-exec): %v", hidden)
		}
	}

	// OAuth token: only when the backend does NOT carry its own auth token
	// and no token is already present in the environment.
	var extraEnv []string
	if cfg != nil {
		if env, ok := claudecode.OAuthEnvVar(cfg.OAuthToken, backendEnvMap); ok {
			extraEnv = append(extraEnv, env)
		}
	}
	return claudecode.ExecInteractive(args, extraEnv)
}

// writeClaudeSettingsFile — settings JSON в per-session run-dir (0600).
// Идемпотентно (перезаписывает при каждом запуске — backend мог
// переключиться); путь один на процесс запуска, поэтому один файл на
// сессию достаточен.
func writeClaudeSettingsFile(json string) (string, error) {
	dir := paths.RunDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	path := filepath.Join(dir, "claude-settings.json")
	if err := os.WriteFile(path, []byte(json), 0o600); err != nil {
		return "", err
	}
	return path, nil
}

// writeContainerMcpConfig — отфильтрованный .mcp.json для
// --strict-mcp-config: per-session run-dir, 0600,
// перезаписывается на каждый запуск (декларации могли измениться).
func writeContainerMcpConfig(jsonBytes []byte) (string, error) {
	dir := paths.RunDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	path := filepath.Join(dir, "container-mcp.json")
	if err := os.WriteFile(path, append(jsonBytes, '\n'), 0o600); err != nil {
		return "", err
	}
	return path, nil
}
