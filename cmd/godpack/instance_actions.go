package main

// instance_actions.go — /instance: создание sub-harness (worktree-экземпляра)
// из текущей mother-сессии (§12).
//
// MVP: git worktree + отдельная сессия/topic/backend. Env и
// project-specific setup — на стороне экземпляра; команда только создаёт
// worktree, регистрирует сессию и поднимает tmux.

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/MaximShalankin/godpack/internal/harness/generic"
	"github.com/MaximShalankin/godpack/internal/inbox"
	"github.com/MaximShalankin/godpack/internal/instances"
	"github.com/MaximShalankin/godpack/internal/paths"
)

var instanceNameRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,39}$`)

// Seams for tests: real worktree/topic/tmux in production, stubs in tests.
var (
	instanceCreateTopic = createForumTopic
	//: child стартует тем же путём, что обычная сессия —
	// контейнерный профиль наследуется (см. inheritContainerProfile).
	// п4: путь выбирается по harness'у ребёнка из конфига
	// (claudecode-панель или generic CLI; см. startInstancePane).
	instanceStartTmux = func(tmuxName, shortName, workDir string, continueSession bool) error {
		return startInstancePane(currentConfig(), shortName, workDir, tmuxName, continueSession)
	}
	instanceTmuxAlive = tmuxSessionExists
	instanceScaffold  = ensureProjectScaffold
	instanceSendText  = sendToTmux
	// instanceWaitGenericReady — готовность generic-панели ребёнка по
	// ready_regex профиля (шов для тестов).
	instanceWaitGenericReady = waitForGenericReady
)

func init() {
	RegisterAction("instance", "Sub-harness instance: /instance create <name> [ref] | /instance list", actionInstance)
}

func actionInstance(ctx *ActionContext, args string) error {
	fields := strings.Fields(args)
	openMode := ctx.Config.InstanceMode() == "open"
	if len(fields) == 0 {
		if openMode {
			return actionInstanceNew(ctx, "HEAD")
		}
		return ctx.Errorf("❌ укажи задачу и зону:\n%s", instanceUsage())
	}
	switch fields[0] {
	case "help":
		ctx.Infof("%s", instanceUsage())
		return nil
	case "list":
		return actionInstanceList(ctx)
	case "claims":
		return actionInstanceClaims(ctx)
	case "release":
		if len(fields) < 2 {
			return ctx.Errorf("❌ usage: /instance release <instance>")
		}
		return actionInstanceRelease(ctx, fields[1])
	case "finish", "delete":
		force, noQA := false, false
		importSpec, id := "", ""
		for i := 1; i < len(fields); i++ {
			switch {
			case fields[i] == "--force":
				force = true
			case fields[i] == "--no-qa":
				noQA = true
			case fields[i] == "--harvest":
				// harvest выполняется всегда перед удалением worktree.
			case fields[i] == "--import":
				i++
				if i < len(fields) {
					importSpec = fields[i]
				}
			case strings.HasPrefix(fields[i], "--import="):
				importSpec = strings.TrimPrefix(fields[i], "--import=")
			default:
				id = fields[i]
			}
		}
		if id == "" {
			return ctx.Errorf("❌ usage: /instance %s <id> [--force] [--no-qa] [--import vault,tickets|all]", fields[0])
		}
		final := instances.ClaimMerged
		if fields[0] == "delete" {
			final = instances.ClaimDeleted
		}
		return finishInstanceWithImport(ctx, id, final, force, noQA, importSpec)
	case "merge":
		return actionInstanceMerge(ctx, strings.Join(fields[1:], " "))
	case "qa":
		if len(fields) < 2 {
			return ctx.Errorf("❌ usage: /instance qa <id>")
		}
		res, err := runInstanceQA(ctx, fields[1])
		if err != nil {
			return err
		}
		if !res.Skipped && !res.Passed {
			return ctx.Errorf("❌ QA failed: %s (exit %d)\nreport: %s", res.Command, res.ExitCode, res.Report)
		}
		return nil
	case "harvest":
		if len(fields) < 2 {
			return ctx.Errorf("❌ usage: /instance harvest <id> [--import vault,tickets|all]")
		}
		importSpec := ""
		for i := 2; i < len(fields); i++ {
			switch {
			case fields[i] == "--import":
				i++
				if i < len(fields) {
					importSpec = fields[i]
				}
			case strings.HasPrefix(fields[i], "--import="):
				importSpec = strings.TrimPrefix(fields[i], "--import=")
			}
		}
		_, err := harvestInstance(ctx, fields[1], importSpec)
		return err
	case "reconcile":
		apply := false
		for _, f := range fields[1:] {
			if f == "--apply" {
				apply = true
			}
		}
		lines, err := reconcileInstances(ctx, apply)
		if err != nil {
			return ctx.Errorf("❌ reconcile: %v", err)
		}
		if len(lines) == 0 {
			ctx.Infof("📦 reconcile: рассинхронов нет")
			return nil
		}
		ctx.Infof("📦 reconcile%s:\n%s", map[bool]string{true: " (applied)", false: " (dry-run)"}[apply], strings.Join(lines, "\n"))
		return nil
	case "create":
		// Manual escape hatch: именованный экземпляр без инкремента.
		// Штатный путь — /instance <task> --zone <path>.
		if len(fields) < 2 {
			return ctx.Errorf("❌ usage: /instance create <name> [ref]")
		}
		ref := "HEAD"
		if len(fields) >= 3 {
			ref = fields[2]
		}
		return actionInstanceCreate(ctx, fields[1], ref)
	case "new":
		task, ref, zones, err := parseInstanceFlags(strings.Join(fields[1:], " "))
		if err != nil {
			return ctx.Errorf("❌ %v", err)
		}
		if len(zones.Write) == 0 && !openMode {
			return ctx.Errorf("❌ --zone обязателен (guarded)")
		}
		_, err = instanceNewWithZones(ctx, ref, actorOf(ctx), taskOrManual(task), "", zones)
		return err
	default:
		// /instance <task…> --zone <path> [--read <path>] [--ref <ref>]
		task, ref, zones, err := parseInstanceFlags(args)
		if err != nil {
			return ctx.Errorf("❌ %v", err)
		}
		if len(zones.Write) == 0 && !openMode {
			return ctx.Errorf("❌ --zone обязателен (guarded)\n\n%s", instanceUsage())
		}
		_, err = instanceNewWithZones(ctx, ref, actorOf(ctx), taskOrManual(task), "", zones)
		return err
	}
}

func taskOrManual(task string) string {
	if strings.TrimSpace(task) == "" {
		return "manual /instance"
	}
	return strings.TrimSpace(task)
}

// parseInstanceFlags разбирает /instance-аргументы:
//
//	--zone PATH (repeatable), --read PATH (repeatable), --full,
//	--cross-session off|inbound|on, --ref REF; остальные токены — task.
func parseInstanceFlags(s string) (task, ref string, zones instances.Zones, err error) {
	ref = "HEAD"
	toks := strings.Fields(s)
	var taskParts []string
	for i := 0; i < len(toks); i++ {
		next := func(flag string) (string, error) {
			i++
			if i >= len(toks) {
				return "", fmt.Errorf("%s требует значение", flag)
			}
			return toks[i], nil
		}
		switch toks[i] {
		case "--zone", "--write":
			v, e := next(toks[i])
			if e != nil {
				return "", "", zones, e
			}
			zones.Write = append(zones.Write, v)
		case "--read":
			v, e := next("--read")
			if e != nil {
				return "", "", zones, e
			}
			zones.Read = append(zones.Read, v)
		case "--ref":
			v, e := next("--ref")
			if e != nil {
				return "", "", zones, e
			}
			ref = v
		case "--full":
			zones.Full = true
		case "--cross-session":
			v, e := next("--cross-session")
			if e != nil {
				return "", "", zones, e
			}
			zones.CrossSession = instances.NormalizeCrossSession(v)
		default:
			if strings.HasPrefix(toks[i], "--") {
				return "", "", zones, fmt.Errorf("неизвестный флаг %s", toks[i])
			}
			taskParts = append(taskParts, toks[i])
		}
	}
	return strings.Join(taskParts, " "), ref, zones, nil
}

func instanceUsage() string {
	return "📦 /instance — sub-harness (worktree-экземпляр)\n\n" +
		"/instance [<задача…>] [--zone <path>] [--read <path>] [--full] [--cross-session off|inbound|on] [--ref <ref>]\n" +
		"    создать i001, i002, …; в open zone необязательна (advisory);\n" +
		"    light-sparse исключает тяжёлое, --read/--full возвращают явно;\n" +
		"    --cross-session по умолчанию off (дети не общаются с parent)\n" +
		"/instance new [<задача…>] [--zone <path>] [--read <path>] [--full] [--cross-session ...] [--ref <ref>]\n" +
		"    то же явно; в guarded --zone обязателен\n" +
		"/instance list — история экземпляров\n" +
		"/instance claims — активные write/read зоны (contract v1)\n" +
		"/instance release <id> — освободить claim (worktree не удаляется)\n" +
		"/instance merge [--auto|--review] [--resend] — из topic ребёнка: по умолчанию отправить parent задачу на review diff; --auto — автоматический merge+QA+удаление\n" +
		"/instance qa <id> — тесты/QA в worktree (instance.qa_command или авто)\n" +
		"/instance harvest <id> [--import vault,tickets|all] — отчёт/архив local-state; импорт new/modified knowledge\n" +
		"/instance finish <id> [--force] [--no-qa] [--import vault,tickets|all] — harvest (+импорт) + завершить влитый экземпляр\n" +
		"/instance delete <id> [--force] [--no-qa] [--import vault,tickets|all] — harvest (+импорт) + удалить без merge\n" +
		"/instance reconcile [--apply] — найти рассинхроны\n" +
		"/instance create <name> [ref] — ручной именованный (escape hatch)\n\n" +
		"Зона — префикс пути (v1): projects/073/; anchor должен быть закоммичен."
}

func actionInstanceList(ctx *ActionContext) error {
	base, _, err := instanceProjectBase(ctx)
	if err != nil {
		return err
	}
	st, err := instances.NewService(paths.Home()).List(base)
	if err != nil {
		return ctx.Errorf("❌ registry: %v", err)
	}
	if len(st.Instances) == 0 {
		// Fallback: экземпляры, созданные вручную/до control plane.
		var b strings.Builder
		n := 0
		for name, info := range ctx.Config.Sessions {
			if info == nil || !strings.HasPrefix(name, base+"--") {
				continue
			}
			n++
			fmt.Fprintf(&b, "• %s\n  path: %s topic: %d\n", name, info.Path, info.TopicID)
		}
		if n > 0 {
			ctx.Infof("📦 %s (manual/legacy, next=%s):\n%s", base, instances.FormatID(st.Next), b.String())
			return nil
		}
		ctx.Infof("📦 %s: история пуста (next=%s)", base, instances.FormatID(st.Next))
		return nil
	}
	ids := make([]string, 0, len(st.Instances))
	for id := range st.Instances {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	var b strings.Builder
	for _, id := range ids {
		in := st.Instances[id]
		fmt.Fprintf(&b, "• %s %-8s %s", in.ID, in.Status, in.Child)
		if in.Path != "" {
			fmt.Fprintf(&b, "\n  path: %s", in.Path)
		}
		if in.TopicID != 0 {
			fmt.Fprintf(&b, " topic: %d", in.TopicID)
		}
		cs := in.CrossSession
		if cs == "" {
			cs = instances.CrossSessionOff + " (default)"
		}
		fmt.Fprintf(&b, "\n  cross-session: %s", cs)
		if in.Reason != "" {
			fmt.Fprintf(&b, "\n  reason: %s", in.Reason)
		}
		if len(in.Zones.Write) > 0 || len(in.Zones.Local) > 0 {
			fmt.Fprintf(&b, "\n  zones: write=%s read=%s local=%s",
				strings.Join(in.Zones.Write, ","), strings.Join(in.Zones.Read, ","),
				strings.Join(in.Zones.Local, ","))
		}
		if in.Error != "" {
			fmt.Fprintf(&b, "\n  error: %s", in.Error)
		}
		b.WriteString("\n")
	}
	ctx.Infof("📦 %s (next=%s):\n%s", base, instances.FormatID(st.Next), b.String())
	return nil
}

func actionInstanceRelease(ctx *ActionContext, instance string) error {
	_, root, err := instanceProjectBase(ctx)
	if err != nil {
		return err
	}
	if err := instances.NewClaimStore(root).SetStatus(instance, instances.ClaimDeleted); err != nil {
		return ctx.Errorf("❌ claim: %v", err)
	}
	ctx.Infof("📦 claim %s released (status=deleted); worktree/session not touched", instance)
	return nil
}

func actionInstanceClaims(ctx *ActionContext) error {
	_, root, err := instanceProjectBase(ctx)
	if err != nil {
		return err
	}
	active, err := instances.NewClaimStore(root).Active()
	if err != nil {
		return ctx.Errorf("❌ claims: %v", err)
	}
	if len(active) == 0 {
		ctx.Infof("📦 Активных claims нет.")
		return nil
	}
	ids := make([]string, 0, len(active))
	for id := range active {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	var b strings.Builder
	for _, id := range ids {
		c := active[id]
		fmt.Fprintf(&b, "• %s [%s]\n  write: %s\n  read: %s\n  local: %s\n",
			c.Instance, c.Status, strings.Join(c.Zones.Write, ", "), strings.Join(c.Zones.Read, ", "),
			strings.Join(c.Zones.Local, ", "))
		if c.Task != "" {
			fmt.Fprintf(&b, "  task: %s\n", c.Task)
		}
	}
	ctx.Infof("📦 Active claims:\n%s", b.String())
	return nil
}

func instanceProjectBase(ctx *ActionContext) (string, string, error) {
	if ctx.Session == "" {
		return "", "", ctx.Errorf("❌ /instance доступен только из topic материнской сессии.")
	}
	if strings.Contains(ctx.Session, "--") {
		return "", "", ctx.Errorf("❌ /instance нужно вызывать из mother-сессии, а не из экземпляра %q.", ctx.Session)
	}
	parent := ctx.Config.Sessions[ctx.Session]
	if parent == nil || parent.Path == "" {
		return "", "", ctx.Errorf("❌ У сессии %q нет path.", ctx.Session)
	}
	root, err := gitOutput(parent.Path, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", "", ctx.Errorf("❌ %s не git-репозиторий: %v", parent.Path, err)
	}
	base := filepath.Base(root)
	if strings.Contains(base, "--") {
		return "", "", ctx.Errorf("❌ %s выглядит как экземпляр; создавай из mother-репозитория.", root)
	}
	return base, root, nil
}

// actionInstanceNew — штатный путь: монотонный id i001, i002, … и запись
// в per-project registry. Ручной /instance create остаётся escape hatch.
func actionInstanceNew(ctx *ActionContext, ref string) error {
	_, err := instanceNew(ctx, ref, actorOf(ctx), "manual /instance", "")
	return err
}

func instanceNew(ctx *ActionContext, ref, actor, reason, requestID string) (instances.Instance, error) {
	return instanceNewWithZones(ctx, ref, actor, reason, requestID, instances.Zones{})
}

// instanceNewWithZones — общий путь для Telegram/CLI/hook: request → claim →
// create. Если claim проигран (запрос уже забрал worker), ждём терминального
// статуса.
func instanceNewWithZones(ctx *ActionContext, ref, actor, reason, requestID string, zones instances.Zones) (instances.Instance, error) {
	return instanceNewWithOptions(ctx, ref, actor, reason, requestID, zones, instanceCreateOptions{CreateTopic: true})
}

// instanceCreateOptions — внутренние переключатели создания экземпляра
// (slice 2): сейчас только topic. topic/stream/notify —
// независимые политики автоматизации.
type instanceCreateOptions struct {
	CreateTopic   bool
	Automation    string
	FinishPolicy  string
	Import        []string
	KeepOnFailure *bool
	MaxTokens     *int64
	ReusePolicy   string
	TaskHash      string
	MaxAgeHours   int
	MaxReuseRuns  int
	RetentionDays *int
	// Backend/Harness — явные ручки ребёнка (п4): пусто =
	// наследование parent.Backend/parent.Harness.
	Backend string
	Harness string
	// TaskText — явная задача ребёнка: попадает в
	// bootstrap-промпт («Задача: …»), перекрывая reason.
	TaskText string
}

func cloneBoolPtr(v *bool) *bool {
	if v == nil {
		return nil
	}
	c := *v
	return &c
}

func cloneInt64Ptr(v *int64) *int64 {
	if v == nil {
		return nil
	}
	c := *v
	return &c
}

func cloneIntPtr(v *int) *int {
	if v == nil {
		return nil
	}
	c := *v
	return &c
}

func instanceNewWithOptions(ctx *ActionContext, ref, actor, reason, requestID string, zones instances.Zones, opts instanceCreateOptions) (instances.Instance, error) {
	base, root, err := instanceProjectBase(ctx)
	if err != nil {
		return instances.Instance{}, err
	}
	if zones.CrossSession == "" {
		zones.CrossSession = ctx.Config.InstanceCrossSession()
	}
	zones.CrossSession = instances.NormalizeCrossSession(zones.CrossSession)
	parent := ctx.Config.Sessions[ctx.Session]
	svc := instances.NewService(paths.Home())
	id, err := svc.Request(instances.Request{
		Project:       base,
		ProjectPath:   root,
		Actor:         actor,
		Reason:        reason,
		Ref:           ref,
		RequestID:     requestID,
		ParentSession: ctx.Session,
		ParentPath:    parent.Path,
		Zones:         zones,
		CrossSession:  zones.CrossSession,
	})
	if err != nil {
		return instances.Instance{}, ctx.Errorf("❌ registry: %v", err)
	}
	ok, err := svc.Claim(base, id, 10*time.Minute)
	if err != nil {
		return instances.Instance{}, ctx.Errorf("❌ claim: %v", err)
	}
	if !ok {
		deadline := time.Now().Add(180 * time.Second)
		for time.Now().Before(deadline) {
			in, found, gerr := svc.Get(base, id)
			if gerr != nil {
				return instances.Instance{}, ctx.Errorf("❌ registry: %v", gerr)
			}
			if found && in.Status == instances.StatusActive {
				return *in, nil
			}
			if found && in.Status == instances.StatusFailed {
				return *in, ctx.Errorf("❌ экземпляр %s: %s", id, in.Error)
			}
			time.Sleep(500 * time.Millisecond)
		}
		return instances.Instance{}, ctx.Errorf("⏳ экземпляр %s создаётся дольше 180s; проверь /instance list", id)
	}

	ctx.Infof("📦 %s: создаю экземпляр %s (ref %s)", base, id, ref)
	in, createErr := createInstanceWithOptions(ctx, id, ref, reason, zones, opts)
	in.Actor = actor
	in.Reason = reason
	in.RequestID = requestID
	in.ParentSession = ctx.Session
	in.ParentPath = parent.Path
	in.Zones = zones
	in.CrossSession = zones.CrossSession
	if createErr != nil {
		if e := svc.RecordFailed(base, id, createErr.Error()); e != nil {
			ctx.Infof("⚠️ Экземпляр %s: failed-state не записан: %v", id, e)
		}
		return in, createErr
	}
	if e := svc.RecordCreated(base, in); e != nil {
		ctx.Infof("⚠️ Экземпляр %s: state не записан: %v", id, e)
	}
	return in, nil
}

func actorOf(ctx *ActionContext) string {
	if ctx.Source != "" {
		return string(ctx.Source)
	}
	return "telegram"
}

func actionInstanceCreate(ctx *ActionContext, name, ref string) error {
	_, err := createInstance(ctx, name, ref, "", instances.Zones{})
	return err
}

// createInstance — идемпотентное создание/довосстановление worktree, topic,
// сессии и tmux для уже выделенного id. Повторный вызов после частичного
// сбоя переиспользует существующие артефакты.
func createInstance(ctx *ActionContext, id, ref, task string, zones instances.Zones) (instances.Instance, error) {
	return createInstanceWithOptions(ctx, id, ref, task, zones, instanceCreateOptions{CreateTopic: true})
}

func createInstanceWithOptions(ctx *ActionContext, id, ref, task string, zones instances.Zones, opts instanceCreateOptions) (instances.Instance, error) {
	//: --task — первый промпт сессии; без него в task уходит
	// reason (легаси-поведение спавна сохранено).
	if opts.TaskText != "" {
		task = opts.TaskText
	}
	var out instances.Instance
	if ctx.Session == "" {
		return out, ctx.Errorf("❌ /instance доступен только из topic материнской сессии.")
	}
	if strings.Contains(ctx.Session, "--") {
		return out, ctx.Errorf("❌ /instance нужно вызывать из mother-сессии, а не из экземпляра %q.", ctx.Session)
	}
	if !instanceNameRE.MatchString(id) || strings.Contains(id, "--") {
		return out, ctx.Errorf("❌ Недопустимое имя %q: [A-Za-z0-9][A-Za-z0-9_-]{0,39}, без `--`.", id)
	}
	parent := ctx.Config.Sessions[ctx.Session]
	if parent == nil || parent.Path == "" {
		return out, ctx.Errorf("❌ У сессии %q нет path.", ctx.Session)
	}
	//: PARENT обязан быть claudecode — instance-механика
	// (merge/QA, панели, хуки) живёт в Claude-панелях. Harness самого
	// ребёнка при этом может отличаться (п4): opts.Harness.
	if h := sessionHarness(parent); h != "claudecode" {
		return out, ctx.Errorf("❌ /instance поддерживает только claudecode-родителя (harness=%q).", h)
	}
	// п4: явные ручки ребёнка. Фолбэки — parent; легаси-поведение
	// (наследование) сохранено при пустых значениях.
	childBackend := opts.Backend
	if childBackend == "" {
		childBackend = parent.Backend
	}
	childHarness := opts.Harness
	if childHarness == "" {
		childHarness = sessionHarness(parent)
	}
	switch childHarness {
	case "claudecode", "generic":
	case "opencode":
		return out, ctx.Errorf("❌ harness=opencode для instance-детей пока не поддерживается: opencode — server-режим без tmux-панели (bootstrap/наблюдение рассчитаны на pane).")
	default:
		return out, ctx.Errorf("❌ Недопустимый harness %q: claudecode | opencode | generic.", childHarness)
	}
	var childGenericProfile generic.Profile
	if childHarness == "generic" {
		// Профиль валидируем ДО побочных эффектов: без harness.generic
		// ребёнок не стартует — честная ошибка вместо осиротевшего worktree.
		p, err := genericProfile(ctx.Config)
		if err != nil {
			return out, ctx.Errorf("❌ harness=generic: %v", err)
		}
		childGenericProfile = p
	}
	root, err := gitOutput(parent.Path, "rev-parse", "--show-toplevel")
	if err != nil {
		return out, ctx.Errorf("❌ %s не git-репозиторий: %v", parent.Path, err)
	}
	base := filepath.Base(root)
	if strings.Contains(base, "--") {
		return out, ctx.Errorf("❌ %s выглядит как экземпляр; создавай из mother-репозитория.", root)
	}
	if hazards := instanceIsolationHazards(root); len(hazards) > 0 {
		return out, ctx.Errorf("❌ Экземпляр не создан: в tracked-конфигах есть absolute mother paths (%s). Почини их, иначе hook/MCP в worktree будут работать с mother.", strings.Join(hazards, ", "))
	}

	childName := base + "--" + id
	branch := "inst/" + id
	instancesDir := filepath.Join(filepath.Dir(root), "instances")
	dest := filepath.Join(instancesDir, childName)

	var childInfo *SessionInfo
	if existing := ctx.Config.Sessions[childName]; existing != nil {
		if existing.Path != "" && existing.Path != dest {
			return out, ctx.Errorf("❌ Сессия %q уже существует с другим path: %s", childName, existing.Path)
		}
		childInfo = existing
	}

	branchExists := false
	if _, err := gitOutput(root, "show-ref", "--verify", "--quiet", "refs/heads/"+branch); err == nil {
		branchExists = true
	}
	destExists := false
	if _, err := os.Stat(dest); err == nil {
		destExists = true
	}

	//: если создание провалится до saveConfig (чаще всего — 429 на
	// createForumTopic), созданный здесь worktree не должен пережить ошибку:
	// batch-спавн оставлял осиротевшие копии репозитория на диске. После
	// saveConfig worktree — дом сессии, его не трогаем даже при сбое tmux.
	registered := false
	if !destExists {
		defer func() {
			if !registered {
				cleanupFailedInstance(root, dest, branch, !branchExists)
			}
		}()
	}

	commit, _ := gitOutput(root, "rev-parse", "--short", ref)
	if branchExists {
		commit, _ = gitOutput(root, "rev-parse", "--short", branch)
	} else if _, err := gitOutput(root, "rev-parse", "--verify", "--quiet", ref+"^{commit}"); err != nil {
		return out, ctx.Errorf("❌ ref %q не найден: %v", ref, err)
	}
	dirty, _ := gitOutput(root, "status", "--porcelain")
	dirtyCount := 0
	if strings.TrimSpace(dirty) != "" {
		dirtyCount = len(strings.Split(strings.TrimSpace(dirty), "\n"))
	}

	if err := ensureInstanceGitExcludes(root); err != nil {
		logDebug("instance excludes: %v", err)
	}
	if err := ensureMotherMergeGuard(root); err != nil {
		logDebug("instance merge guard: %v", err)
	}

	openMode := ctx.Config.InstanceMode() == "open"
	if zones.CrossSession == "" {
		zones.CrossSession = ctx.Config.InstanceCrossSession()
	}
	zones.CrossSession = instances.NormalizeCrossSession(zones.CrossSession)
	if len(zones.Local) == 0 {
		zones.Local = append([]string{}, instances.DefaultLocalPaths...)
	}
	if len(zones.Read) == 0 && !openMode {
		// guarded sparse: без read-зон harness-код не попадёт в worktree.
		// open light-sparse и так включает всё; дефолты лишь перекрывали
		// бы heavy-excludes положительными паттернами.
		zones.Read = append([]string{}, instances.DefaultReadPaths...)
	}
	anchorRef := anchorRefFor(ref, branchExists, branch)
	if err := instances.ValidateNoTrackedControlPaths(root, anchorRef); err != nil {
		return out, ctx.Errorf("❌ %v", err)
	}

	// Контракт v1: claim пишется до worktree; пересечение write-зон
	// отклоняется, anchor-путь должен быть закоммичен.
	claimCreated := false
	success := false
	if len(zones.Write) > 0 || openMode {
		if len(zones.Write) > 0 {
			if err := instances.ValidateAnchors(root, anchorRef, zones.Write); err != nil {
				return out, ctx.Errorf("❌ claim anchor: %v", err)
			}
		}
		claimStore := instances.NewClaimStore(root)
		claim := instances.Claim{
			ContractVersion: instances.ContractVersion,
			Instance:        childName,
			Project:         base,
			ParentSession:   ctx.Session,
			Branch:          branch,
			Worktree:        dest,
			Task:            task,
			Zones:           zones,
			Exclusive:       len(zones.Write) > 0,
			Advisory:        openMode,
			Status:          instances.ClaimActive,
			BaseCommit:      commit,
			CrossSession:    zones.CrossSession,
			Owner:           actorOf(ctx),
		}
		if err := claimStore.Create(claim); err != nil {
			return out, ctx.Errorf("❌ claim: %v", err)
		}
		claimCreated = true
		defer func() {
			if claimCreated && !success {
				_ = claimStore.SetStatus(childName, instances.ClaimDeleted)
			}
		}()
	}

	if !destExists {
		if err := os.MkdirAll(instancesDir, 0o755); err != nil {
			return out, ctx.Errorf("❌ Не удалось создать %s: %v", instancesDir, err)
		}
		sparseDirs := sparseDirsForZones(root, anchorRef, zones)
		// v2 open: light-sparse — весь harness/content минус тяжёлые
		// каталоги/крупные tracked-файлы. `--full` отключает sparse.
		openSparse := openMode && !zones.Full
		zoneSparse := !openMode && !zones.Full && len(zones.Write) > 0 && len(sparseDirs) > 0
		useSparse := openSparse || zoneSparse
		if openSparse {
			ctx.Infof("⏳ Создаю light-sparse worktree %s (branch %s, ref %s; heavy исключён)…",
				dest, branch, ref)
		} else if zoneSparse {
			ctx.Infof("⏳ Создаю sparse worktree %s (branch %s, ref %s, zones=%s)…",
				dest, branch, ref, strings.Join(sparseDirs, ","))
		} else {
			ctx.Infof("⏳ Создаю worktree %s (branch %s, ref %s)…", dest, branch, ref)
		}
		noCheckout := []string{}
		if useSparse {
			noCheckout = append(noCheckout, "--no-checkout")
		}
		if branchExists {
			args := append([]string{"worktree", "add"}, noCheckout...)
			args = append(args, dest, branch)
			if _, err := gitOutput(root, args...); err != nil {
				return out, ctx.Errorf("❌ git worktree add: %v", err)
			}
		} else {
			args := append([]string{"worktree", "add"}, noCheckout...)
			args = append(args, dest, "-b", branch, ref)
			if _, err := gitOutput(root, args...); err != nil {
				return out, ctx.Errorf("❌ git worktree add: %v", err)
			}
		}
		if useSparse {
			initArgs := []string{"sparse-checkout", "init", "--cone"}
			if openSparse {
				initArgs = []string{"sparse-checkout", "init", "--no-cone"}
			}
			if _, err := gitOutput(dest, initArgs...); err != nil {
				return out, ctx.Errorf("❌ sparse init: %v", err)
			}
			var setArgs []string
			if openSparse {
				setArgs = append([]string{"sparse-checkout", "set", "--no-cone"},
					lightSparsePatterns(root, anchorRef, zones, &ctx.Config.Instance)...)
			} else {
				setArgs = append([]string{"sparse-checkout", "set"}, sparseDirs...)
			}
			if _, err := gitOutput(dest, setArgs...); err != nil {
				return out, ctx.Errorf("❌ sparse set: %v", err)
			}
			if _, err := gitOutput(dest, "checkout", "-q"); err != nil {
				return out, ctx.Errorf("❌ sparse checkout: %v", err)
			}
		}
	} else if !branchExists {
		return out, ctx.Errorf("❌ Путь %s существует, но ветка %s не найдена.", dest, branch)
	}
	if !destExists && !openMode {
		if err := isolateInstanceState(dest); err != nil {
			return out, ctx.Errorf("❌ instance state isolation: %v", err)
		}
	}
	if destExists {
		if _, err := gitOutput(dest, "rev-parse", "--is-inside-work-tree"); err != nil {
			return out, ctx.Errorf("❌ Путь %s существует, но это не git worktree: %v", dest, err)
		}
		if head, _ := gitOutput(dest, "rev-parse", "--abbrev-ref", "HEAD"); head != branch {
			return out, ctx.Errorf("❌ %s на ветке %s, ожидалась %s.", dest, head, branch)
		}
	}
	if err := installInstanceCommitHook(root, dest); err != nil {
		logDebug("instance commit hook %s: %v", childName, err)
		ctx.Infof("⚠️ commit hook не установлен: %v", err)
	}
	if openMode && !destExists {
		// Убираем унаследованный local-state до scaffold; сам skip-worktree
		// ставим после scaffold: пересоздание файла в sparse-worktree
		// сбрасывает skip-бит (проверено live).
		removeOpenInstanceLocalFiles(dest)
		//: vault проекта — это knowledge, а не пустой local-state.
		// Материализуем его из base-коммита до scaffold, иначе scaffold
		// подставит generic-шаблон v1 (schema {note}) и гейты упадут.
		if err := materializeInstanceVault(dest, commit, childName); err != nil {
			return out, ctx.Errorf("❌ instance vault из %s: %v", commit, err)
		}
	}
	instanceScaffold(dest)
	if openMode {
		// v2: local-state вне коммитов — skip-worktree + worktree-ignore,
		// без setup-коммита удаления (он опасен при merge). Resume не
		// стирает уже созданные ребёнком local-файлы.
		if err := ensureOpenInstanceLocalState(dest); err != nil {
			return out, ctx.Errorf("❌ instance local-state isolation: %v", err)
		}
	}

	topicID := int64(0)
	if childInfo != nil {
		topicID = childInfo.TopicID
	}
	if opts.CreateTopic && topicID == 0 {
		ctx.Infof("⏳ Создаю topic %s…", childName)
		topicID, err = instanceCreateTopic(ctx.Config, childName)
		if err != nil {
			ctx.Infof("⚠️ Topic не создан (%v); worktree %s откатывается", err, dest)
			return out, err
		}
	}
	if ctx.Config.Sessions == nil {
		ctx.Config.Sessions = map[string]*SessionInfo{}
	}
	if childInfo == nil {
		childInfo = &SessionInfo{TopicID: topicID, Path: dest, Backend: childBackend, Harness: childHarness}
		ctx.Config.Sessions[childName] = childInfo
	} else {
		childInfo.TopicID = topicID
		childInfo.Path = dest
		// Reuse-семантика: существующий ребёнок сохраняет свои
		// backend/harness — явные ручки применяются только к новому.
		if childInfo.Backend == "" {
			childInfo.Backend = childBackend
		}
		if childInfo.Harness == "" {
			childInfo.Harness = childHarness
		}
	}
	// (решение владельца): дети создаются с inbox force по
	// умолчанию — квитанции/задания parent'а доставляются в панель
	// немедленно, а не лежат в inbox до сводки lazy. Явное значение
	// (off/lazy/queue) не перетираем.
	if childInfo.InboxMode == "" {
		childInfo.InboxMode = inbox.ModeForce
	}
	//: контейнерный профиль наследуется — изоляция mother
	// не обходится ребёнком, который работал бы на хосте.
	inheritContainerProfile(childInfo, parent)
	if err := saveConfig(ctx.Config); err != nil {
		return out, ctx.Errorf("❌ Worktree: %s; topic: %d; но конфиг не сохранён: %v", dest, topicID, err)
	}
	registered = true
	requestLiveConfigReload()
	//: имя могло остаться с маркером «удаляется» от прошлого
	// delete (id переиспользован) — снимаем, иначе автостарт заблокирован.
	clearSessionDeleting(childName)

	instManifest := map[string]any{
		"project": base, "instance": id, "session": childName,
		"branch": branch, "base_ref": ref, "harness_rev": commit,
		"cwd": dest, "topic_id": topicID, "backend": childBackend,
		"harness":        childHarness,
		"parent_session": ctx.Session, "task": task, "reason": task,
		"zones": zones, "cross_session": zones.CrossSession,
	}
	if data, err := json.MarshalIndent(instManifest, "", "  "); err == nil {
		_ = os.WriteFile(filepath.Join(dest, instances.ManifestName), append(data, '\n'), 0o644)
	}

	startedTmux := false
	if !instanceTmuxAlive(sessionName(childName)) {
		ctx.Infof("⏳ Запускаю tmux %s…", childName)
		if err := instanceStartTmux(sessionName(childName), childName, dest, false); err != nil {
			ctx.InfoToTopicf(topicID, "❌ Worktree создан (%s), но tmux не стартовал: %v", dest, err)
			return out, err
		}
		if childHarness == "generic" {
			// п4: готовность generic CLI — по ready_regex профиля,
			// а не фиксированный sleep (стартовый диалог/trust у кодексов).
			if err := instanceWaitGenericReady(sessionName(childName), childGenericProfile); err != nil {
				ctx.InfoToTopicf(topicID, "❌ generic-панель %s не готова: %v", childName, err)
				return out, err
			}
		} else {
			time.Sleep(500 * time.Millisecond)
		}
		startedTmux = true
	}
	if instanceTmuxAlive(sessionName(childName)) {
		if err := instanceSendBootstrap(ctx, childName, dest, base, branch, ref, commit, task, childHarness); err != nil {
			logDebug("instance bootstrap %s: %v", childName, err)
			ctx.InfoToTopicf(topicID, "⚠️ bootstrap не отправлен: %v", err)
		}
		if startedTmux {
			ctx.InfoToTopicf(topicID, "🚀 Sub-harness '%s' запущен.\n\npath: %s\nbranch: %s\nbase: %s (%s)",
				childName, dest, branch, ref, commit)
		}
	} else {
		ctx.InfoToTopicf(topicID, "⚠️ Сессия создана, но tmux сразу умер. Проверь ~/bin/godpack.")
	}

	warn := ""
	if dirtyCount > 0 {
		warn = fmt.Sprintf("\n⚠️ В mother %d незакоммиченных изменений — они НЕ попали в worktree (создан от %s).", dirtyCount, ref)
	}
	ctx.Infof("✅ Sub-harness %q готов.\npath: %s\nbranch: %s\nbase: %s (%s)\ntopic: %d\nbackend: %s%s",
		childName, dest, branch, ref, commit, topicID, displayBackend(childBackend), warn)

	out = instances.Instance{
		ID: id, Child: childName, Branch: branch, Path: dest,
		BaseRef: ref, BaseCommit: commit, TopicID: topicID,
		Backend: childBackend, Status: instances.StatusActive,
		CreatedAt:     time.Now().UTC().Format(time.RFC3339),
		Zones:         zones,
		CrossSession:  zones.CrossSession,
		Automation:    opts.Automation,
		FinishPolicy:  opts.FinishPolicy,
		Import:        append([]string(nil), opts.Import...),
		KeepOnFailure: cloneBoolPtr(opts.KeepOnFailure),
		MaxTokens:     cloneInt64Ptr(opts.MaxTokens),
		ReusePolicy:   opts.ReusePolicy,
		TaskHash:      opts.TaskHash,
		LastHead:      commit,
		MaxAgeHours:   opts.MaxAgeHours,
		MaxReuseRuns:  opts.MaxReuseRuns,
		RetentionDays: cloneIntPtr(opts.RetentionDays),
	}
	if opts.Automation != "" {
		out.FinishState = instances.FinishAwaiting
	}
	success = true
	return out, nil
}

// cleanupFailedInstance removes a worktree (and a branch created by this
// call) after a spawn failed before the session was registered. Batch
// spawns used to leave orphan repo copies in instances/ when Telegram
// rate-limited createForumTopic.
func cleanupFailedInstance(root, dest, branch string, branchCreated bool) {
	if _, err := os.Stat(dest); err != nil {
		return
	}
	if _, err := gitOutput(root, "worktree", "remove", "--force", dest); err != nil {
		logDebug("instance cleanup: worktree remove %s: %v", dest, err)
		if rmErr := os.RemoveAll(dest); rmErr != nil {
			logDebug("instance cleanup: remove %s: %v", dest, rmErr)
		}
		if _, pruneErr := gitOutput(root, "worktree", "prune"); pruneErr != nil {
			logDebug("instance cleanup: worktree prune %s: %v", root, pruneErr)
		}
	}
	if branchCreated {
		if _, err := gitOutput(root, "branch", "-D", branch); err != nil {
			logDebug("instance cleanup: branch -D %s: %v", branch, err)
		}
	}
}

// instanceSendBootstrap отправляет ребёнку один автоматический стартовый
// prompt (кто он, задача, окружение, правила) и ставит marker, чтобы
// повторный create/рестарт не дублировал сообщение.
func instanceSendBootstrap(ctx *ActionContext, childName, dest, base, branch, ref, commit, task, harness string) error {
	marker := filepath.Join(dest, ".godpack", "bootstrap.done")
	if _, err := os.Stat(marker); err == nil {
		return nil
	}
	// Legacy child: bootstrap already sent under the old marker.
	if _, err := os.Stat(filepath.Join(dest, ".tgtmux", "bootstrap.done")); err == nil {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(marker), 0o755); err != nil {
		return err
	}
	// порция 2: канон godpack — в bootstrap-промпте инстанса
	// (маркер bootstrap.done гарантирует однократность; recipe-инстансы
	// получают канон здесь, а не в своём протоколе прогона).
	prompt := withSessionPreamble(instanceBootstrapPrompt(ctx, childName, dest, base, branch, ref, commit, task, harness))
	if err := instanceSendText(sessionName(childName), prompt); err != nil {
		return err
	}
	return os.WriteFile(marker, []byte(time.Now().UTC().Format(time.RFC3339)+"\n"), 0o644)
}

func instanceBootstrapPrompt(ctx *ActionContext, childName, dest, base, branch, ref, commit, task, harness string) string {
	t := strings.TrimSpace(task)
	switch t {
	case "", "manual /instance", "cli", "web":
		t = ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Ты — sub-harness %q проекта %q, созданный из mother-сессии %q.\n", childName, base, ctx.Session)
	if t != "" {
		fmt.Fprintf(&b, "\nЗадача: %s\n", t)
	} else {
		b.WriteString("\nЗадача не задана — инициализируйся, проверь окружение и дождись сообщения в этом topic.\n")
	}
	fmt.Fprintf(&b, "\nWorktree: %s\nbranch: %s\nbase: %s (%s)\n", dest, branch, ref, commit)
	// learn_to_ignore--i015 F1/F6: read-path к local-state mother и его
	// замороженность — иначе ребёнок видит пустые каталоги и не знает,
	// читать ли из base-коммита и насколько он свеж.
	fmt.Fprintf(&b, "Local-state mother (tickets/, vault/, inbox/, PAPERCUTS.md) в worktree пуст или твой собственный; читай снимок mother из base-коммита: `git show %s:<path>` (массово — `git archive %s <dirs>`). Снимок заморожен на этом sha: правки mother после создания экземпляра в него не попадают и не видны тебе.\n", commit, commit)
	if harness == "generic" {
		// п4: честное ограничение T0/T1 — без хуков/eventlog
		// наблюдение parent'а за этим ребёнком только через экран панели.
		b.WriteString("Harness: generic (T0/T1: без хуков/eventlog) — parent наблюдает за прогоном через /screen.\n")
	}
	b.WriteString("Правила: работай только в этом worktree; не создавай дочерних экземпляров; при завершении — итог в этом topic и сообщение parent.\n")
	b.WriteString("Общение с parent — через inbox/. Всё, что требует действия parent (merge-review, следующее задание, деплой, вопрос), оформляй как `kind: request` со `status: actual`; receipt/info — подтверждение/информация, не запрос действия. В force-режиме parent просыпается на любой новый файл, включая receipt/info. Формат — skill interproj (proto: 1). Merge-review также можно инициировать через `/instance merge`.\n")
	b.WriteString("Начни с проверки окружения: ")
	switch {
	case fileExists(filepath.Join(dest, "uv.lock")):
		b.WriteString("выполни `uv sync --locked`.")
	case fileExists(filepath.Join(dest, "requirements.txt")):
		b.WriteString("создай `.venv` и установи зависимости по README (`python3 -m venv .venv && .venv/bin/pip install -r requirements.txt`).")
	default:
		b.WriteString("следуй README/AGENTS.md проекта.")
	}
	b.WriteString("\n")
	if t != "" {
		b.WriteString("Приступай к задаче сейчас.\n")
	}
	return b.String()
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func anchorRefFor(ref string, branchExists bool, branch string) string {
	if branchExists {
		return branch
	}
	return ref
}

// sparseDirsForZones — каталоги для cone sparse-checkout из read+write зон.
// Файловые зоны превращаются в родительский каталог; root-файлы cone
// включает сам. Несуществующие зоны пропускаются.
func sparseDirsForZones(root, ref string, zones instances.Zones) []string {
	seen := map[string]bool{}
	var out []string
	var add func(string)
	add = func(z string) {
		n, err := instances.NormalizeZone(z)
		if err != nil || n == "" || seen[n] {
			return
		}
		typ, err := gitOutput(root, "cat-file", "-t", ref+":"+n)
		if err != nil {
			return
		}
		switch typ {
		case "tree":
			seen[n] = true
			out = append(out, n)
		case "blob":
			d := path.Dir(n)
			if d != "." {
				add(d)
			}
		}
	}
	for _, z := range zones.Write {
		add(z)
	}
	for _, z := range zones.Read {
		add(z)
	}
	sort.Strings(out)
	return out
}

// isolateInstanceState превращает свежий worktree в независимый экземпляр:
// удаляет унаследованные tracked inbox/tickets/memory/telegram_out/
// PAPERCUTS.md и коммитит удаление setup-коммитом (--no-verify: это не
// проектная работа в зоне). Пустые per-instance каталоги затем создаёт
// ensureProjectScaffold.
func isolateInstanceState(dest string) error {
	// --cached обязателен: в sparse-worktree local-файлы не чекаутятся, и
	// обычный `git rm` не трогает их index-записи (skip-worktree).
	args := []string{"rm", "-r", "--cached", "--sparse", "--ignore-unmatch"}
	args = append(args, instances.DefaultLocalPaths...)
	if _, err := gitOutput(dest, args...); err != nil {
		return err
	}
	for _, p := range instances.DefaultLocalPaths {
		_ = os.RemoveAll(filepath.Join(dest, p))
	}
	_, err := gitOutput(dest, "-c", "user.name=godpack", "-c", "user.email=godpack@localhost",
		"commit", "--no-verify", "-m", "godpack: isolate instance state (inbox/tickets/memory)")
	if err != nil && !strings.Contains(err.Error(), "nothing to commit") {
		return err
	}
	return nil
}

// ensureInstanceGitExcludes добавляет control-plane файлы в общий
// .git/info/exclude: auto_commit не должен стейджить manifest/markers,
// иначе commit-гейт будет блокировать каждый коммит вне write-зоны.
func ensureInstanceGitExcludes(root string) error {
	common, err := gitOutput(root, "rev-parse", "--git-common-dir")
	if err != nil {
		return err
	}
	if !filepath.IsAbs(common) {
		common = filepath.Join(root, common)
	}
	dir := filepath.Join(common, "info")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	p := filepath.Join(dir, "exclude")
	data, _ := os.ReadFile(p)
	s := string(data)
	var add []string
	for _, line := range []string{".godpack/", ".godpack-instance.json", ".tgtmux/", ".tgtmux-instance.json", "vault/.index/", "vault/.kg/"} {
		if !strings.Contains(s, line) {
			add = append(add, line)
		}
	}
	if len(add) == 0 {
		return nil
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	if s != "" && !strings.HasSuffix(s, "\n") {
		if _, err := f.WriteString("\n"); err != nil {
			return err
		}
	}
	if _, err := f.WriteString("# godpack control plane\n" + strings.Join(add, "\n") + "\n"); err != nil {
		return err
	}
	return nil
}

// installInstanceCommitHook ставит per-worktree core.hooksPath с
// pre-commit, который зовёт godpack hook-commit. Так auto_commit тоже
// проходит через контракт зон.
func installInstanceCommitHook(root, dest string) error {
	if _, err := gitOutput(root, "config", "extensions.worktreeConfig", "true"); err != nil {
		return err
	}
	common, err := gitOutput(dest, "rev-parse", "--git-common-dir")
	if err != nil {
		return err
	}
	if !filepath.IsAbs(common) {
		common = filepath.Join(dest, common)
	}
	// Hooks — в .git/godpack-hooks/<instance>, не в рабочем дереве:
	// их не закоммитит auto_commit и не увидит sparse-checkout.
	//: для container-родителя common dir пишется контейнером —
	// хук там = RCE на хосте при первом же commit. Кладём в host-owned
	// каталог (тот же, что подставляет git-sandbox в hooksPath).
	dir := filepath.Join(common, "godpack-hooks", filepath.Base(dest))
	if hostDir := gitHostHooksDir(currentConfig(), dest); hostDir != "" {
		dir = hostDir
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	script := "#!/bin/sh\nexec \"$HOME/bin/godpack\" hook-commit\n"
	if err := os.WriteFile(filepath.Join(dir, "pre-commit"), []byte(script), 0o755); err != nil {
		return err
	}
	_, err = gitOutput(dest, "config", "--worktree", "core.hooksPath", dir)
	return err
}

// instanceIsolationHazards returns tracked config files that still point at
// the mother repository by absolute path. Such a worktree would silently run
// the mother's hooks/MCP servers.
func instanceIsolationHazards(root string) []string {
	files := []string{".claude/settings.json", ".claude/settings.local.json", ".mcp.json"}
	var out []string
	for _, rel := range files {
		data, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			continue
		}
		if strings.Contains(string(data), root) {
			out = append(out, rel)
		}
	}
	return out
}

func displayBackend(b string) string {
	if b == "" {
		return "default"
	}
	return b
}

func gitOutput(dir string, args ...string) (string, error) {
	//: git в container-writable контуре (repo container-сессии и
	// worktree'ы её инстансов) — только с санитизацией: host-owned
	// hooksPath, fsmonitor off, filter.* перекрыты. Иначе checkout/
	// status/merge исполняют код контейнера на хосте. Для host-каталогов
	// flags пусты — семантика прежняя.
	flags := gitSandboxFlags(currentConfig(), dir)
	full := append([]string{"-C", dir}, flags...)
	full = append(full, args...)
	cmd := exec.Command("git", full...)
	if len(flags) > 0 {
		cmd.Env = append(os.Environ(), gitSandboxEnv...)
	}
	out, err := cmd.CombinedOutput()
	s := strings.TrimSpace(string(out))
	if err != nil {
		if s != "" {
			return "", fmt.Errorf("%v: %s", err, s)
		}
		return "", err
	}
	return s, nil
}
