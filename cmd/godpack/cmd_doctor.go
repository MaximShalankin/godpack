package main

// cmd_doctor.go: диагностика окружения, разбитая на
// отдельные проверки (было 144 строки в commands.go). Вывод 1:1.

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/MaximShalankin/godpack/internal/harness/claudecode"
	gharness "github.com/MaximShalankin/godpack/internal/harness/generic"
	"github.com/MaximShalankin/godpack/internal/platform"
	"github.com/MaximShalankin/godpack/internal/tmuxx"
)

func doctor() {
	fmt.Println("🩺 godpack doctor")
	fmt.Println("===============")
	fmt.Println()

	allGood := true

	if !checkBinary("tmux..............", tmuxx.Bin(), "brew install tmux (macOS) or apt install tmux (Linux)") {
		allGood = false
	}
	if !checkBinary("claude............", claudePath, "npm install -g @anthropic-ai/claude-code") {
		allGood = false
	}

	home, _ := os.UserHomeDir()

	// Check godpack is in PATH (for hooks)
	if !checkGodpackInPath(home) {
		allGood = false
	}

	// Check config (bot_token, chat_id, group_id)
	if !checkConfig() {
		allGood = false
	}

	// Check Claude hook
	if !checkClaudeHook() {
		allGood = false
	}

	//: одобрение MCP-сервера godpack-inbox (иначе CONNECT_TIMEOUT
	// на старте сессии нового проекта, а doctor молчал).
	checkMCPInboxApproval()

	// Check generic harness: только если профиль настроен.
	if !checkGenericHarness() {
		allGood = false
	}

	// Check service (Р2.7: единый источник правды — internal/platform)
	if !checkService() {
		allGood = false
	}

	// Check container sessions: только если есть
	// container-сессии — docker/siroty/missing. Host-only установка молчит.
	if !checkContainers() {
		allGood = false
	}

	//: egress-прокси (только в режиме container.egress=proxy).
	if !checkEgress() {
		allGood = false
	}

	//: режимы backend↔proxy, orphan/error/restart-needed.
	if !checkProxies() {
		allGood = false
	}

	// chess_sim C3: дрейф имени заметки проекта — TGTMUX.md без
	// GODPACK.md (startup-hook читает только GODPACK.md).
	if !checkLegacyProjectNote() {
		allGood = false
	}

	// v2: фичи cwd-проекта ↔ AGENTS.md. Строка информационная:
	// exit-код doctor не меняем (CI-гейт — `godpack scaffold check`).
	checkProjectFeatures()

	// Check OAuth token
	checkOAuthToken()

	fmt.Println()
	if allGood {
		fmt.Println("✅ All checks passed!")
	} else {
		fmt.Println("❌ Some issues found. Fix them and run 'godpack doctor' again.")
	}
}

// checkBinary — бинарник найден по пути, выявленному при старте.
func checkBinary(label, path, installHint string) bool {
	fmt.Print(label + " ")
	if path != "" {
		fmt.Printf("✅ %s\n", path)
		return true
	}
	fmt.Println("❌ not found")
	fmt.Println("   Install: " + installHint)
	return false
}

// checkGodpackInPath — бинарник лежит там, где его найдут хуки. Legacy
// ~/bin/tgtmux принимается на время миграции.
func checkGodpackInPath(home string) bool {
	fmt.Print("godpack in PATH.... ")
	paths := []string{
		filepath.Join(home, "bin", "godpack"),
		filepath.Join(home, "go", "bin", "godpack"),
		filepath.Join(home, "bin", "tgtmux"),
		filepath.Join(home, "go", "bin", "tgtmux"),
	}
	found := ""
	for _, p := range paths {
		if _, err := os.Stat(p); err == nil {
			found = p
			break
		}
	}
	if found != "" {
		fmt.Printf("✅ %s\n", found)
		return true
	}
	fmt.Println("❌ not found")
	fmt.Println("   Run: go install ./cmd/godpack (from godpack repo) or cp godpack ~/bin/")
	return false
}

// checkConfig — конфиг целиком: путь + bot_token + chat_id + group_id.
// Все подполя печатаются даже при ошибке предыдущего (как в исходнике).
func checkConfig() bool {
	fmt.Print("config............ ")
	config, err := loadConfig()
	if err != nil {
		fmt.Println("❌ not found")
		fmt.Println("   Run: godpack setup <bot_token>")
		return false
	}
	fmt.Printf("✅ %s\n", getConfigPath())
	ok := true

	// Check bot token
	fmt.Print("  bot_token....... ")
	if config.BotToken != "" {
		fmt.Println("✅ configured")
	} else {
		fmt.Println("❌ missing")
		ok = false
	}

	// Check chat ID
	fmt.Print("  chat_id......... ")
	if config.ChatID != 0 {
		fmt.Printf("✅ %d\n", config.ChatID)
	} else {
		fmt.Println("❌ missing")
		ok = false
	}

	// Check group ID (optional)
	fmt.Print("  group_id........ ")
	if config.GroupID != 0 {
		fmt.Printf("✅ %d\n", config.GroupID)
	} else {
		fmt.Println("⚠️  not set (optional, run: godpack setgroup)")
	}
	return ok
}

// checkClaudeHook — Stop-хук присутствует в ~/.claude/settings.json.
// Отсутствие/битый файл — предупреждение, не провал (как в исходнике).
func checkClaudeHook() bool {
	fmt.Print("claude hook....... ")
	settingsPath := claudecode.SettingsPath() // Р4.4
	if data, err := os.ReadFile(settingsPath); err == nil {
		var settings map[string]interface{}
		if json.Unmarshal(data, &settings) == nil {
			if hooks, ok := settings["hooks"].(map[string]interface{}); ok {
				if _, hasStop := hooks["Stop"]; hasStop {
					fmt.Println("✅ installed")
					return true
				}
				fmt.Println("❌ not installed")
				fmt.Println("   Run: godpack install")
				return false
			}
			fmt.Println("❌ not installed")
			fmt.Println("   Run: godpack install")
			return false
		}
		fmt.Println("⚠️  settings.json parse error")
		return true
	}
	fmt.Println("⚠️  ~/.claude/settings.json not found")
	return true
}

// checkMCPInboxApproval — godpack-inbox в enabledMcpjsonServers
// пользовательского settings.json. Отсутствие — предупреждение
// с actionable-подсказкой, не провал (MCP-фасад опционален).
func checkMCPInboxApproval() {
	fmt.Print("mcp-inbox approval.. ")
	data, err := os.ReadFile(claudecode.SettingsPath())
	if err != nil {
		fmt.Println("⚠️  settings.json не найден — godpack install после setup")
		return
	}
	var settings map[string]interface{}
	if json.Unmarshal(data, &settings) != nil {
		fmt.Println("⚠️  settings.json parse error")
		return
	}
	list, _ := settings["enabledMcpjsonServers"].([]interface{})
	for _, v := range list {
		if v == "godpack-inbox" {
			fmt.Println("✅ enabled")
			return
		}
	}
	fmt.Println("⚠️  godpack-inbox не одобрен — MCP-инструменты inbox будут недоступны в новых проектах")
	fmt.Println("   Run: godpack install")
}

// checkService — фоновый сервис listener'а.
func checkService() bool {
	fmt.Print("service........... ")
	svcStatus := platform.Current()
	switch {
	case svcStatus.Running:
		fmt.Printf("✅ running (%s)\n", svcStatus.Manager)
	case svcStatus.Installed:
		fmt.Println("⚠️  installed but not running")
		fmt.Printf("   Run: %s\n", svcStatus.StartHint)
	default:
		fmt.Println("❌ not installed")
		fmt.Printf("   Run: %s\n", svcStatus.InstallHint)
		return false
	}
	return true
}

// checkOAuthToken — OAuth для headless-режима (опционально).
func checkOAuthToken() {
	fmt.Print("oauth token....... ")
	config, _ := loadConfig()
	if config != nil && config.OAuthToken != "" {
		fmt.Println("✅ configured (in config)")
	} else if os.Getenv("CLAUDE_CODE_OAUTH_TOKEN") != "" {
		fmt.Println("✅ configured (from environment)")
	} else {
		fmt.Println("⚠️  not set (optional)")
	}
}

// checkGenericHarness — профиль harness.generic: bin находится, regex
// компилируется, Health проходит. Не настроен — тихо пропускаем:
// generic опционален.
func checkGenericHarness() bool {
	fmt.Print("generic harness... ")
	cfg, err := loadConfigQuiet()
	if err != nil {
		fmt.Println("⚠️  config unavailable")
		return true
	}
	if strings.TrimSpace(cfg.Harness.Generic.Bin) == "" {
		fmt.Println("— not configured")
		return true
	}
	profile, err := genericProfile(cfg)
	if err != nil {
		fmt.Println("❌ " + err.Error())
		return false
	}
	h := gharness.Harness{Profile: profile}
	if err := h.Health(); err != nil {
		fmt.Println("❌ " + err.Error())
		return false
	}
	fmt.Printf("✅ %s\n", h.Detect())
	return true
}

// checkLegacyProjectNote — дрейф имени заметки проекта (chess_sim C3):
// в корне проекта TGTMUX.md без GODPACK.md — startup-hook канона читает
// только GODPACK.md, старый файл молча игнорируется. Warning, не фатал.
func checkLegacyProjectNote() bool {
	wd, err := os.Getwd()
	if err != nil {
		return true
	}
	legacy := filepath.Join(wd, "TGTMUX.md")
	canon := filepath.Join(wd, "GODPACK.md")
	if fileExists(legacy) && !fileExists(canon) {
		fmt.Println("project-note...... ⚠️  TGTMUX.md без GODPACK.md: переименуй (канон читает GODPACK.md)")
		return false
	}
	return true
}
