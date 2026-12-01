package main

// cmd_worktree.go — `godpack worktree list|create|open|remove`
//: тонкий слой поверх git worktree. Никаких commit/push;
// remove не удаляет ветку. open поднимает tmux-сессию в worktree (или
// подсказывает attach, если она уже жива).

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type worktreeInfo struct {
	Path     string `json:"path"`
	Branch   string `json:"branch,omitempty"`
	Head     string `json:"head,omitempty"`
	Bare     bool   `json:"bare,omitempty"`
	Detached bool   `json:"detached,omitempty"`
}

// Швы для тестов: open не должен реально спавнить Claude.
var (
	worktreeLoadConfig = loadConfig
	worktreeSpawn      = spawnSession
)

func cmdWorktree(args []string) {
	if len(args) == 0 {
		worktreeUsage()
		os.Exit(1)
	}
	var err error
	switch args[0] {
	case "list", "ls":
		err = worktreeList(args[1:])
	case "create", "add":
		err = worktreeCreateCmd(args[1:])
	case "open":
		err = worktreeOpenCmd(args[1:])
	case "remove", "rm":
		err = worktreeRemoveCmd(args[1:])
	case "help", "-h", "--help":
		worktreeUsage()
		return
	default:
		err = fmt.Errorf("неизвестная подкоманда %q", args[0])
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
}

func worktreeUsage() {
	fmt.Fprintln(os.Stderr, `Usage: godpack worktree <list|create|open|remove> [flags]

  list    [--project DIR] [--json]
          Список worktree репозитория.
  create  --project DIR [--branch B] [--base REF] [--json] <path>
          Создать worktree; ветка по умолчанию wt/<имя каталога>.
          Коммитов и push не делает.
  open    [--project DIR] [--session NAME] [--harness H] <path|branch|name>
          Открыть worktree в tmux-сессии (создать или подсказать attach).
  remove  [--project DIR] [--force] [--json] <path|branch|name>
          Удалить worktree; ветка сохраняется.`)
}

func worktreeRoot(project string) (string, error) {
	if strings.TrimSpace(project) == "" {
		project = "."
	}
	out, err := gitOutput(project, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", fmt.Errorf("не git-репозиторий %q: %v", project, err)
	}
	return strings.TrimSpace(out), nil
}

func worktreeRead(root string) ([]worktreeInfo, error) {
	out, err := gitOutput(root, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, err
	}
	var list []worktreeInfo
	var cur worktreeInfo
	flush := func() {
		if cur.Path != "" {
			list = append(list, cur)
		}
		cur = worktreeInfo{}
	}
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case line == "":
			flush()
		case strings.HasPrefix(line, "worktree "):
			cur.Path = strings.TrimSpace(strings.TrimPrefix(line, "worktree "))
		case strings.HasPrefix(line, "HEAD "):
			cur.Head = strings.TrimSpace(strings.TrimPrefix(line, "HEAD "))
		case strings.HasPrefix(line, "branch "):
			cur.Branch = strings.TrimPrefix(strings.TrimSpace(strings.TrimPrefix(line, "branch ")), "refs/heads/")
		case line == "detached":
			cur.Detached = true
		case line == "bare":
			cur.Bare = true
		}
	}
	flush()
	return list, nil
}

// samePath — сравнение путей с раскрытием symlink (macOS /var →
// /private/var в `git worktree list`).
func samePath(a, b string) bool {
	ca, err := filepath.EvalSymlinks(a)
	if err != nil {
		ca = filepath.Clean(a)
	}
	cb, err := filepath.EvalSymlinks(b)
	if err != nil {
		cb = filepath.Clean(b)
	}
	return ca == cb
}

// worktreeFind ищет по точному пути, basename или имени ветки.
func worktreeFind(list []worktreeInfo, target string) (worktreeInfo, bool) {
	target = strings.TrimSpace(target)
	if target == "" {
		return worktreeInfo{}, false
	}
	abs, _ := filepath.Abs(target)
	for _, wt := range list {
		switch {
		case samePath(wt.Path, abs):
			return wt, true
		case filepath.Base(wt.Path) == target:
			return wt, true
		case wt.Branch != "" && wt.Branch == target:
			return wt, true
		}
	}
	return worktreeInfo{}, false
}

func worktreePrint(list []worktreeInfo, asJSON bool) error {
	if asJSON {
		data, err := json.MarshalIndent(map[string]any{"worktrees": list}, "", "  ")
		if err != nil {
			return err
		}
		fmt.Println(string(data))
		return nil
	}
	fmt.Printf("%-48s %-24s %s\n", "PATH", "BRANCH", "HEAD")
	for _, wt := range list {
		branch := wt.Branch
		if branch == "" {
			if wt.Detached {
				branch = "(detached)"
			} else if wt.Bare {
				branch = "(bare)"
			}
		}
		head := wt.Head
		if len(head) > 12 {
			head = head[:12]
		}
		fmt.Printf("%-48s %-24s %s\n", wt.Path, branch, head)
	}
	return nil
}

func worktreeList(args []string) error {
	fs := flag.NewFlagSet("worktree list", flag.ContinueOnError)
	project := fs.String("project", "", "каталог проекта (default: cwd)")
	asJSON := fs.Bool("json", false, "JSON output")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("usage: godpack worktree list [--project DIR] [--json]")
	}
	root, err := worktreeRoot(*project)
	if err != nil {
		return err
	}
	list, err := worktreeRead(root)
	if err != nil {
		return err
	}
	return worktreePrint(list, *asJSON)
}

func worktreeCreateCmd(args []string) error {
	fs := flag.NewFlagSet("worktree create", flag.ContinueOnError)
	project := fs.String("project", "", "каталог проекта (default: cwd)")
	branch := fs.String("branch", "", "ветка (default: wt/<имя каталога>)")
	base := fs.String("base", "HEAD", "базовый ref для новой ветки")
	asJSON := fs.Bool("json", false, "JSON output")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("usage: godpack worktree create [--project DIR] [--branch B] [--base REF] [--json] <path>")
	}
	root, err := worktreeRoot(*project)
	if err != nil {
		return err
	}
	abs, err := filepath.Abs(fs.Arg(0))
	if err != nil {
		return err
	}
	br := strings.TrimSpace(*branch)
	if br == "" {
		br = "wt/" + worktreeName(filepath.Base(abs))
	}
	// Ветка есть — подключаем её; нет — создаём от base.
	_, refErr := gitOutput(root, "show-ref", "--verify", "--quiet", "refs/heads/"+br)
	if refErr == nil {
		if _, err := gitOutput(root, "worktree", "add", abs, br); err != nil {
			return err
		}
	} else {
		baseRef := strings.TrimSpace(*base)
		if baseRef == "" {
			baseRef = "HEAD"
		}
		if _, err := gitOutput(root, "worktree", "add", "-b", br, abs, baseRef); err != nil {
			return err
		}
	}
	if *asJSON {
		data, _ := json.MarshalIndent(map[string]any{"path": abs, "branch": br}, "", "  ")
		fmt.Println(string(data))
		return nil
	}
	fmt.Printf("worktree: %s\nbranch: %s\n", abs, br)
	return nil
}

func worktreeOpenCmd(args []string) error {
	fs := flag.NewFlagSet("worktree open", flag.ContinueOnError)
	project := fs.String("project", "", "каталог проекта (default: cwd)")
	session := fs.String("session", "", "имя сессии (default: wt-<имя каталога>)")
	harness := fs.String("harness", "claudecode", "harness: claudecode|opencode|generic")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("usage: godpack worktree open [--project DIR] [--session NAME] [--harness H] <path|branch|name>")
	}
	root, err := worktreeRoot(*project)
	if err != nil {
		return err
	}
	cfg, err := worktreeLoadConfig()
	if err != nil || cfg == nil {
		return fmt.Errorf("конфиг недоступен: %v", err)
	}
	list, err := worktreeRead(root)
	if err != nil {
		return err
	}
	target := fs.Arg(0)
	var wt worktreeInfo
	if info := cfg.Sessions[target]; info != nil && info.Path != "" {
		if found, ok := worktreeFind(list, info.Path); ok {
			wt = found
		}
	}
	if wt.Path == "" {
		found, ok := worktreeFind(list, target)
		if !ok {
			return fmt.Errorf("worktree %q не найден; смотри `godpack worktree list`", target)
		}
		wt = found
	}
	name := strings.TrimSpace(*session)
	if name == "" {
		name = "wt-" + worktreeName(filepath.Base(wt.Path))
	}
	if existing := cfg.Sessions[name]; existing != nil && existing.Path != "" &&
		!samePath(existing.Path, wt.Path) {
		return fmt.Errorf("сессия %q уже указывает на %s — выбери --session", name, existing.Path)
	}
	if tmuxSessionExists(sessionName(name)) {
		fmt.Printf("уже открыта: tmux attach -t %s\n", sessionName(name))
		return nil
	}
	res, err := worktreeSpawn(cfg, SpawnRequest{
		Session: name, Workdir: wt.Path, Harness: *harness,
	})
	if err != nil {
		return err
	}
	fmt.Printf("opened %s in session %s (topic %d)\n", wt.Path, name, res.TopicID)
	return nil
}

func worktreeRemoveCmd(args []string) error {
	fs := flag.NewFlagSet("worktree remove", flag.ContinueOnError)
	project := fs.String("project", "", "каталог проекта (default: cwd)")
	force := fs.Bool("force", false, "удалить даже с изменениями")
	asJSON := fs.Bool("json", false, "JSON output")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("usage: godpack worktree remove [--project DIR] [--force] [--json] <path|branch|name>")
	}
	root, err := worktreeRoot(*project)
	if err != nil {
		return err
	}
	list, err := worktreeRead(root)
	if err != nil {
		return err
	}
	wt, ok := worktreeFind(list, fs.Arg(0))
	if !ok {
		return fmt.Errorf("worktree %q не найден", fs.Arg(0))
	}
	if samePath(wt.Path, root) {
		return fmt.Errorf("%s — главный worktree, удалять нельзя", wt.Path)
	}
	cmdArgs := []string{"worktree", "remove"}
	if *force {
		cmdArgs = append(cmdArgs, "--force")
	}
	cmdArgs = append(cmdArgs, wt.Path)
	if _, err := gitOutput(root, cmdArgs...); err != nil {
		return err
	}
	if *asJSON {
		data, _ := json.MarshalIndent(map[string]any{
			"removed": wt.Path, "branch": wt.Branch, "branch_kept": true,
		}, "", "  ")
		fmt.Println(string(data))
		return nil
	}
	fmt.Printf("removed: %s\nветка сохранена: %s\n", wt.Path, firstNonEmpty2(wt.Branch, "(detached)"))
	return nil
}

// worktreeName — безопасный суффикс для ветки/сессии.
func worktreeName(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-.")
	if out == "" {
		out = "worktree"
	}
	return out
}
