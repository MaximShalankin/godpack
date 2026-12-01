package claudecode

// install.go — установочный контракт Claude Code:
// ~/.claude/settings.json (хуки) и ~/.claude/skills/ (скиллы). Тексты
// скиллов — данные godpack, остаются в main; сюда относится только ЗНАНИЕ
// о расположении и формате. Хук-спеки строятся из hooks.Table — единой
// таблицы событий (Р4.1).

import (
	"encoding/json"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"strings"

	"github.com/MaximShalankin/godpack/internal/paths"
)

// claudeHomeDir — корень установки (~/.claude): при ЧАСТИЧНОЙ изоляции
// (GODPACK_HOME задан, а HOME остался домашним каталогом пользователя) —
// внутри изолированного корня: install/uninstall не должны
// писать хуки и скиллы в реальный ~/.claude владельца. Если HOME
// осознанно подменён (контейнерная сессия: installContainerHooks ставит
// per-session HOME, и её claude читает .claude именно там), выигрывает
// HOME — перенаправление сломало бы контейнерный seed
// (TestPrepareContainerState*). Намеренно НЕ применяется к транскриптам
// (transcript.go) и trust (trust.go): живой claude в изолированном
// прогоне бежит с реальным HOME и читает их из настоящего ~/.claude.
func claudeHomeDir() string {
	if paths.Isolated() {
		if u, err := user.Current(); err == nil && u.HomeDir == os.Getenv("HOME") {
			return paths.Home()
		}
	}
	home, _ := os.UserHomeDir()
	return home
}

// SettingsPath — ~/.claude/settings.json (в изоляции — $GODPACK_HOME/.claude/).
func SettingsPath() string {
	return filepath.Join(claudeHomeDir(), ".claude", "settings.json")
}

// SkillsDir — ~/.claude/skills (в изоляции — $GODPACK_HOME/.claude/skills).
func SkillsDir() string {
	return filepath.Join(claudeHomeDir(), ".claude", "skills")
}

// hookCommandEntry — одна запись хука в settings.json:
// {"hooks": [{"command": …, "type": "command"}], "matcher": ""}.
func hookCommandEntry(command string) interface{} {
	return map[string]interface{}{
		"hooks": []interface{}{
			map[string]interface{}{
				"command": command,
				"type":    "command",
			},
		},
		"matcher": "",
	}
}

// HookSpec — одна hook-запись: событие Claude и CLI-подкоманда godpack.
// Источник — hooks.Table (Р4.1); main маппит её сюда, чтобы install не
// зависел от пакета хуков (hooks сам пользуется transcript.go — циклы
// недопустимы).
type HookSpec struct {
	Event   string
	Command string // напр. "hook", "hook-output"
}

// HookSpecs — записи для settings.json из таблицы событий.
// SessionStart: stdout добавляется в контекст сессии — сводка inbox при
// каждом старте.
func HookSpecs(godpackPath string, table []HookSpec) map[string][]interface{} {
	specs := make(map[string][]interface{}, len(table))
	for _, h := range table {
		specs[h.Event] = []interface{}{hookCommandEntry(godpackPath + " " + h.Command)}
	}
	return specs
}

// isOwnHookCommand matches both the godpack hooks and legacy tgtmux hooks,
// so install replaces old entries and uninstall removes them.
func isOwnHookCommand(cmd string) bool {
	return strings.Contains(cmd, "godpack hook") || strings.Contains(cmd, "tgtmux hook")
}

// IsOwnHook checks if a hook entry is one of our hooks (godpack or the
// legacy tgtmux name).
func IsOwnHook(entry interface{}) bool {
	// Direct command hook: {"command": "...", "type": "command"}
	if m, ok := entry.(map[string]interface{}); ok {
		if cmd, ok := m["command"].(string); ok {
			return isOwnHookCommand(cmd)
		}
		// Wrapper hook: {"hooks": [...], "matcher": "..."}
		if hs, ok := m["hooks"].([]interface{}); ok {
			for _, h := range hs {
				if hm, ok := h.(map[string]interface{}); ok {
					if cmd, ok := hm["command"].(string); ok {
						if isOwnHookCommand(cmd) {
							return true
						}
					}
				}
			}
		}
	}
	return false
}

// removeOwnHooks removes all own hooks (godpack or legacy tgtmux) from a hook array
func removeOwnHooks(hookArray []interface{}) []interface{} {
	var result []interface{}
	for _, entry := range hookArray {
		if !IsOwnHook(entry) {
			result = append(result, entry)
		}
	}
	return result
}

// readSettings — settings.json как map (пустая map при отсутствии файла
// не допустима: читатель решает сам — поэтому ошибку отдаём).
func readSettings() (map[string]interface{}, error) {
	data, err := os.ReadFile(SettingsPath())
	if err != nil {
		return nil, fmt.Errorf("failed to read settings.json: %w", err)
	}
	var settings map[string]interface{}
	if err := json.Unmarshal(data, &settings); err != nil {
		return nil, fmt.Errorf("failed to parse settings.json: %w", err)
	}
	return settings, nil
}

// readSettingsTolerant — как readSettings, но отсутствие settings.json =
// пустой набор: install/uninstall должны работать на
// чистом HOME (контейнер, новый проект), где файла ещё нет.
func readSettingsTolerant() (map[string]interface{}, error) {
	data, err := os.ReadFile(SettingsPath())
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]interface{}{}, nil
		}
		return nil, fmt.Errorf("failed to read settings.json: %w", err)
	}
	var settings map[string]interface{}
	if err := json.Unmarshal(data, &settings); err != nil {
		return nil, fmt.Errorf("failed to parse settings.json: %w", err)
	}
	if settings == nil {
		settings = map[string]interface{}{}
	}
	return settings, nil
}

func writeSettings(settings map[string]interface{}) error {
	newData, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal settings: %w", err)
	}
	path := SettingsPath()
	// Чистый HOME (контейнер, новый проект): каталога ~/.claude ещё нет.
	// 0700 — домашний конфиг, как и сам settings.json (0600).
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return fmt.Errorf("failed to create .claude dir: %w", err)
	}
	if err := os.WriteFile(path, newData, 0600); err != nil {
		return fmt.Errorf("failed to write settings.json: %w", err)
	}
	return nil
}

// InstallHooks прописывает godpack-хуки в settings.json, предварительно
// убирая свои прошлые записи (идемпотентен).
func InstallHooks(godpackPath string, table []HookSpec) error {
	settings, err := readSettingsTolerant()
	if err != nil {
		return err
	}
	hooksMap, ok := settings["hooks"].(map[string]interface{})
	if !ok {
		hooksMap = make(map[string]interface{})
	}

	// For each hook type, remove existing own hooks and add new ones
	for hookType, newHooks := range HookSpecs(godpackPath, table) {
		var existingHooks []interface{}
		if existing, ok := hooksMap[hookType].([]interface{}); ok {
			existingHooks = removeOwnHooks(existing)
		}
		// Add godpack hooks to the beginning
		hooksMap[hookType] = append(newHooks, existingHooks...)
	}

	settings["hooks"] = hooksMap

	// (photo_album 2026-11-27): godpack-inbox из .mcp.json проектов
	// ждёт approval на каждом новом проекте (CONNECT_TIMEOUT на старте
	// сессии). Записываем в enabledMcpjsonServers пользовательского
	// settings.json один раз при install — существующие записи сохраняются.
	const inboxServer = "godpack-inbox"
	if list, ok := settings["enabledMcpjsonServers"].([]interface{}); ok {
		found := false
		for _, v := range list {
			if v == inboxServer {
				found = true
				break
			}
		}
		if !found {
			settings["enabledMcpjsonServers"] = append(list, inboxServer)
		}
	} else {
		settings["enabledMcpjsonServers"] = []interface{}{inboxServer}
	}
	return writeSettings(settings)
}

// UninstallHooks убирает godpack-хуки (и legacy tgtmux) из settings.json.
// Возвращает found=false, если секции hooks не было.
func UninstallHooks() (found bool, err error) {
	settings, err := readSettingsTolerant()
	if err != nil {
		return false, err
	}
	hooksMap, ok := settings["hooks"].(map[string]interface{})
	if !ok {
		return false, nil
	}

	// Remove own hooks from each hook type
	hookTypes := []string{"Stop", "Notification", "PermissionRequest", "PostToolUse", "PreToolUse", "UserPromptSubmit", "SessionStart"}
	for _, hookType := range hookTypes {
		if existing, ok := hooksMap[hookType].([]interface{}); ok {
			filtered := removeOwnHooks(existing)
			if len(filtered) == 0 {
				delete(hooksMap, hookType)
			} else {
				hooksMap[hookType] = filtered
			}
		}
	}

	settings["hooks"] = hooksMap
	return true, writeSettings(settings)
}

// HookInstalled — присутствует ли godpack-хук в settings.json (для doctor).
// missing=true — файла settings.json нет вовсе.
func HookInstalled() (installed, missing bool) {
	settings, err := readSettings()
	if err != nil {
		return false, true
	}
	hooksMap, ok := settings["hooks"].(map[string]interface{})
	if !ok {
		return false, false
	}
	for _, arr := range hooksMap {
		if entries, ok := arr.([]interface{}); ok {
			for _, e := range entries {
				if IsOwnHook(e) {
					return true, false
				}
			}
		}
	}
	return false, false
}
