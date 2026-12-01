package main

// cmd_table.go: таблица подкоманд CLI. main() только
// разбирает флаги/-c и диспетчеризует сюда; обработчики перенесены 1:1 из
// inline-веток switch в main.go. Крупные (setup/doctor/install*) остались
// на своих местах и разбираются отдельно (Р2.4б).

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// subcommand — одна команда CLI: обработчик получает os.Args[2:].
type subcommand struct {
	usage string
	fn    func(args []string)
}

// subcommands — реестр подкоманд (порядок не важен; help печатает printHelp).
var subcommands = map[string]subcommand{
	"run":            {usage: "[-c] — claude в tmux | start|stage|artifact|problem|finish|status|list — прогон сценария", fn: cmdRun},
	"setup":          {usage: "<bot_token> — первичная настройка", fn: cmdSetup},
	"migrate":        {usage: "[--dry-run] — перенос legacy godpack-состояния в godpack-пути", fn: cmdMigrate},
	"migrate-agents": {usage: "[--dry-run] — CLAUDE.md → AGENTS.md + указатель по реестру", fn: cmdMigrateAgents},
	"scaffold":       {usage: "check [--cwd DIR] [--json] — соответствие per-project фич и AGENTS.md", fn: cmdScaffold},
	"doctor":         {usage: "— диагностика окружения", fn: func([]string) { doctor() }},
	"config":         {usage: "[<key>] [<value>] — показать/задать настройки", fn: cmdConfig},
	"setgroup":       {usage: "— привязать Telegram-группу", fn: cmdSetgroup},
	"listen":         {usage: "— старт listener'а (Telegram-бот)", fn: runCmd(listen)},
	"hook-question":  {usage: "— внутренний: Question", fn: runCmd(handleQuestionHook)},
	"install":        {usage: "[--no-service] | --skills-only — установка хуков/скилла/сервиса или только скиллов (деплой)", fn: cmdInstall},
	"image":          {usage: "build [--tag T] [--claude-version V] [--dockerfile P] [--no-cache] — образ агента", fn: cmdImage},
	"uninstall":      {usage: "— удаление", fn: cmdUninstall},
	"console":        {usage: "[--feed-file=…] [--replay-speed=…] — консоль оператора", fn: cmdConsole},
	"ui":             {usage: "— открыть локальный web UI", fn: cmdUI},
	"start":          {usage: "[--docker] <name> <work-dir> <prompt> [harness] — новая сессия", fn: cmdStart},
	"instance":       {usage: "new|request|list|claims|release|finish|delete|reconcile|guard|wait [flags] — sub-harness control plane", fn: cmdInstance},
	"worktree":       {usage: "list|create|open|remove [flags] — git worktree без commit/push", fn: cmdWorktree},
	"session":        {usage: "wait <name> --until <state> [--timeout D] — блокирующее ожидание состояния сессии", fn: cmdSession},
	"inbox":          {usage: "send --to PROJECT --title TEXT [flags] — сгенерировать interproj-сообщение", fn: cmdInbox},
	"outbox":         {usage: "status [--json] — очередь исходящих Telegram-сообщений", fn: cmdOutbox},
	"hook-commit":    {usage: "— внутренний: instance commit gate", fn: cmdHookCommit},
	"hook-merge":     {usage: "— внутренний: запрет merge inst/* в mother", fn: cmdHookMerge},
	"tickets":        {usage: "migrate [--apply] [--project=X] — миграция легаси-статусов", fn: cmdTickets},
	"pins":           {usage: "list|schema|watch|call|emit|ops [flags] — локальный API пинов", fn: cmdPins},
	"proxy":          {usage: "list|status|start|stop|logs [flags] — локальные API-шлюзы", fn: cmdProxy},
	"platform":       {usage: "ensure-job|stop-job|job-status|ensure-proxy-jobs|check-proxy-jobs [flags] — launchd-хирургия сервисов", fn: cmdPlatform},
	"tokens":         {usage: "today|7d|30d|all [--json] | backfill [--dry-run] — учёт токенов", fn: cmdTokens},
	"access":         {usage: "show [--json] — политика доступа", fn: cmdAccess},
	"schema":         {usage: "check — валидация схемы event log/usage JSONL", fn: cmdSchema},
	"mcp-inbox":      {usage: "— MCP-сервер inbox-фасада на stdio", fn: cmdMCPInbox},
	"features":       {usage: "— включённые фичи проекта", fn: cmdFeatures},
	"addons":         {usage: "install <git-url> [--name ID] | remove <id> | list | services install|remove <id> [--bin PATH] [--system] — аддоны", fn: cmdAddons},
}

func init() {
	// Р4.1: hook-команды CLI — из единой hookTable (hooks.go): событие,
	// прописываемое в settings.json, и CLI-диспетчер не могут разъехаться.
	// Pre/PostToolUse делят одну команду hook-output — дедуп по CLI.
	seen := map[string]bool{}
	for _, h := range hookTable {
		if seen[h.CLI] {
			continue
		}
		seen[h.CLI] = true
		subcommands[h.CLI] = subcommand{usage: "— внутренний: hook-событие " + h.Event, fn: runCmd(h.Handler)}
	}
	//: все hook-* команды глушат диагностику загрузки конфига —
	// stderr хука виден владельцу рядом с deny-причиной. mcp-inbox —
	// тоже (persons 2026-11-27: его stderr попадает в ленту MCP-хоста).
	for name, cmd := range subcommands {
		if !strings.HasPrefix(name, "hook") && name != "mcp-inbox" {
			continue
		}
		inner := cmd.fn
		subcommands[name] = subcommand{usage: cmd.usage, fn: func(args []string) {
			configLogw = io.Discard
			inner(args)
		}}
	}
}

// runCmd оборачивает error-обработчик в команду CLI: ошибка → stderr + exit 1.
func runCmd(fn func() error) func([]string) {
	return func([]string) {
		if err := fn(); err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
	}
}

func cmdRun(args []string) {
	//: `godpack run <sub>` — управление прогонами сценариев;
	// legacy `godpack run [-c] [--session <name>]` (claude внутри
	// tmux-сессии) сохранён. Флаги — в любом месте (F5).
	// chess_sim C1: --help должен печатать usage, а не проваливаться в
	// raw-спавн claude с флагом.
	for _, a := range args {
		if a == "--help" || a == "-h" || a == "help" {
			fmt.Println("Usage: godpack run [-c] [--session NAME] — claude в tmux")
			fmt.Println(" godpack run start|stage|artifact|problem|finish|status|list|gate|ask|resume|validate|check-ledger|install — прогоны сценариев")
			return
		}
	}
	if len(args) > 0 && args[0] != "-c" && !strings.HasPrefix(args[0], "-") && runSubcommands[args[0]] {
		cmdRunCtl(args)
		return
	}
	continueSession := false
	sessionName := ""
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case a == "-c":
			continueSession = true
		case a == "--session" && i+1 < len(args):
			sessionName = args[i+1]
			i++
		case strings.HasPrefix(a, "--session="):
			sessionName = strings.TrimPrefix(a, "--session=")
		}
	}
	if err := runClaudeRaw(continueSession, sessionName); err != nil {
		fmt.Fprintf(os.Stderr, "godpack run: %v\n", err)
		os.Exit(1)
	}
}

func cmdSetup(args []string) {
	if len(args) < 1 {
		fmt.Println("Usage: godpack setup <bot_token>")
		os.Exit(1)
	}
	if err := setup(args[0]); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
}

func cmdSetgroup([]string) {
	config, err := loadConfig()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	if err := setGroup(config); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
}

func cmdInstall(args []string) {
	noService := false
	skillsOnly := false
	for _, a := range args {
		switch a {
		case "--no-service":
			noService = true
		case "--skills-only":
			skillsOnly = true
		}
	}
	if skillsOnly {
		if err := runInstallSkillsOnly(); err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
		return
	}
	if err := runInstall(noService); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
}

func cmdUninstall([]string) {
	if err := uninstallHook(); err != nil {
		fmt.Fprintf(os.Stderr, "Warning: Could not uninstall hooks: %v\n", err)
	}
	uninstallSkill()
	fmt.Println("✅ godpack uninstalled")
}

// cmdConfig — показать/задать настройки (projects-dir, oauth-token, bot-token).
func cmdConfig(args []string) {
	config, err := loadConfig()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	if len(args) < 1 {
		// Show current config
		fmt.Printf("projects_dir: %s\n", getProjectsDir(config))
		if config.OAuthToken != "" {
			fmt.Println("oauth_token: configured")
		} else {
			fmt.Println("oauth_token: not set")
		}
		fmt.Println("\nUsage: godpack config <key> <value>")
		fmt.Println("  godpack config projects-dir ~/Projects")
		fmt.Println("  godpack config oauth-token <token>")
		os.Exit(0)
	}
	key := args[0]
	if len(args) < 2 {
		// Show specific key
		switch key {
		case "projects-dir":
			fmt.Println(getProjectsDir(config))
		case "oauth-token":
			if config.OAuthToken != "" {
				fmt.Println("configured")
			} else {
				fmt.Println("not set")
			}
		case "bot-token":
			if config.BotToken != "" {
				fmt.Println("configured")
			} else {
				fmt.Println("not set")
			}
		case "observer-chat":
			if config.ObserverChatID != 0 {
				fmt.Println(config.ObserverChatID)
			} else {
				fmt.Println("not set")
			}
		default:
			fmt.Fprintf(os.Stderr, "Unknown config key: %s\n", key)
			os.Exit(1)
		}
		os.Exit(0)
	}
	value := args[1]
	switch key {
	case "projects-dir":
		config.ProjectsDir = value
		if err := saveConfig(config); err != nil {
			fmt.Fprintf(os.Stderr, "Error saving config: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("✅ projects_dir set to: %s\n", getProjectsDir(config))
	case "oauth-token":
		config.OAuthToken = value
		if err := saveConfig(config); err != nil {
			fmt.Fprintf(os.Stderr, "Error saving config: %v\n", err)
			os.Exit(1)
		}
		fmt.Println("✅ OAuth token saved")
	case "bot-token":
		config.BotToken = value
		if err := saveConfig(config); err != nil {
			fmt.Fprintf(os.Stderr, "Error saving config: %v\n", err)
			os.Exit(1)
		}
		fmt.Println("✅ Bot token saved")
	case "observer-chat":
		id, err := setObserverChat(config, value)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
		if id == 0 {
			fmt.Println("✅ observer chat disabled")
		} else {
			fmt.Printf("✅ observer_chat_id: %d\n", id)
		}
	default:
		fmt.Fprintf(os.Stderr, "Unknown config key: %s\n", key)
		os.Exit(1)
	}
}

// setObserverChat —: чат наблюдателя ("0"/"off" — отключить).
// : отказ, если id совпадает с ChatID/GroupID — observer-гейт
// входящих стоит раньше owner-гейта, пересечение глушит владельца.
// При отказе конфиг не пишется.
func setObserverChat(config *Config, value string) (int64, error) {
	if value == "off" {
		value = "0"
	}
	id, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("observer-chat ожидает числовой chat_id (или off): %v", err)
	}
	if config.ObserverChatConflict(id) {
		return 0, fmt.Errorf("observer-chat не может совпадать с chat_id (%d) или group_id (%d) — observer-контур глушил бы владельца",
			config.ChatID, config.GroupID)
	}
	config.ObserverChatID = id
	if err := saveConfig(config); err != nil {
		return 0, fmt.Errorf("saving config: %v", err)
	}
	return id, nil
}

// cmdConsole — console [--feed-file=<path>] [--replay-speed=<x>] — терминальная
// консоль оператора (F5; replay — F8).
func cmdConsole(args []string) {
	feedFile := ""
	replaySpeed := 1.0
	for _, a := range args {
		if strings.HasPrefix(a, "--feed-file=") {
			feedFile = strings.TrimPrefix(a, "--feed-file=")
		}
		if strings.HasPrefix(a, "--replay-speed=") {
			v, err := strconv.ParseFloat(strings.TrimPrefix(a, "--replay-speed="), 64)
			if err != nil || v <= 0 {
				fmt.Fprintf(os.Stderr, "console: invalid --replay-speed=%q\n",
					strings.TrimPrefix(a, "--replay-speed="))
				os.Exit(1)
			}
			replaySpeed = v
		}
	}
	runConsole(feedFile, replaySpeed)
}

// cmdUI — локальный web UI: сервер живёт в listener'е, команда
// только проверяет, что он жив, печатает URL и открывает браузер.
func cmdUI([]string) {
	cfg, err := loadConfig()
	if err != nil {
		fmt.Fprintf(os.Stderr, "ui: %v\n", err)
		os.Exit(1)
	}
	if cfg == nil || !cfg.UI.Enabled {
		fmt.Fprintln(os.Stderr, `ui выключен: добавь "ui": {"enabled": true} в ~/.godpack.json и перезапусти listener`)
		os.Exit(1)
	}
	port := uiPort(cfg)
	if port == 0 {
		//: изолированный контур, discovery-файла нет.
		fmt.Fprintln(os.Stderr, "ui: порт listener'а неизвестен — listener запущен?")
		os.Exit(1)
	}
	url := fmt.Sprintf("http://127.0.0.1:%d/", port)
	// Не открываем мёртвую страницу, если listener не запущен/старый.
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Get(url)
	if err != nil {
		fmt.Fprintf(os.Stderr, "ui: listener не отвечает на %s: %v\n", url, err)
		os.Exit(1)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		fmt.Fprintf(os.Stderr, "ui: listener ответил %d на %s (перезапусти listener?)\n", resp.StatusCode, url)
		os.Exit(1)
	}
	//: токен передаём во фрагменте (#token=…) — на сервер не
	// уходит, app.js кладёт его в localStorage и вычищает из адресной
	// строки. Без токена UI покажет форму логина.
	if tok := readUIAPIToken(); tok != "" {
		url += "#token=" + tok
	}
	fmt.Println(url)
	openBrowser(url)
}

// browserOpener — шов для тестов (E8).
var browserOpener = func(url string) {
	switch runtime.GOOS {
	case "darwin":
		_ = exec.Command("open", url).Run()
	case "linux":
		// xdg-open (в т.ч. wslu в WSL2); без него URL уже напечатан выше.
		if _, err := exec.LookPath("xdg-open"); err == nil {
			_ = exec.Command("xdg-open", url).Run()
		}
	}
}

// openBrowser — открыть URL в браузере ОС; no-op, если платформа/тулза
// недоступны (URL всегда печатается в stdout).
func openBrowser(url string) {
	if browserOpener != nil {
		browserOpener(url)
	}
}

// cmdStart — start <name> <work-dir> <prompt> [harness]: топик в Telegram +
// сессия с промптом (detached). harness: пусто/claudecode — tmux+Claude;
// opencode — server-режим (8б).
func cmdStart(args []string) {
	docker, rest := parseStartArgs(args)
	if len(rest) < 3 {
		fmt.Fprintf(os.Stderr, "Usage: godpack start [--docker] <session-name> <work-dir> <prompt> [harness]\n")
		os.Exit(1)
	}
	harnessName := ""
	if len(rest) > 3 {
		harnessName = rest[3]
	}
	if docker && harnessName == "opencode" {
		fmt.Fprintln(os.Stderr, "Error: opencode в контейнере не поддерживается (P3: claudecode/generic)")
		os.Exit(1)
	}
	if docker {
		// Docker недоступен → ошибка ДО создания топика/сессии.
		if err := preconfigureContainerSession(rest[0]); err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
	}
	if err := startDetachedHarness(rest[0], rest[1], rest[2], harnessName); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
}
