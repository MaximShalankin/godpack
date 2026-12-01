// Package claudecode — harness-реализация Claude Code:
// бинарник claude, аргументы запуска и settings-инъекция бэкендов,
// ~/.claude-пути транскриптов. Вся Claude-специфика — только здесь
// (grep-критерий Р4.4: вне internal/harness нет `.claude`-путей и
// запуска `claude`).

package claudecode

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"strconv"
	"strings"
)

// FindBinary — поиск бинарника claude: PATH, затем известные установки
// (nvm/fnm/volta/asdf). "" — не найден. Перенесено из main binaries.go.
func FindBinary() string {
	if path, err := exec.LookPath("claude"); err == nil {
		return path
	}
	home, _ := os.UserHomeDir()
	claudePaths := []string{
		// Common installation locations
		home + "/.local/bin/claude",
		"/usr/local/bin/claude",
		// volta
		home + "/.volta/bin/claude",
		// asdf
		home + "/.asdf/shims/claude",
	}
	for _, p := range claudePaths {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	// nvm — latest installed Node version
	nvmDir := home + "/.nvm/versions/node"
	if entries, err := os.ReadDir(nvmDir); err == nil && len(entries) > 0 {
		var latest string
		for _, entry := range entries {
			if entry.IsDir() && (latest == "" || entry.Name() > latest) {
				latest = entry.Name()
			}
		}
		if latest != "" {
			candidate := nvmDir + "/" + latest + "/bin/claude"
			if _, err := os.Stat(candidate); err == nil {
				return candidate
			}
		}
	}
	return ""
}

// Health — бинарник найден (запускаемость проверяется по факту Start).
func Health() error {
	if FindBinary() == "" {
		return errNoBinary
	}
	return nil
}

var errNoBinary = errors.New("claude binary not found")

// KnownAnthropicKeys — полный список ANTHROPIC_* env-переменных, которые
// Claude Code консультирует для конфигурации бэкенда.
var KnownAnthropicKeys = []string{
	"ANTHROPIC_BASE_URL",
	"ANTHROPIC_AUTH_TOKEN",
	"ANTHROPIC_API_KEY",
	"ANTHROPIC_MODEL",
	"ANTHROPIC_DEFAULT_HAIKU_MODEL",
	"ANTHROPIC_DEFAULT_SONNET_MODEL",
	"ANTHROPIC_DEFAULT_OPUS_MODEL",
	"ANTHROPIC_SMALL_FAST_MODEL",
	// chess_sim C4: окно контекста для gateway-моделей, которых CLI не
	// знает (иначе «assumes a context window of 200k»). Задаётся в env
	// backend'а при необходимости (docs/backends.md).
	"CLAUDE_CODE_MAX_CONTEXT_TOKENS",
}

// MergeAnthropicEnv строит env-блок для --settings активного бэкенда:
// наследованные ANTHROPIC_* процесса, поверх — значения бэкенда из конфига
// (они авторитетны и не искажены tmux tty —). Результат
// нормализуется (NormalizeAnthropicModels): эффективный env одинаков на
// host и в контейнере.
func MergeAnthropicEnv(backendEnvMap map[string]string) map[string]string {
	out := make(map[string]string)
	for _, key := range KnownAnthropicKeys {
		if val := os.Getenv(key); val != "" {
			out[key] = val
		}
	}
	for k, v := range backendEnvMap {
		out[k] = v
	}
	return NormalizeAnthropicModels(out)
}

// NormalizeAnthropicModels дозаполняет отсутствующие model-переменные из
// присутствующих: backend в конфиге godpack должен быть
// self-contained — контейнерные сессии не имеют user-settings backfill
// (~/.claude/settings.json хоста), и без OPUS-маппинга CLI уходил в
// дефолт claude-opus-5-5 → 400 от gateway. Явно заданные значения не
// перетираются. Возвращает копию.
func NormalizeAnthropicModels(env map[string]string) map[string]string {
	out := make(map[string]string, len(env)+3)
	for k, v := range env {
		out[k] = v
	}
	sonnet := out["ANTHROPIC_DEFAULT_SONNET_MODEL"]
	if sonnet == "" {
		sonnet = out["ANTHROPIC_MODEL"]
	}
	haiku := out["ANTHROPIC_DEFAULT_HAIKU_MODEL"]
	fill := func(key, val string) {
		if out[key] == "" && val != "" {
			out[key] = val
		}
	}
	fill("ANTHROPIC_MODEL", sonnet)
	fill("ANTHROPIC_DEFAULT_OPUS_MODEL", sonnet)
	fill("CLAUDE_CODE_SUBAGENT_MODEL", sonnet)
	fill("ANTHROPIC_SMALL_FAST_MODEL", haiku)
	return out
}

// InteractiveArgs — аргументы интерактивного запуска (godpack run внутри
// tmux): skip-permissions + settings-инъекция бэкенда + -c для continue.
func InteractiveArgs(backendEnvMap map[string]string, continueSession bool) []string {
	return InteractiveArgsWithPolicy(backendEnvMap, continueSession, "on")
}

// InteractiveArgsWithPolicy — как InteractiveArgs, плюс политика
// cross-session messaging для sub-harness:
// off — child не принимает и не отправляет; inbound — принимает, но не
// отправляет; on — без ограничений. Parent сюда не попадает (у него нет
// instance-manifest).
func InteractiveArgsWithPolicy(backendEnvMap map[string]string, continueSession bool, crossSession string) []string {
	return InteractiveArgsWithOptions(backendEnvMap, continueSession, crossSession, LaunchOptions{SkipPermissions: true})
}

// LaunchOptions — режим интерактивного запуска:
//
//	SkipPermissions — текущий full-режим (--dangerously-skip-permissions);
//	PermissionMode — явный --permission-mode ("" — без флага). Для
//
// gated используется "manual": Claude показывает
// свой диалог, PermissionRequest-хук не решает.
type LaunchOptions struct {
	SkipPermissions bool
	PermissionMode  string
}

// InteractiveArgsWithOptions — аргументы интерактивного запуска с
// выбранным режимом разрешений. Settings — inline JSON (см. также
// InteractiveArgsWithOptionsFile: файл вместо inline).
func InteractiveArgsWithOptions(backendEnvMap map[string]string, continueSession bool, crossSession string, opts LaunchOptions) []string {
	return interactiveArgs(backendEnvMap, continueSession, crossSession, opts,
		"--settings", SettingsJSONWithPolicy(MergeAnthropicEnv(backendEnvMap), crossSession))
}

// InteractiveArgsWithOptionsFile — как InteractiveArgsWithOptions, но
// settings подаётся путём к файлу: inline-JSON с токеном
// backend'а виден в argv процесса (/proc/*/cmdline, ps aux), файл 0600 —
// нет. Файл пишет вызывающий (см. SettingsJSONWithPolicy для контента).
func InteractiveArgsWithOptionsFile(backendEnvMap map[string]string, continueSession bool, crossSession string, opts LaunchOptions, settingsPath string) []string {
	return interactiveArgs(backendEnvMap, continueSession, crossSession, opts,
		"--settings", settingsPath)
}

func interactiveArgs(backendEnvMap map[string]string, continueSession bool, crossSession string, opts LaunchOptions, settingsFlag, settingsValue string) []string {
	var args []string
	if opts.SkipPermissions {
		args = append(args, "--dangerously-skip-permissions")
	}
	if opts.PermissionMode != "" {
		args = append(args, "--permission-mode", opts.PermissionMode)
	}
	restricted := crossSession == "off" || crossSession == "inbound"
	if len(backendEnvMap) > 0 || restricted {
		args = append(args, settingsFlag, settingsValue)
	}
	if restricted {
		// --disallowedTools сильнее permissions.deny и не зависит от
		// --dangerously-skip-permissions.
		args = append(args, "--disallowedTools", "SendMessage,SendFile")
	}
	if continueSession {
		args = append(args, "-c")
	}
	return args
}

// HeadlessArgs — аргументы `claude -p` (автоматизации, one-shot в личке).
func HeadlessArgs(prompt string, maxTurns int, allowedTools []string) []string {
	args := []string{"-p", prompt, "--max-turns", strconv.Itoa(maxTurns)}
	if len(allowedTools) > 0 {
		args = append(args, "--allowedTools", strings.Join(allowedTools, ","))
	}
	return args
}

// OAuthEnvVar — CLAUDE_CODE_OAUTH_TOKEN инжектится, только когда бэкенд
// не несёт свой auth token и в env его ещё нет (правило runClaudeRaw).
func OAuthEnvVar(oauthToken string, backendEnvMap map[string]string) (string, bool) {
	if _, has := backendEnvMap["ANTHROPIC_AUTH_TOKEN"]; has {
		return "", false
	}
	if oauthToken == "" || os.Getenv("CLAUDE_CODE_OAUTH_TOKEN") != "" {
		return "", false
	}
	return "CLAUDE_CODE_OAUTH_TOKEN=" + oauthToken, true
}

// SettingsJSON — JSON для --settings {"env": {...}}.
func SettingsJSON(env map[string]string) string {
	data, _ := json.Marshal(map[string]map[string]string{"env": env})
	return string(data)
}

// SettingsJSONWithPolicy — settings-инъекция бэкенда + crossSessionInbound
// для sub-harness. on не добавляет ключ: действует дефолт
// Claude Code.
func SettingsJSONWithPolicy(env map[string]string, crossSession string) string {
	settings := map[string]any{"env": env}
	switch crossSession {
	case "off":
		settings["crossSessionInbound"] = "refuse"
	case "inbound":
		settings["crossSessionInbound"] = "accept"
	}
	data, _ := json.Marshal(settings)
	return string(data)
}

// ExecInteractive — интерактивный запуск claude со stdio текущего процесса
// (godpack run внутри tmux-pane). extraEnv — дополнения к os.Environ()
// (OAuth-правило и пр.).
func ExecInteractive(args []string, extraEnv []string) error {
	bin := FindBinary()
	if bin == "" {
		return errNoBinary
	}
	//: новая папка без trust-записи = мёртвая сессия (trust-диалог).
	if cwd, err := os.Getwd(); err == nil {
		_ = MarkTrusted(cwd)
	}
	cmd := exec.Command(bin, args...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if len(extraEnv) > 0 {
		cmd.Env = append(os.Environ(), extraEnv...)
	}
	return cmd.Run()
}

// ExecHeadless — `claude -p …` с ограничениями ctx, рабочей папкой dir и
// env-подменой (env=nil → os.Environ(); иначе os.Environ()+env).
// Возвращает stdout и stderr раздельно — составление ответа (trim/склейка)
// на стороне вызывающего (автоматизации и one-shot в личке расходятся).
func ExecHeadless(ctx context.Context, args []string, dir string, env map[string]string) (string, string, error) {
	bin := FindBinary()
	if bin == "" {
		return "", "", errNoBinary
	}
	if dir != "" {
		_ = MarkTrusted(dir) //
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	if dir != "" {
		cmd.Dir = dir
	}
	if len(env) > 0 {
		cmd.Env = os.Environ()
		for k, v := range env {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	runErr := cmd.Run()
	return stdout.String(), stderr.String(), runErr
}

// InteractiveShellLine — командная строка интерактивного запуска для
// вбивания в shell (tmux send-keys): бинарник + skip-permissions.
// Бэкенд-env сюда не входит: auth-диалог должен идти к Anthropic напрямую.
func InteractiveShellLine() string {
	return FindBinary() + " --dangerously-skip-permissions"
}
