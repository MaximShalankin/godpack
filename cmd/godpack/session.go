package main

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/MaximShalankin/godpack/internal/tmuxx"
)

// ensureTelegramOut creates the telegram_out/ directory in workDir if it doesn't exist.
// Claude can save files there to have them automatically sent to the Telegram topic.
func ensureTelegramOut(workDir string) {
	outDir := filepath.Join(workDir, "telegram_out")
	if _, err := os.Stat(outDir); os.IsNotExist(err) {
		os.MkdirAll(outDir, 0755)
	}
}

// ensureInboxDir creates the inbox/ directory (inter-project
// protocol) with its archive/ subfolder. Other projects drop request files
// here; writes are validated by the godpack hook.
func ensureInboxDir(workDir string) {
	inboxDir := filepath.Join(workDir, "inbox", "archive")
	if _, err := os.Stat(inboxDir); os.IsNotExist(err) {
		os.MkdirAll(inboxDir, 0755)
	}
}

// ensureAgentsMd scaffolds the instruction files of a new project
// (порция 1): AGENTS.md as the single source of project
// instructions plus a one-line CLAUDE.md pointer (@AGENTS.md) so every
// harness — Claude old and new, codex, opencode — loads the same text.
// Rules:
// - no AGENTS.md and no CLAUDE.md (fresh project) → write the full
// AGENTS.md template + the CLAUDE.md stub;
// - CLAUDE.md exists, no AGENTS.md (legacy project) → touch nothing:
// writing a bare template next to the project's real conventions
// would fork the instructions (registry migration is a separate
// command, порция 2);
// - AGENTS.md exists (already migrated) → only add the missing
// CLAUDE.md stub.
//
// Existing files are never modified (invariant).
func ensureAgentsMd(workDir string) {
	agentsMdPath := filepath.Join(workDir, "AGENTS.md")
	claudeMdPath := filepath.Join(workDir, "CLAUDE.md")
	_, agentsErr := os.Stat(agentsMdPath)
	_, claudeErr := os.Stat(claudeMdPath)
	if os.IsNotExist(agentsErr) && claudeErr == nil {
		return // legacy project with a real CLAUDE.md — migration is not here
	}
	if os.IsNotExist(agentsErr) {
		os.WriteFile(agentsMdPath, []byte(agentsMdTemplate()), 0644)
	}
	if os.IsNotExist(claudeErr) {
		os.WriteFile(claudeMdPath, []byte(claudeMdStub), 0644)
	}
}

// ensureRegistryMd creates a stub GODPACK.md in workDir if neither the new
// name nor the legacy TGTMUX.md exists. Existing notes are never modified.
func ensureRegistryMd(workDir string) {
	ensureRegistryMdReason(workDir, "")
}

// ensureRegistryMdReason is ensureRegistryMd with an optional creation
// reason: the first line is placed into «Что:» so a new project
// does not start with an empty purpose note.
func ensureRegistryMdReason(workDir, reason string) {
	for _, name := range []string{"GODPACK.md", "TGTMUX.md"} {
		if _, err := os.Stat(filepath.Join(workDir, name)); err == nil {
			return // Already exists (new or legacy), don't touch
		}
	}
	content := tmplProject("godpack-md-stub.md", workDir)
	content = strings.ReplaceAll(content, "YYYY-MM-DD", time.Now().Format("2006-01-02"))
	if r := shortReason(reason); r != "" {
		content = strings.Replace(content,
			"<один абзац — что это за проект, зачем он нужен и из чего состоит>",
			r, 1)
	}
	os.WriteFile(filepath.Join(workDir, "GODPACK.md"), []byte(content), 0644)
}

// shortReason turns an arbitrary start prompt into a one-line GODPACK.md
// purpose: first non-empty line, at most 300 runes.
func shortReason(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		s = strings.TrimSpace(s[:i])
	}
	if s == "" {
		return ""
	}
	r := []rune(s)
	if len(r) > 300 {
		return string(r[:300]) + "…"
	}
	return s
}

// vaultDirs / vaultFiles — скелет vault: папки и стабы-файлы.
// Каноническая форма — в templates/vault/; существующие файлы не трогаются.
var vaultDirs = []string{
	"vault/00_System",
	"vault/10_Notes",
	"vault/50_Results",  //: шаблон v2 объявляет result
	"vault/60_Insights", //: шаблон v2 объявляет insight
	"vault/90_Archive",
}

var vaultFiles = []struct{ src, dst string }{
	{"vault/README.md", "vault/00_System/README.md"},
	{"vault/STATE.md", "vault/00_System/STATE.md"},
	{"vault/vault_schema.json", "vault/00_System/vault_schema.json"},
}

// ensureVaultSkeleton creates the project memory skeleton:
// folders + README/STATE/vault_schema.json stubs. The schema doubles as the
// switch for the write gate — a project without vault_schema.json is never
// validated, so existing vaults (23 of them, pre-051) are not disturbed.
func ensureVaultSkeleton(workDir string) {
	for _, d := range vaultDirs {
		dir := filepath.Join(workDir, d)
		if _, err := os.Stat(dir); os.IsNotExist(err) {
			os.MkdirAll(dir, 0755)
		}
	}
	for _, f := range vaultFiles {
		p := filepath.Join(workDir, f.dst)
		if _, err := os.Stat(p); err == nil {
			continue // Already exists, don't touch
		}
		//: если vault уже живёт по своей конвенции (есть заметки),
		// шаблонная схема не создаётся — иначе гейт включает чужие правила
		// (реальный проект 2026-10-19: 138 заметок {date}-{HHMM}-... и чужая v1,
		// после которого каждый Write блокировался). Гейт остаётся выключен.
		if f.src == "vault/vault_schema.json" && vaultHasNotes(workDir) {
			log.Printf("[godpack] vault %s already has notes; generic vault_schema.json not scaffolded (gate stays off — add the project schema explicitly)", workDir)
			continue
		}
		content := tmplProject(f.src, workDir)
		if f.src == "vault/STATE.md" {
			//: STATE сразу с реальной датой — гейты проектов
			// (G4) принимают только цифры, а не литерал YYYY-MM-DD.
			content = strings.ReplaceAll(content, "YYYY-MM-DD", time.Now().Format("2006-01-02"))
		}
		os.WriteFile(p, []byte(content), 0644)
	}
}

// vaultHasNotes reports whether vault/ already contains notes (markdown
// outside the system/archive dirs and generated indexes). Such a project has
// its own naming convention; scaffolding a generic schema onto it would
// activate godpack's gate with foreign rules.
func vaultHasNotes(workDir string) bool {
	root := filepath.Join(workDir, "vault")
	found := false
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || found {
			return nil
		}
		rel, rerr := filepath.Rel(root, p)
		if rerr != nil {
			return nil
		}
		if d.IsDir() {
			switch filepath.ToSlash(rel) {
			case "00_System", "90_Archive", ".index", ".kg":
				return fs.SkipDir
			}
			return nil
		}
		if strings.EqualFold(filepath.Ext(p), ".md") {
			found = true
			return fs.SkipAll
		}
		return nil
	})
	return found
}

// ensureTicketsDir creates tickets/ with the convention readme:
// the development-log convention is already de-facto standard (68/85).
func ensureTicketsDir(workDir string) {
	dir := filepath.Join(workDir, "tickets")
	if _, err := os.Stat(dir); os.IsNotExist(err) {
		os.MkdirAll(dir, 0755)
	}
	p := filepath.Join(dir, "readme.md")
	if _, err := os.Stat(p); err == nil {
		return // Already exists, don't touch
	}
	os.WriteFile(p, []byte(tmpl("tickets-readme.md")), 0644)
}

// ensurePapercuts creates the PAPERCUTS.md stub; the rule in
// CLAUDE.md points at it, format lives inside the file.
func ensurePapercuts(workDir string) {
	p := filepath.Join(workDir, "PAPERCUTS.md")
	if _, err := os.Stat(p); err == nil {
		return // Already exists, don't touch
	}
	os.WriteFile(p, []byte(tmpl("papercuts-stub.md")), 0644)
}

// ensureGitignore writes the starter .gitignore: derived vault
// indexes, Telegram output and godpack runtime state must never be committed.
// Existing files are never modified.
// ensureGitignore — .gitignore проекта по шаблону. Существующий файл не
// перезаписываем, но ДОПОЛНЯЕМ недостающими строками шаблона: файл мог
// создать кто-то другой (напр. vault-core init пишет свой набор) — иначе
// godpack-записи (telegram_out/, .DS_Store) терялись (находка
// контейнерной приёмки фиксов, класс машинно-зависимых тестов).
func ensureGitignore(workDir string) {
	p := filepath.Join(workDir, ".gitignore")
	want := tmpl("gitignore")
	existing, err := os.ReadFile(p)
	if err != nil {
		os.WriteFile(p, []byte(want), 0644)
		return
	}
	have := map[string]bool{}
	for _, ln := range strings.Split(string(existing), "\n") {
		have[strings.TrimSpace(ln)] = true
	}
	var add []string
	for _, ln := range strings.Split(strings.TrimRight(want, "\n"), "\n") {
		if t := strings.TrimSpace(ln); t != "" && !have[t] {
			add = append(add, ln)
		}
	}
	if len(add) == 0 {
		return
	}
	out := strings.TrimRight(string(existing), "\n") + "\n\n# godpack scaffold (merge)\n" + strings.Join(add, "\n") + "\n"
	os.WriteFile(p, []byte(out), 0644)
}

func argsContainPath(args []any, path string) bool {
	if path == "" {
		return false
	}
	for _, a := range args {
		if s, ok := a.(string); ok && strings.Contains(s, path) {
			return true
		}
	}
	return false
}

// ensureMCPWrapperConfig replaces an absolute-path vault MCP server with the
// project-scoped ~/bin/vault-mcp wrapper. The wrapper resolves
// $CLAUDE_PROJECT_DIR, so mother and child worktrees each use their own
// project root. Other MCP servers and extra keys are preserved.
func ensureMCPWrapperConfig(workDir string) {
	p := filepath.Join(workDir, ".mcp.json")
	data, err := os.ReadFile(p)
	if err != nil {
		return
	}
	var root map[string]any
	if err := json.Unmarshal(data, &root); err != nil {
		return
	}
	servers, ok := root["mcpServers"].(map[string]any)
	if !ok {
		return
	}
	vaultServer, ok := servers["vault"].(map[string]any)
	if !ok {
		return
	}
	cmd, _ := vaultServer["command"].(string)
	args, _ := vaultServer["args"].([]any)
	_, hasCwd := vaultServer["cwd"]
	// Only rewrite configurations that still point at this project by an
	// absolute path (the instance preflight hazard). A project that
	// deliberately points its vault MCP elsewhere is left alone.
	hazard := hasCwd || strings.Contains(cmd, workDir) || argsContainPath(args, workDir)
	if !hazard {
		return
	}
	wrapper, ok := ensureVaultMCPWrapper()
	if !ok {
		return
	}
	vaultServer["command"] = wrapper
	vaultServer["args"] = []any{}
	delete(vaultServer, "cwd")
	out, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return
	}
	if err := os.WriteFile(p, append(out, '\n'), 0644); err != nil {
		log.Printf("[godpack] scaffold: normalize %s: %v", p, err)
	}
}

// ensureMCPInboxConfig — upsert MCP-сервера godpack-inbox в .mcp.json
// : фасад inbox-протокола доступен агенту проекта. Запись
// аддитивная: чужие серверы (vault и пр.) сохраняются; битый JSON не
// трогаем. Команда — `godpack mcp-inbox` из PATH (деплой в ~/bin).
func ensureMCPInboxConfig(workDir string) {
	p := filepath.Join(workDir, ".mcp.json")
	root := map[string]any{}
	if data, err := os.ReadFile(p); err == nil {
		if err := json.Unmarshal(data, &root); err != nil {
			return
		}
	}
	servers, _ := root["mcpServers"].(map[string]any)
	if servers == nil {
		servers = map[string]any{}
	}
	want := map[string]any{"command": "godpack", "args": []any{"mcp-inbox"}}
	if cur, ok := servers["godpack-inbox"]; ok {
		cj, _ := json.Marshal(cur)
		wj, _ := json.Marshal(want)
		if string(cj) == string(wj) {
			return // уже на месте
		}
	}
	servers["godpack-inbox"] = want
	root["mcpServers"] = servers
	out, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return
	}
	if err := os.WriteFile(p, append(out, '\n'), 0644); err != nil {
		log.Printf("[godpack] scaffold: mcpinbox config %s: %v", p, err)
	}
}

// ensureVaultMCPWrapper creates ~/bin/vault-mcp once. The wrapper is stable
// across projects and calls vault-core with the project root supplied by
// Claude Code, so it never embeds a mother path.
func ensureVaultMCPWrapper() (string, bool) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return "", false
	}
	dir := filepath.Join(home, "bin")
	path := filepath.Join(dir, "vault-mcp")
	if fi, err := os.Stat(path); err == nil && !fi.IsDir() {
		return path, true
	}
	core := strings.TrimSpace(vaultCoreBin())
	if core == "" {
		return "", false
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		return "", false
	}
	script := "#!/bin/sh\n" +
		"# generated by godpack scaffold\n" +
		"ROOT=\"${CLAUDE_PROJECT_DIR:-$PWD}\"\n" +
		"exec " + tmuxx.ShellQuote(core) + " mcp --project \"$ROOT\"\n"
	if err := os.WriteFile(path, []byte(script), 0755); err != nil {
		log.Printf("[godpack] scaffold: write %s: %v", path, err)
		return "", false
	}
	return path, true
}

// ensureGitRepo initializes a git repository with one scaffold commit for a
// new project. It is deliberately conservative: no-op for
// existing repos, nested repos, non-empty directories and missing git.
func ensureGitRepo(workDir string) {
	if _, err := os.Stat(filepath.Join(workDir, ".git")); err == nil {
		return
	}
	if _, err := exec.LookPath("git"); err != nil {
		log.Printf("[godpack] scaffold: git not found; %s left without a repository", workDir)
		return
	}
	if top, err := gitOutput(workDir, "rev-parse", "--show-toplevel"); err == nil && strings.TrimSpace(top) != "" {
		return // already inside a repository (parent or worktree)
	}
	if _, err := gitOutput(workDir, "init", "-b", "main"); err != nil {
		if _, err2 := gitOutput(workDir, "init"); err2 != nil {
			log.Printf("[godpack] scaffold: git init %s: %v", workDir, err)
			return
		}
		_, _ = gitOutput(workDir, "symbolic-ref", "HEAD", "refs/heads/main")
	}
	if _, err := gitOutput(workDir, "add", "-A"); err != nil {
		log.Printf("[godpack] scaffold: git add %s: %v", workDir, err)
		return
	}
	if _, err := gitOutput(workDir,
		"-c", "user.name=godpack",
		"-c", "user.email=godpack@localhost",
		"-c", "commit.gpgsign=false",
		"commit", "-m", "chore: initial godpack scaffold"); err != nil {
		log.Printf("[godpack] scaffold: git commit %s: %v", workDir, err)
		return
	}
	log.Printf("[godpack] scaffold: initialized git repository in %s", workDir)
}

// dirHasContent reports whether dir contains anything except .DS_Store.
// Missing directories count as empty. Used to avoid git-init on projects the
// user has already populated by hand.
func dirHasContent(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if e.Name() != ".DS_Store" {
			return true
		}
	}
	return false
}

// ensureProjectScaffold creates the full skeleton every registered project is
// expected to have: telegram_out/, inbox/, vault/,
// tickets/, .gitignore, AGENTS.md with a CLAUDE.md pointer,
// GODPACK.md and PAPERCUTS.md stubs. Single
// entry point on purpose: every callsite that starts or restarts a
// project session must call exactly this, so the artifact set can't drift
// apart across callsites again.
func ensureProjectScaffold(workDir string) {
	ensureProjectScaffoldReason(workDir, "")
}

func ensureProjectScaffoldReason(workDir, reason string) {
	// $HOME and / are not projects: a CLAUDE.md, .mcp.json or vault/ written
	// there leaks into every Claude session started below (: a session
	// rooted at $HOME scaffolded the whole home directory and pointed the
	// vault MCP at the user's home). Sessions may still live there — they
	// just don't get a skeleton.
	if isProjectRootExcluded(workDir) {
		log.Printf("[godpack] skip project scaffold for %s (home/root is not a project)", workDir)
		return
	}
	// Capture emptiness before writing the skeleton: only a brand-new project
	// gets a git repository and the first commit.
	emptyBefore := !dirHasContent(workDir)
	// workDir itself may not exist yet (automationSpawn passes a configured
	// workdir straight to tmux) — the stubs below can't be written otherwise.
	os.MkdirAll(workDir, 0755)
	ensureTelegramOut(workDir)
	ensureInboxDir(workDir)
	ensureVaultSkeleton(workDir)
	ensureTicketsDir(workDir)
	ensureAgentsMd(workDir)
	ensureRegistryMdReason(workDir, reason)
	ensurePapercuts(workDir)
	// (фаза C): если ядро памяти установлено — досоздать rag-конфиг
	// и .mcp.json (идемпотентно; без пакета тихо ничего не делает)
	ensureVaultCore(workDir)
	//: MCP-фасад inbox — upsert сервера godpack-inbox (аддитивно,
	// идемпотентно; .mcp.json может ещё не существовать — создадим).
	ensureMCPInboxConfig(workDir)
	//: заменить absolute mother paths в .mcp.json на обёртку,
	// иначе instance preflight блокирует создание child.
	ensureMCPWrapperConfig(workDir)
	// D-5: .gitignore дополняем всегда — файл мог создать
	// vault-core init у существующего проекта, а ensureGitignore
	// идемпотентен и чужое содержимое сохраняет. ensureGitRepo — только
	// новый проект.
	ensureGitignore(workDir)
	if emptyBefore {
		ensureGitRepo(workDir)
	}
}

// isProjectRootExcluded reports whether workDir is a directory that must not
// receive project scaffolding: the user's home directory or the filesystem
// root. Scaffolding those leaks project files (CLAUDE.md, .mcp.json, vault)
// into unrelated sessions.
func isProjectRootExcluded(workDir string) bool {
	dir, err := filepath.Abs(workDir)
	if err != nil {
		return false
	}
	dir = filepath.Clean(dir)
	if dir == string(filepath.Separator) {
		return true
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return false
	}
	homeAbs, err := filepath.Abs(home)
	if err != nil {
		return false
	}
	return dir == filepath.Clean(homeAbs)
}

// startSession creates/attaches to a tmux session with Telegram topic
func startSession(continueSession bool) error {
	// Get current directory name as session name
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	name := filepath.Base(cwd)
	tmuxName := sessionName(name)

	// Load config to check/create topic (Р3.1б: store-снапшот; в CLI-контексте
	// currentConfig сам читает диск разово).
	config := currentConfig()
	if config == nil {
		// No config, just run claude directly
		return runClaudeRaw(continueSession, "")
	}

	// Create topic if it doesn't exist and we have a group configured
	if config.GroupID != 0 {
		if _, _, found := findSession(config, name, cwd); !found {
			topicID, err := createForumTopic(config, name)
			if err == nil {
				config.Sessions[name] = &SessionInfo{
					TopicID: topicID,
					Path:    cwd,
				}
				saveConfig(config)
				fmt.Printf("📱 Created Telegram topic: %s\n", name)
			}
		}
		// Ensure the project skeleton exists
		ensureProjectScaffold(cwd)
	}

	// Check if tmux session exists
	if tmuxSessionExists(tmuxName) {
		// Check if we're already inside tmux
		if os.Getenv("TMUX") != "" {
			// Inside tmux: switch to the session
			cmd := exec.Command(tmuxx.Bin(), "switch-client", "-t", tmuxName)
			cmd.Stdin = os.Stdin
			cmd.Stdout = os.Stdout
			cmd.Stderr = os.Stderr
			return cmd.Run()
		}
		// Outside tmux: attach to existing session
		cmd := exec.Command(tmuxx.Bin(), "attach-session", "-t", tmuxName)
		cmd.Stdin = os.Stdin
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		return cmd.Run()
	}

	// Create new tmux session and attach (container-сессия — через
	// единый helper, review P1.3, блокер 1).
	if err := startClaudePane(config, name, cwd, tmuxName, continueSession); err != nil {
		return err
	}

	// Check if we're already inside tmux
	if os.Getenv("TMUX") != "" {
		cmd := exec.Command(tmuxx.Bin(), "switch-client", "-t", tmuxName)
		cmd.Stdin = os.Stdin
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		return cmd.Run()
	}
	cmd := exec.Command(tmuxx.Bin(), "attach-session", "-t", tmuxName)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

// startDetached creates a Telegram topic, tmux session with Claude, and sends a prompt (no attach)
func startDetached(name string, workDir string, prompt string) error {
	return startDetachedHarness(name, workDir, prompt, "")
}

// startDetachedHarness — startDetached с выбором harness'а
// (порция 8б): "opencode" — server-режим без tmux-pane.
func startDetachedHarness(name string, workDir string, prompt string, harnessName string) error {
	workDir = expandPath(workDir)
	// порция 2: канон-окружение в первом промпте спавна —
	// общий для всех harness-веток ниже (claude inline / opencode /
	// generic получают один и тот же prompt).
	prompt = withSessionPreamble(prompt)
	config := currentConfig() // Р3.1б: снапшот из store
	// Гвард ДО generic/opencode-веток (review P1.3): container+иной
	// harness не должен молча запуститься host-процессом.
	if config != nil {
		if err := containerHarnessErrorFor(config.Sessions[name], harnessName); err != nil {
			return err
		}
	}
	if harnessName == "opencode" {
		return startDetachedOpenCode(name, workDir, prompt)
	}
	if harnessName == "generic" {
		return startDetachedGeneric(name, workDir, prompt, "")
	}
	if config == nil {
		return fmt.Errorf("failed to load config")
	}

	if config.Sessions == nil {
		config.Sessions = make(map[string]*SessionInfo)
	}

	//: reuse the existing topic for this name — repeated starts
	// (daily automations, godpack start over an existing name) must not flood
	// the group with fresh topics.
	topicID, err := ensureTopicForSession(config, name)
	if err != nil {
		return fmt.Errorf("failed to create topic: %w", err)
	}

	tmuxName := sessionName(name)

	// P2 preflight ДО kill: при мёртвом прокси живая панель не должна
	// погибнуть. startClaudePane ниже — страховка для путей без kill.
	if harnessName != "opencode" && harnessName != "generic" {
		if err := proxyEnsureSession(config, name); err != nil {
			return fmt.Errorf("backend proxy: %w", err)
		}
	}

	// Kill existing tmux session if any. kill-and-wait (п.6):
	// recreating right after kill-session races the dying old claude, which may
	// still be flushing ~/.claude.json while the new instance starts (EPERM).
	if tmuxSessionExists(tmuxName) {
		if err := killTmuxSessionAndWait(tmuxName, 30*time.Second); err != nil {
			log.Printf("[godpack] WARNING: killTmuxSessionAndWait(%s): %v (continuing)", tmuxName, err)
		}
		//: процесс в контейнере переживает death exec-клиента.
		stopContainerForTmux(tmuxName, config)
	}

	// Save session info BEFORE creating the pane (serialized read-modify-write;
	// preserves Backend/Container and other fields already stored): контейнерный
	// путь строит фильтрованный конфиг из Path/TopicID.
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
		return nil
	}); err != nil {
		return fmt.Errorf("failed to save config: %w", err)
	}

	// Scaffold/mkdir ДО pane (review P1.3, блокер 3): контейнерный mount
	// проекта и per-session HOME требуют существующий workdir. Ensure the
	// project skeleton exists; a new project gets the start prompt's first
	// line as its GODPACK.md purpose.
	if err := os.MkdirAll(workDir, 0755); err != nil {
		return fmt.Errorf("failed to create workdir: %w", err)
	}
	ensureProjectScaffoldReason(workDir, prompt)

	// Create pane: container (docker exec) или host tmux — единый helper
	// (review P1.3, блокер 1).
	if err := startClaudePane(currentConfig(), name, workDir, tmuxName, false); err != nil {
		return fmt.Errorf("failed to start session: %w", err)
	}

	// Wait for Claude to be ready before sending prompt
	if err := waitForClaude(tmuxName, 30*time.Second); err != nil {
		return fmt.Errorf("claude did not start in time: %w", err)
	}

	// Send the prompt to the tmux session (пустой промпт — ничего не шлём:
	// paste-buffer падает на пустом тексте; сессия просто ждёт ввода).
	if prompt != "" {
		if err := sendToTmux(tmuxName, prompt); err != nil {
			return fmt.Errorf("failed to send prompt: %w", err)
		}
	}

	fmt.Printf("Session '%s' started in tmux '%s' with topic %d\n", name, tmuxName, topicID)
	return nil
}
