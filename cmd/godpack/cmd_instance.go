package main

// cmd_instance.go — CLI-адаптер control plane экземпляров.
// Тот же слой, что Telegram /instance; hooks/web/automation используют
// instances.Service и outbox-воркер.

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/eventlog"
	"github.com/MaximShalankin/godpack/internal/inbox"
	"github.com/MaximShalankin/godpack/internal/instances"
	"github.com/MaximShalankin/godpack/internal/paths"
)

func cmdInstance(args []string) {
	if len(args) == 0 {
		instanceCLIUsage()
		os.Exit(1)
	}
	switch args[0] {
	case "new":
		cmdInstanceNew(args[1:])
	case "request":
		cmdInstanceRequest(args[1:])
	case "policy":
		cmdInstancePolicy(args[1:])
	case "send":
		cmdInstanceSend(args[1:])
	case "list", "ls":
		cmdInstanceList(args[1:])
	case "claims":
		cmdInstanceClaims(args[1:])
	case "release":
		cmdInstanceRelease(args[1:])
	case "qa":
		cmdInstanceQA(args[1:])
	case "harvest":
		cmdInstanceHarvest(args[1:])
	case "finish":
		cmdInstanceFinish(args[1:], instances.ClaimMerged)
	case "delete":
		cmdInstanceFinish(args[1:], instances.ClaimDeleted)
	case "reconcile":
		cmdInstanceReconcile(args[1:])
	case "guard":
		cmdInstanceGuard(args[1:])
	case "wait":
		cmdInstanceWait(args[1:])
	default:
		instanceCLIUsage()
		os.Exit(1)
	}
}

func instanceCLIUsage() {
	fmt.Fprintln(os.Stderr, `Usage: godpack instance <new|request|list> [flags]

  new      [--zone PATH…] [--read PATH…] [--full] [--cwd DIR] [--ref REF]
           [--reason TEXT] [--backend B] [--harness H] [--max-tokens N]
           [--wait [--wait-timeout D]] [--json]
           Создать следующий i001… синхронно (worktree+topic+tmux);
           --wait — дождаться завершения/провала ребёнка.
  request  [--zone PATH…] [--read PATH…] [--full] [--cwd DIR] [--project P]
           [--ref REF] [--reason TEXT] [--request-id ID]
           [--backend B] [--harness H] [--max-tokens N] [--json]
           Поставить заявку в outbox; listener создаст асинхронно.
  policy   <id> --cross-session <off|inbound|on> [--project P] [--cwd DIR]
           Перезаписать политику cross-session в registry (без горячего
           применения — подхватится при следующем старте сессии).
  send     <id> "текст" [--cwd DIR]
           Положить interproj-сообщение в inbox ребёнка; при живом tmux —
           дополнительно прямая доставка в панель.
  list     [--project P] [--cwd DIR] [--json]
           Показать состояние control plane.
  claims   [--project P] [--cwd DIR] [--json]
           Активные claims (write/read зоны) из refs/godpack/claims.
  qa       <id> [--cwd DIR]
           Запустить тесты/QA в worktree; отчёт harvest/<instance>/qa-report.md.
  harvest  <id> [--import vault,tickets|all] [--cwd DIR]
           Отчёт/архив local-state; опциональный импорт knowledge в mother.
  release  <instance> [--cwd DIR]
           Освободить claim (status deleted); worktree/session не трогаются.
  finish   <id> [--force] [--no-qa] [--import vault,tickets|all] [--cwd DIR]
           harvest + завершить влитый экземпляр: опциональный импорт
           knowledge, parent QA, archive tag, stop tmux, remove worktree.
  delete   <id> [--force] [--no-qa] [--import vault,tickets|all] [--cwd DIR]
           То же без требования merge; registry/claim deleted.
  reconcile [--apply] [--cwd DIR] [--json]
           Найти рассинхроны registry/claim/worktree/session/tmux; --apply
           помечает leaked/deleted.
  guard    [--cwd DIR]
           Установить pre-merge-commit guard (запрет merge inst/* в mother).
  wait     <id> [--until finish|failed|merged|deleted] [--timeout D]
           [--project P] [--cwd DIR] [--json]
           Блокирующе ждать завершения экземпляра .
           Exit: 0 — достигнуто, 2 — таймаут, 1 — ошибка.

Zone — префикс пути (guarded), например projects/073/; в open-режиме
необязательна (claim advisory). В guarded anchor должен быть закоммичен.
В open light-sparse исключает тяжёлые каталоги/файлы; --read возвращает
путь, --full отключает sparse целиком.`)
}

type multiFlag []string

func (m *multiFlag) String() string { return strings.Join(*m, ",") }
func (m *multiFlag) Set(v string) error {
	*m = append(*m, v)
	return nil
}

func cmdInstanceNew(args []string) {
	fs := flag.NewFlagSet("instance new", flag.ExitOnError)
	cwd := fs.String("cwd", "", "session cwd (default: current)")
	ref := fs.String("ref", "HEAD", "git ref")
	reason := fs.String("reason", "cli", "reason")
	requestID := fs.String("request-id", "", "idempotency key")
	asJSON := fs.Bool("json", false, "JSON output")
	full := fs.Bool("full", false, "full checkout (no light-sparse excludes)")
	crossSession := fs.String("cross-session", "", "child cross-session policy: off|inbound|on")
	backend := fs.String("backend", "", "child backend (default: inherit parent)")
	harness := fs.String("harness", "", "child harness (default: inherit parent)")
	maxTokens := fs.Int64("max-tokens", 0, "child token limit (0 = unlimited)")
	waitFlag := fs.Bool("wait", false, "wait until the child finishes or fails")
	waitTimeout := fs.String("wait-timeout", "60m", "timeout for --wait")
	var writeZones, readZones, tasks multiFlag
	fs.Var(&writeZones, "zone", "write zone (repeatable)")
	fs.Var(&readZones, "read", "read/heavy-include path (repeatable)")
	fs.Var(&tasks, "task", "task for the child: FILE path or literal text (repeatable)")
	_ = fs.Parse(args)

	cfg, sess, _ := instanceCLIContext(*cwd)
	if cfg == nil {
		os.Exit(1)
	}
	if len(writeZones) == 0 && cfg.InstanceMode() != "open" {
		fmt.Fprintln(os.Stderr, "Error: --zone is required in guarded mode")
		os.Exit(1)
	}
	taskText := resolveTaskArgs(tasks)
	if taskText == "" {
		fmt.Fprintln(os.Stderr, "⚠️ Задача не передана: положи interproj-сообщение в inbox/<дата>_from-<проект>_<слаг>.md ребёнка\n или используй --task <файл|текст>.")
	}
	ctx := &ActionContext{
		Config:  cfg,
		Session: sess,
		Source:  eventlog.Source("cli"),
		IO:      &cliInstanceIO{cfg: cfg},
	}
	base, _, err := instanceProjectBase(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	if err := checkInstanceCapacity(cfg, instances.NewService(paths.Home()), base); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	in, err := instanceNewWithOptions(ctx, *ref, "cli", *reason, *requestID,
		instances.Zones{Write: writeZones, Read: readZones, Full: *full, CrossSession: *crossSession},
		instanceCreateOptions{CreateTopic: true, Backend: *backend, Harness: *harness, MaxTokens: positiveInt64(*maxTokens), TaskText: taskText})
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	// п.1: --task — это и первый промпт (в bootstrap), и
	// interproj-сообщение в inbox ребёнка (видимость/статусы/квитанции).
	if taskText != "" {
		//: cwd по умолчанию "" — sendInboxMessage не мог
		// резолвить проект-отправитель; берём фактический cwd.
		sendCwd := *cwd
		if sendCwd == "" {
			sendCwd, _ = os.Getwd()
		}
		if path, _, _, err := sendInboxMessage(cfg, sendCwd, inboxSendOptions{
			To: in.Child, Kind: "request", Title: "Задача: " + in.ID,
			Body: taskText, Slug: "task-" + in.ID,
		}); err != nil {
			fmt.Fprintf(os.Stderr, "⚠️  inbox-сообщение не записано: %v\n", err)
		} else {
			fmt.Printf("task: %s\n", path)
		}
	}
	policy := in.CrossSession
	if policy == "" {
		policy = instances.CrossSessionOff + " (default)"
	}
	fmt.Printf("cross-session: %s (задачи только через inbox; поменять: godpack instance policy %s --cross-session …)\n", policy, in.ID)
	if *waitFlag {
		if code := waitAfterCreate(ctx, in, *waitTimeout, *asJSON); code != 0 {
			os.Exit(code)
		}
		return
	}
	if *asJSON {
		writeInstanceJSON(in)
		return
	}
	fmt.Printf("✅ %s active\npath: %s\ntopic: %d\nbranch: %s\nbackend: %s\n",
		in.Child, in.Path, in.TopicID, in.Branch,
		config.DisplayBackend(currentConfig(), in.Backend))
}

// waitAfterCreate — блокирующее ожидание ребёнка после `instance new --wait`.
func waitAfterCreate(ctx *ActionContext, in instances.Instance, timeout string, asJSON bool) int {
	base, _, err := instanceProjectBase(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		return 1
	}
	dur, err := parseWaitTimeout(timeout)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		return 1
	}
	svc := instances.NewService(paths.Home())
	final, err := waitInstanceLoop(svc, base, in.ID, "done", dur)
	if errors.Is(err, errWaitTimeout) {
		fmt.Fprintf(os.Stderr, "Error: таймаут %s: %s ещё не завершён\n", dur, in.ID)
		return waitExitTimeout
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		return 1
	}
	if asJSON {
		writeInstanceJSON(final)
		return 0
	}
	status := final.Status
	if final.FinishState != "" {
		status += "/" + final.FinishState
	}
	fmt.Printf("%s: %s\n", final.ID, status)
	return 0
}

func cmdInstanceRequest(args []string) {
	fs := flag.NewFlagSet("instance request", flag.ExitOnError)
	cwd := fs.String("cwd", "", "session cwd (default: current)")
	project := fs.String("project", "", "project name (default: from cwd)")
	ref := fs.String("ref", "HEAD", "git ref")
	reason := fs.String("reason", "cli", "reason")
	requestID := fs.String("request-id", "", "idempotency key")
	asJSON := fs.Bool("json", false, "JSON output")
	full := fs.Bool("full", false, "full checkout (no light-sparse excludes)")
	crossSession := fs.String("cross-session", "", "child cross-session policy: off|inbound|on")
	backend := fs.String("backend", "", "child backend (default: inherit parent)")
	harness := fs.String("harness", "", "child harness (default: inherit parent)")
	maxTokens := fs.Int64("max-tokens", 0, "child token limit (0 = unlimited)")
	var writeZones, readZones multiFlag
	fs.Var(&writeZones, "zone", "write zone (repeatable)")
	fs.Var(&readZones, "read", "read/heavy-include path (repeatable)")
	_ = fs.Parse(args)

	cfg, sess, parent := instanceCLIContext(*cwd)
	if cfg == nil {
		os.Exit(1)
	}
	if len(writeZones) == 0 && cfg.InstanceMode() != "open" {
		fmt.Fprintln(os.Stderr, "Error: --zone is required in guarded mode")
		os.Exit(1)
	}
	if strings.Contains(sess, "--") {
		fmt.Fprintln(os.Stderr, "Error: spawn only from mother session, not from an instance")
		os.Exit(1)
	}
	base := *project
	if base == "" {
		var err error
		base, err = instanceProjectForCWD(*cwd)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
	}
	//: фиче-гейт читает <project>/godpack.features.json.
	// --project может быть путём (тогда он и корень) или именем —
	// корень берём из cwd best-effort, гейт фолбэчит на ParentPath.
	projectPath := ""
	if filepath.IsAbs(base) {
		projectPath = base
	} else if r, err := instanceProjectRootForCWD(*cwd); err == nil {
		projectPath = r
	}
	cross := *crossSession
	if cross == "" {
		cross = cfg.InstanceCrossSession()
	}
	svc := instances.NewService(paths.Home())
	if err := checkInstanceCapacity(cfg, svc, base); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	id, err := svc.Request(instances.Request{
		Project:       base,
		ProjectPath:   projectPath,
		Actor:         "cli",
		Reason:        *reason,
		Ref:           *ref,
		RequestID:     *requestID,
		ParentSession: sess,
		ParentPath:    parent.Path,
		Zones:         instances.Zones{Write: writeZones, Read: readZones, Full: *full, CrossSession: cross},
		CrossSession:  cross,
		Backend:       *backend,
		Harness:       *harness,
		MaxTokens:     positiveInt64(*maxTokens),
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	if *asJSON {
		writeInstanceJSON(map[string]any{"project": base, "id": id, "status": instances.StatusRequested})
		return
	}
	fmt.Printf("📦 queued %s/%s (listener создаст асинхронно)\n", base, id)
}

func cmdInstanceList(args []string) {
	fs := flag.NewFlagSet("instance list", flag.ExitOnError)
	project := fs.String("project", "", "project name")
	cwd := fs.String("cwd", "", "session cwd (default: current)")
	asJSON := fs.Bool("json", false, "JSON output")
	_ = fs.Parse(args)

	svc := instances.NewService(paths.Home())
	if *project == "" {
		if base, err := instanceProjectForCWD(*cwd); err == nil {
			*project = base
		}
	}
	if *project != "" {
		st, err := svc.List(*project)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
		if *asJSON {
			writeInstanceJSON(st)
			return
		}
		printInstanceState(st)
		return
	}
	projects, err := svc.Projects()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	all := map[string]instances.State{}
	for _, p := range projects {
		st, err := svc.List(p)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %s: %v\n", p, err)
			os.Exit(1)
		}
		all[p] = st
	}
	if *asJSON {
		writeInstanceJSON(all)
		return
	}
	if len(all) == 0 {
		fmt.Println("no instances")
		return
	}
	for _, p := range projects {
		printInstanceState(all[p])
	}
}

func cmdInstanceClaims(args []string) {
	fs := flag.NewFlagSet("instance claims", flag.ExitOnError)
	project := fs.String("project", "", "project filter")
	cwd := fs.String("cwd", "", "session cwd (default: current)")
	asJSON := fs.Bool("json", false, "JSON output")
	_ = fs.Parse(args)

	dir := *cwd
	if dir == "" {
		dir, _ = os.Getwd()
	}
	root, err := gitOutput(dir, "rev-parse", "--show-toplevel")
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	active, err := instances.NewClaimStore(root).Active()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	if *project != "" {
		for id, c := range active {
			if c.Project != *project {
				delete(active, id)
			}
		}
	}
	if *asJSON {
		writeInstanceJSON(active)
		return
	}
	if len(active) == 0 {
		fmt.Println("no active claims")
		return
	}
	ids := make([]string, 0, len(active))
	for id := range active {
		ids = append(ids, id)
	}
	sortStrings(ids)
	for _, id := range ids {
		c := active[id]
		fmt.Printf("%-24s %-9s write=%s read=%s local=%s\n", c.Instance, c.Status,
			strings.Join(c.Zones.Write, ","), strings.Join(c.Zones.Read, ","),
			strings.Join(c.Zones.Local, ","))
		if c.Task != "" {
			fmt.Printf("  task: %s\n", c.Task)
		}
	}
}

func cmdInstanceQA(args []string) {
	cwd, id := "", ""
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--cwd":
			i++
			if i < len(args) {
				cwd = args[i]
			}
		default:
			if strings.HasPrefix(args[i], "--") {
				fmt.Fprintf(os.Stderr, "unknown flag %s\n", args[i])
				os.Exit(1)
			}
			id = args[i]
		}
	}
	if id == "" {
		fmt.Fprintln(os.Stderr, "Usage: godpack instance qa <id> [--cwd DIR]")
		os.Exit(1)
	}
	cfg, sess, _ := instanceCLIContext(cwd)
	if cfg == nil {
		os.Exit(1)
	}
	ctx := &ActionContext{Config: cfg, Session: sess, Source: eventlog.Source("cli"), IO: &cliInstanceIO{cfg: cfg}}
	res, err := runInstanceQA(ctx, id)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	if !res.Skipped && !res.Passed {
		os.Exit(1)
	}
}

func cmdInstanceHarvest(args []string) {
	// Как finish/delete: flag.Parse останавливается на positional, а
	// пользователь пишет `harvest i001 --import all`.
	cwd, importSpec, id := "", "", ""
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--cwd":
			i++
			if i < len(args) {
				cwd = args[i]
			}
		case "--import":
			i++
			if i < len(args) {
				importSpec = args[i]
			}
		default:
			if strings.HasPrefix(args[i], "--") {
				fmt.Fprintf(os.Stderr, "unknown flag %s\n", args[i])
				os.Exit(1)
			}
			id = args[i]
		}
	}
	if id == "" {
		fmt.Fprintln(os.Stderr, "Usage: godpack instance harvest <id> [--import vault,tickets|all] [--cwd DIR]")
		os.Exit(1)
	}
	cfg, sess, _ := instanceCLIContext(cwd)
	if cfg == nil {
		os.Exit(1)
	}
	ctx := &ActionContext{Config: cfg, Session: sess, Source: eventlog.Source("cli"), IO: &cliInstanceIO{cfg: cfg}}
	if _, err := harvestInstance(ctx, id, importSpec); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
}

func cmdInstanceFinish(args []string, finalStatus string) {
	// flag.Parse останавливается на первом positional; пользователь пишет
	// `delete i003 --force`, поэтому разбираем сами.
	cwd := ""
	force, noQA := false, false
	importSpec := ""
	id := ""
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--force":
			force = true
		case "--no-qa":
			noQA = true
		case "--harvest":
			// harvest выполняется всегда перед удалением worktree.
		case "--import":
			i++
			if i < len(args) {
				importSpec = args[i]
			}
		case "--cwd":
			i++
			if i < len(args) {
				cwd = args[i]
			}
		default:
			if strings.HasPrefix(args[i], "--import=") {
				importSpec = strings.TrimPrefix(args[i], "--import=")
				continue
			}
			if strings.HasPrefix(args[i], "--") {
				fmt.Fprintf(os.Stderr, "unknown flag %s\n", args[i])
				os.Exit(1)
			}
			id = args[i]
		}
	}
	if id == "" {
		fmt.Fprintln(os.Stderr, "Usage: godpack instance finish|delete <id> [--force] [--no-qa] [--import vault,tickets|all] [--cwd DIR]")
		os.Exit(1)
	}
	cfg, sess, _ := instanceCLIContext(cwd)
	if cfg == nil {
		os.Exit(1)
	}
	ctx := &ActionContext{Config: cfg, Session: sess, Source: eventlog.Source("cli"), IO: &cliInstanceIO{cfg: cfg}}
	if err := finishInstanceWithImport(ctx, id, finalStatus, force, noQA, importSpec); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
}

func cmdInstanceReconcile(args []string) {
	fs := flag.NewFlagSet("instance reconcile", flag.ExitOnError)
	cwd := fs.String("cwd", "", "session cwd (default: current)")
	apply := fs.Bool("apply", false, "mark leaked/deleted")
	asJSON := fs.Bool("json", false, "JSON output")
	_ = fs.Parse(args)
	cfg, sess, _ := instanceCLIContext(*cwd)
	if cfg == nil {
		os.Exit(1)
	}
	ctx := &ActionContext{Config: cfg, Session: sess, Source: eventlog.Source("cli"), IO: &cliInstanceIO{cfg: cfg}}
	lines, err := reconcileInstances(ctx, *apply)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	if *asJSON {
		writeInstanceJSON(map[string]any{"apply": *apply, "mismatches": lines})
		return
	}
	if len(lines) == 0 {
		fmt.Println("reconcile: no mismatches")
		return
	}
	for _, l := range lines {
		fmt.Println(l)
	}
}

func cmdInstanceGuard(args []string) {
	fs := flag.NewFlagSet("instance guard", flag.ExitOnError)
	cwd := fs.String("cwd", "", "session cwd (default: current)")
	_ = fs.Parse(args)
	dir := *cwd
	if dir == "" {
		dir, _ = os.Getwd()
	}
	root, err := gitOutput(dir, "rev-parse", "--show-toplevel")
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	if err := ensureMotherMergeGuard(root); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("merge guard installed in %s/.git/hooks/pre-merge-commit (existing hook not overwritten)\n", root)
}

func cmdInstanceRelease(args []string) {
	cwd := ""
	instance := ""
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--cwd":
			i++
			if i < len(args) {
				cwd = args[i]
			}
		default:
			if strings.HasPrefix(args[i], "--") {
				fmt.Fprintf(os.Stderr, "unknown flag %s\n", args[i])
				os.Exit(1)
			}
			instance = args[i]
		}
	}
	if instance == "" {
		fmt.Fprintln(os.Stderr, "Usage: godpack instance release <instance> [--cwd DIR]")
		os.Exit(1)
	}
	dir := cwd
	if dir == "" {
		dir, _ = os.Getwd()
	}
	root, err := gitOutput(dir, "rev-parse", "--show-toplevel")
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	if err := instances.NewClaimStore(root).SetStatus(instance, instances.ClaimDeleted); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("claim %s released (status=deleted); worktree/session not touched\n", instance)
}

func printInstanceState(st instances.State) {
	fmt.Printf("📦 %s (next=%s)\n", st.Project, instances.FormatID(st.Next))
	if len(st.Instances) == 0 {
		fmt.Println("  (empty)")
		return
	}
	ids := make([]string, 0, len(st.Instances))
	for id := range st.Instances {
		ids = append(ids, id)
	}
	// map iteration order не важен, но сортировка делает вывод стабильным.
	sortStrings(ids)
	for _, id := range ids {
		in := st.Instances[id]
		fmt.Printf("  %-6s %-9s %s\n", in.ID, in.Status, in.Child)
		if in.Path != "" {
			fmt.Printf("         %s\n", in.Path)
			// п.5: счётчики inbox по frontmatter-статусам —
			// видно, у кого не разобраны входящие, не открывая worktree.
			if unread, inProg, err := inbox.Counts(filepath.Join(in.Path, "inbox")); err == nil {
				fmt.Printf("         inbox: %d unread / %d in_progress\n", unread, inProg)
			}
		}
		cs := in.CrossSession
		if cs == "" {
			cs = instances.CrossSessionOff + " (default)"
		}
		fmt.Printf("         cross-session: %s\n", cs)
	}
}

// resolveTaskArgs — каждый --task это путь к файлу или literal-текст
// (п.1). Порции склеиваются «\n\n».
func resolveTaskArgs(tasks []string) string {
	var parts []string
	for _, t := range tasks {
		t = strings.TrimSpace(t)
		if t == "" {
			continue
		}
		if data, err := os.ReadFile(t); err == nil {
			if s := strings.TrimSpace(string(data)); s != "" {
				parts = append(parts, s)
				continue
			}
		}
		parts = append(parts, t)
	}
	return strings.Join(parts, "\n\n")
}

// cmdInstancePolicy — godpack instance policy <id> --cross-session X
// (п.3): перезапись поля в registry, без горячего применения.
func cmdInstancePolicy(args []string) {
	cwd, id, cross, project := "", "", "", ""
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--cwd":
			i++
			if i < len(args) {
				cwd = args[i]
			}
		case "--project":
			i++
			if i < len(args) {
				project = args[i]
			}
		case "--cross-session":
			i++
			if i < len(args) {
				cross = args[i]
			}
		default:
			if strings.HasPrefix(args[i], "--") {
				fmt.Fprintf(os.Stderr, "unknown flag %s\n", args[i])
				os.Exit(1)
			}
			id = args[i]
		}
	}
	if id == "" || cross == "" {
		fmt.Fprintln(os.Stderr, "Usage: godpack instance policy <id> --cross-session <off|inbound|on> [--project P] [--cwd DIR]")
		os.Exit(1)
	}
	if project == "" {
		var err error
		project, err = instanceProjectForCWD(cwd)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
	}
	svc := instances.NewService(paths.Home())
	if err := svc.SetCrossSession(project, id, cross); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("✅ %s/%s cross-session: %s (применится при следующем старте сессии)\n", project, id, instances.NormalizeCrossSession(cross))
}

// cmdInstanceSend — godpack instance send <id> "текст" (п.4):
// interproj-сообщение в inbox ребёнка (inbox.Validate через
// sendInboxMessage) независимо от cross-session; при живом tmux —
// дополнительно прямая доставка в панель.
func cmdInstanceSend(args []string) {
	cwd, id, project := "", "", ""
	text := ""
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--cwd":
			i++
			if i < len(args) {
				cwd = args[i]
			}
		case "--project":
			i++
			if i < len(args) {
				project = args[i]
			}
		default:
			if strings.HasPrefix(args[i], "--") {
				fmt.Fprintf(os.Stderr, "unknown flag %s\n", args[i])
				os.Exit(1)
			}
			if id == "" {
				id = args[i]
			} else {
				text = args[i]
			}
		}
	}
	if id == "" || strings.TrimSpace(text) == "" {
		fmt.Fprintln(os.Stderr, "Usage: godpack instance send <id> \"текст\" [--project P] [--cwd DIR]")
		os.Exit(1)
	}
	cfg := currentConfig()
	if cfg == nil {
		fmt.Fprintln(os.Stderr, "Error: config not loaded")
		os.Exit(1)
	}
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	if project == "" {
		var err error
		project, err = instanceProjectForCWD(cwd)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
	}
	svc := instances.NewService(paths.Home())
	in, found, err := svc.Get(project, id)
	if err != nil || !found {
		fmt.Fprintf(os.Stderr, "Error: %s/%s не найден\n", project, id)
		os.Exit(1)
	}
	slug := "msg-" + time.Now().Format("150405")
	path, _, warns, err := sendInboxMessage(cfg, cwd, inboxSendOptions{
		To: in.Child, Kind: "info", Title: "Сообщение от " + project,
		Body: strings.TrimSpace(text), Slug: slug,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("✅ %s\n", path)
	for _, w := range warns {
		fmt.Printf("⚠️  %s\n", w)
	}
	// прямая доставка: живая панель ребёнка получает текст сразу;
	// канал недоступен (tmux мёртв) — не ошибка, сообщение в inbox.
	if instanceTmuxAlive(sessionName(in.Child)) {
		if err := instanceSendText(sessionName(in.Child), strings.TrimSpace(text)); err != nil {
			fmt.Fprintf(os.Stderr, "⚠️  прямая доставка не удалась (осталось в inbox): %v\n", err)
		} else {
			fmt.Printf("delivered: панель %s\n", in.Child)
		}
	}
}

func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}

func writeInstanceJSON(v any) {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

func instanceCLIContext(cwd string) (*Config, string, *SessionInfo) {
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	cfg := currentConfig()
	if cfg == nil {
		fmt.Fprintln(os.Stderr, "Error: config not loaded")
		return nil, "", nil
	}
	sess, _, ok := findSessionByCwd(cfg, cwd)
	if !ok {
		fmt.Fprintf(os.Stderr, "Error: no registered session for cwd %s\n", cwd)
		return nil, "", nil
	}
	parent := cfg.Sessions[sess]
	if parent == nil {
		fmt.Fprintf(os.Stderr, "Error: session %q has no info\n", sess)
		return nil, "", nil
	}
	return cfg, sess, parent
}

func instanceProjectForCWD(cwd string) (string, error) {
	root, err := instanceProjectRootForCWD(cwd)
	if err != nil {
		return "", err
	}
	return filepath.Base(root), nil
}

// instanceProjectRootForCWD — git-корень проекта (: фиче-гейт
// читает <корень>/godpack.features.json, имя проекта ему не подходит).
func instanceProjectRootForCWD(cwd string) (string, error) {
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	root, err := gitOutput(cwd, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", fmt.Errorf("%s is not a git repository: %w", cwd, err)
	}
	if strings.Contains(filepath.Base(root), "--") {
		return "", fmt.Errorf("%s is an instance, not a mother repo", root)
	}
	return root, nil
}

type cliInstanceIO struct {
	cfg *Config
}

func (c *cliInstanceIO) Info(text string)  { fmt.Fprintln(os.Stderr, text) }
func (c *cliInstanceIO) Error(text string) { fmt.Fprintln(os.Stderr, text) }
func (c *cliInstanceIO) InfoToTopic(topicID int64, text string) {
	if c.cfg != nil && topicID != 0 {
		sendNotify(c.cfg, c.cfg.GroupID, topicID, text)
	}
}
func (c *cliInstanceIO) StartProgress(text string) string {
	fmt.Fprintln(os.Stderr, text)
	return ""
}
func (c *cliInstanceIO) UpdateProgress(_, text string, _ bool) { fmt.Fprintln(os.Stderr, text) }
func (c *cliInstanceIO) Attachment(_, _, _ string) error {
	return fmt.Errorf("attachments not supported")
}

// positiveInt64 — 0/отрицательное → nil (не задано).
func positiveInt64(v int64) *int64 {
	if v <= 0 {
		return nil
	}
	return &v
}
