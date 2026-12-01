package main

// instance_merge.go — /instance merge из topic ребёнка (
//). По умолчанию merge не автоматизирован: ребёнок отправляет
// parent-сессии задачу на review diff, и родитель сам решает, что взять.
// Автоматический whole-branch merge остаётся opt-in (instance.merge_mode=auto
// или флаг --auto).

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/MaximShalankin/godpack/internal/eventlog"
	"github.com/MaximShalankin/godpack/internal/instances"
	"github.com/MaximShalankin/godpack/internal/paths"
)

type mergeMode string

const (
	mergeModeParent mergeMode = "parent"
	mergeModeAuto   mergeMode = "auto"
)

// deliverInstanceReview — шов для тестов (в проде — deliverUserText).
var deliverInstanceReview = deliverUserText

func actionInstanceMerge(ctx *ActionContext, args string) error {
	if ctx.Session == "" || !strings.Contains(ctx.Session, "--") {
		return ctx.Errorf("❌ /instance merge доступен только из topic ребёнка (project--iNNN)")
	}
	if ctx.Config == nil {
		return ctx.Errorf("❌ config не загружен")
	}
	force, noQA, auto, review, resend := false, false, false, false, false
	for _, f := range strings.Fields(args) {
		switch f {
		case "--auto":
			auto = true
		case "--review":
			review = true
		case "--force":
			force = true
		case "--no-qa":
			noQA = true
		case "--resend":
			resend = true
		default:
			return ctx.Errorf("❌ неизвестный флаг %q; usage: /instance merge [--auto|--review] [--force] [--no-qa] [--resend]", f)
		}
	}
	if auto && review {
		return ctx.Errorf("❌ --auto и --review взаимоисключающие")
	}
	mode := mergeModeParent
	if auto {
		mode = mergeModeAuto
	} else if !review && ctx.Config.InstanceMergeMode() == string(mergeModeAuto) {
		mode = mergeModeAuto
	}
	if mode == mergeModeParent && (force || noQA) {
		return ctx.Errorf("❌ --force/--no-qa имеют смысл только для --auto; в parent-review QA и merge решает родитель")
	}
	if mode == mergeModeAuto && resend {
		return ctx.Errorf("❌ --resend имеет смысл только для parent-review")
	}
	if mode == mergeModeAuto {
		return startAutoMerge(ctx, force, noQA)
	}
	return requestParentMergeReview(ctx, resend)
}

// startAutoMerge — старое поведение: автоматический whole-branch
// merge, QA, harvest и удаление ребёнка. Только opt-in.
func startAutoMerge(ctx *ActionContext, force, noQA bool) error {
	base := strings.SplitN(ctx.Session, "--", 2)[0]
	if ctx.Config.Sessions[base] == nil {
		return ctx.Errorf("❌ parent-сессия %q не найдена", base)
	}
	c := *ctx
	ctx.Infof("⏳ merge %s → %s (auto): QA → git merge → QA → harvest → удаление", ctx.Session, base)
	go func() {
		if err := mergeInstance(&c, force, noQA); err != nil {
			c.Infof("❌ merge: %v", err)
			// Fire-and-forget ошибка не должна оставлять registry в
			// finish_state=merging навсегда: иначе automationWaitingChild
			// блокирует все следующие прогоны этой автоматики.
			if _, id, ok := splitChildSession(c.Session); ok {
				svc := instances.NewService(paths.Home())
				if in, found, _ := svc.Get(base, id); found && in != nil {
					_, _ = writeInstanceTrace(*in, base, err.Error(), true)
				}
				_ = svc.RecordFinishState(base, id, instances.FinishFailed, err.Error())
				automationNotifyParent(c.Config, base,
					fmt.Sprintf("❌ %s: auto merge failed: %v", c.Session, err))
			}
			return
		}
		// Провайдер ставит merging до старта goroutine; фиксируем завершение.
		if _, id, ok := splitChildSession(c.Session); ok {
			_ = instances.NewService(paths.Home()).RecordFinishState(base, id, instances.FinishDone, "")
		}
	}()
	return nil
}

// mergeReviewSnapshot — данные, которые parent получает для решения о merge.
type mergeReviewSnapshot struct {
	Instance     string
	Base         string
	ParentPath   string
	ChildPath    string
	ParentHead   string
	ParentBranch string
	ChildBranch  string
	ChildHead    string
	MergeBase    string
	Ahead        int
	Behind       int
	Commits      []string
	Stat         []string
	ParentState  []string
	ChildState   []string
	Knowledge    []harvestFile // vault/tickets local-state ребёнка
	KnowStats    knowledgeStats
	KnowBaseline bool
	ParentMerge  bool
	ChildMissing bool
}

// requestParentMergeReview — дефолтный путь: не трогать git, а
// отправить родительской сессии самодостаточный prompt с diff-контекстом.
func requestParentMergeReview(ctx *ActionContext, resend bool) error {
	childSession := ctx.Session
	base := strings.SplitN(childSession, "--", 2)[0]
	parent := ctx.Config.Sessions[base]
	if parent == nil || parent.Path == "" {
		return ctx.Errorf("❌ parent-сессия %q не найдена или без path", base)
	}
	snap, err := collectMergeReview(ctx, childSession, base)
	if err != nil {
		return err
	}
	if !resend {
		if marker, ok := readMergeRequestMarker(snap.ChildPath); ok {
			ctx.Infof("ℹ️ merge review уже отправлен родителю %s %s; повтор — /instance merge --resend",
				base, marker.SentAt)
			return nil
		}
	}

	// AskUserQuestion: deliverUserText трактует текст как ответ. Нельзя
	// подсунуть merge-задачу вместо ответа — ждём, пока parent ответит.
	answerMarker := paths.RunFileFor(base, "godpack-answering-"+base)
	if _, err := os.Stat(answerMarker); err == nil {
		if isAnsweringMarkerStale(answerMarker) {
			cleanupStaleAnsweringMarker(base)
		} else {
			return ctx.Errorf("❌ parent %s сейчас ждёт ответа на AskUserQuestion; ответь в parent topic и повтори /instance merge", base)
		}
	}

	prompt := formatMergeReviewPrompt(snap)
	ctx.Infof("⏳ merge review %s → %s: отправляю задачу родителю (diff: %d коммитов, %d файлов)",
		snap.Instance, base, snap.Ahead, len(snap.Stat))
	c := *ctx
	go func() {
		notify := func(text string) {
			if parent.TopicID != 0 {
				c.InfoToTopicf(parent.TopicID, "%s", text)
			}
		}
		res, derr := deliverInstanceReview(c.Config, base, prompt, eventlog.SourceSystem, notify)
		if derr != nil {
			c.Infof("❌ merge review не доставлен родителю %s: %v", base, derr)
			return
		}
		if snap.ChildPath != "" {
			if err := writeMergeRequestMarker(snap.ChildPath, mergeRequestMarker{
				Instance: snap.Instance,
				Parent:   base,
				SentAt:   time.Now().UTC().Format(time.RFC3339),
			}); err != nil {
				logDebug("instance merge: marker: %v", err)
			}
		}
		appendSessionEvent(childSession, eventlog.Event{
			Source: eventlog.SourceSystem,
			Type:   eventlog.TypeSystem,
			Role:   eventlog.RoleSystem,
			Text:   "merge review → " + base,
			Meta: map[string]any{
				"kind":     "instance_merge_review",
				"instance": snap.Instance,
				"parent":   base,
			},
		})
		started := ""
		if res.AutoStarted {
			started = " (parent auto-started)"
		}
		c.Infof("✅ Merge review отправлен родителю %s%s. Автоматический merge не выполнялся; ребёнок остаётся до решения родителя.", base, started)
		if parent.TopicID != 0 {
			c.InfoToTopicf(parent.TopicID, "🔀 %s просит merge: изучи diff и реши, что взять (автоматический merge отключён)", snap.Instance)
		}
	}()
	return nil
}

func collectMergeReview(ctx *ActionContext, childSession, base string) (mergeReviewSnapshot, error) {
	var snap mergeReviewSnapshot
	parentCtx := *ctx
	parentCtx.Session = base
	pgBase, _, id, instance, childPath, err := resolveInstanceTarget(&parentCtx, childSession)
	if err != nil {
		return snap, err
	}
	if pgBase != base {
		return snap, ctx.Errorf("❌ instance project %q не совпадает с parent %q", pgBase, base)
	}
	parent := ctx.Config.Sessions[base]
	if parent == nil || parent.Path == "" {
		return snap, ctx.Errorf("❌ parent-сессия %q не найдена или без path", base)
	}
	parentPath := parent.Path
	childBranch := "inst/" + id

	snap = mergeReviewSnapshot{
		Instance:     instance,
		Base:         base,
		ParentPath:   parentPath,
		ChildPath:    childPath,
		ParentBranch: "(detached)",
		ChildBranch:  childBranch,
	}
	if _, err := gitOutput(parentPath, "rev-parse", "--verify", "--quiet", "refs/heads/"+childBranch); err != nil {
		return snap, ctx.Errorf("❌ ветка %s не найдена", childBranch)
	}
	if br, err := gitOutput(parentPath, "symbolic-ref", "--short", "HEAD"); err == nil && strings.TrimSpace(br) != "" {
		snap.ParentBranch = strings.TrimSpace(br)
	}
	if head, err := gitOutput(parentPath, "rev-parse", "--short", childBranch); err == nil {
		snap.ChildHead = strings.TrimSpace(head)
	}
	if baseRev, err := gitOutput(parentPath, "merge-base", "HEAD", childBranch); err == nil {
		snap.MergeBase = strings.TrimSpace(baseRev)
	} else {
		return snap, ctx.Errorf("❌ нет общего предка parent/%s и %s", snap.ParentBranch, childBranch)
	}
	if head, err := gitOutput(parentPath, "rev-parse", "--short", "HEAD"); err == nil {
		snap.ParentHead = strings.TrimSpace(head)
	}
	snap.Ahead = gitCount(parentPath, snap.MergeBase+".."+childBranch)
	snap.Behind = gitCount(parentPath, childBranch+"..HEAD")
	if lines, err := gitLines(parentPath, "log", "--no-decorate", "--format=%h %s", "-n", "60", snap.MergeBase+".."+childBranch); err == nil {
		snap.Commits = lines
	}
	if lines, err := gitLines(parentPath, "diff", "--stat", snap.MergeBase+".."+childBranch); err == nil {
		snap.Stat = lines
	}
	snap.ParentMerge = gitRefExists(parentPath, "MERGE_HEAD")
	snap.ParentState = filterReviewStatus(gitStatusLines(parentPath))
	if _, err := os.Stat(childPath); err != nil {
		snap.ChildMissing = true
	} else {
		if ctx.Config.InstanceMode() == "open" {
			if err := ensureOpenInstanceLocalState(childPath); err != nil {
				logDebug("instance merge review: local-state isolation: %v", err)
			}
		}
		snap.ChildState = filterReviewStatus(gitStatusLines(childPath))
		// Knowledge ребёнка — вне ветки; показываем new/modified,
		// inherited (копии parent) считаем отдельно.
		snap.Knowledge = collectHarvestFiles(childPath, knowledgeLocalPaths)
		snap.KnowStats, snap.KnowBaseline = classifyKnowledgeFiles(childPath, snap.MergeBase, snap.Knowledge)
	}
	return snap, nil
}

// filterReviewStatus убирает из dirty-статуса godpack-generated артефакты:
// harvest/ (архив предыдущих экземпляров), .mcp.json и кэши тестов. Они не
// должны блокировать review/merge и создавать ложное «parent dirty».
func filterReviewStatus(lines []string) []string {
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		if len(line) < 3 || !strings.HasPrefix(line, "?? ") {
			out = append(out, line)
			continue
		}
		p := strings.TrimSpace(line[3:])
		if p == ".mcp.json" || strings.HasPrefix(p, "harvest/") ||
			strings.HasPrefix(p, ".godpack/") ||
			strings.HasPrefix(p, ".pytest_cache/") ||
			strings.HasPrefix(p, ".mypy_cache/") ||
			filepath.Base(p) == ".DS_Store" {
			continue
		}
		out = append(out, line)
	}
	return out
}

// reviewStatusText — porcelain-статус без generated-артефактов, для
// dirty-проверок merge: harvest/, .mcp.json и кэши не должны блокировать
// merge (тот же фильтр, что в review-снапшоте).
func reviewStatusText(status string) string {
	lines := make([]string, 0, 8)
	for _, line := range strings.Split(status, "\n") {
		if strings.TrimSpace(line) != "" {
			lines = append(lines, line)
		}
	}
	return strings.Join(filterReviewStatus(lines), "\n")
}

func gitCount(dir, revRange string) int {
	out, err := gitOutput(dir, "rev-list", "--count", revRange)
	if err != nil {
		return 0
	}
	n, _ := strconv.Atoi(strings.TrimSpace(out))
	return n
}

func gitRefExists(dir, ref string) bool {
	_, err := gitOutput(dir, "rev-parse", "--verify", "--quiet", ref)
	return err == nil
}

func gitLines(dir string, args ...string) ([]string, error) {
	out, err := gitOutput(dir, args...)
	if err != nil {
		return nil, err
	}
	out = strings.TrimRight(out, "\n")
	if out == "" {
		return nil, nil
	}
	return strings.Split(out, "\n"), nil
}

func gitStatusLines(dir string) []string {
	lines, _ := gitLines(dir, "status", "--porcelain")
	return lines
}

func formatMergeReviewPrompt(snap mergeReviewSnapshot) string {
	var b strings.Builder
	fmt.Fprintf(&b, "🔀 Merge review: sub-harness %s\n\n", snap.Instance)
	fmt.Fprintf(&b, "Ребёнок %s просит слить его работу в родителя. Автоматический merge отключён (instance.merge_mode=parent): решение, что именно взять, принимаешь ты — родительская сессия %s.\n\n", snap.Instance, snap.Base)
	b.WriteString("Контекст:\n")
	fmt.Fprintf(&b, "- parent: %s (branch %s, HEAD %s)\n", snap.ParentPath, snap.ParentBranch, snap.ParentHead)
	fmt.Fprintf(&b, "- child worktree: %s\n", snap.ChildPath)
	fmt.Fprintf(&b, "- child branch: %s (%s)\n", snap.ChildBranch, snap.ChildHead)
	fmt.Fprintf(&b, "- merge-base: %s\n", snap.MergeBase)
	fmt.Fprintf(&b, "- commits ahead: %d; parent commits since base: %d\n", snap.Ahead, snap.Behind)
	fmt.Fprintf(&b, "- parent worktree: %s\n", reviewState(snap.ParentState, snap.ParentMerge))
	fmt.Fprintf(&b, "- child worktree: %s\n", reviewChildState(snap))
	writeStatusDetails(&b, "parent status", snap.ParentState)
	writeStatusDetails(&b, "child status (не в ветке)", snap.ChildState)
	writeKnowledgeReview(&b, snap)

	b.WriteString("\nКоммиты ребёнка:\n")
	if len(snap.Commits) == 0 {
		b.WriteString("  (нет коммитов сверх merge-base)\n")
	} else {
		for _, line := range snap.Commits {
			fmt.Fprintf(&b, "  %s\n", line)
		}
		if snap.Ahead > len(snap.Commits) {
			fmt.Fprintf(&b, "  … ещё %d коммитов (см. git log)\n", snap.Ahead-len(snap.Commits))
		}
	}
	b.WriteString("\nИзменённые файлы (diff --stat):\n")
	if len(snap.Stat) == 0 {
		b.WriteString("  (изменений нет)\n")
	} else {
		for _, line := range snap.Stat {
			fmt.Fprintf(&b, "  %s\n", line)
		}
	}

	qp := shellQuotePath(snap.ParentPath)
	id := strings.TrimPrefix(snap.Instance, snap.Base+"--")
	fmt.Fprintf(&b, "\nЧто сделать:\n")
	fmt.Fprintf(&b, "1. Изучи diff: `git -C %s diff %s..%s`; открой нужные файлы. Незакоммиченные изменения ребёнка в ветку не входят — если они важны, смотри их в child worktree.\n", qp, snap.MergeBase, snap.ChildBranch)
	b.WriteString("2. Реши по knowledge (секция «Knowledge ребёнка» выше): импортировать new/modified в vault/tickets родителя или оставить только в архиве. Импорт возможен только ДО finish, пока worktree жив.\n")
	b.WriteString("3. Реши, что родителю действительно нужно из кода:\n")
	fmt.Fprintf(&b, "   - всё: `git -C %s merge --no-ff %s -m \"Merge sub-harness %s\"`\n", qp, snap.ChildBranch, snap.Instance)
	b.WriteString("   - часть: cherry-pick нужных коммитов или перенос конкретных файлов + commit\n")
	b.WriteString("   - ничего: не меняй parent\n")
	b.WriteString("4. После изменений прогони тесты/QA родителя (см. AGENTS.md проекта).\n")
	fmt.Fprintf(&b, "5. Закрой ребёнка после решения: `godpack instance finish %s --cwd %s --import vault,tickets` (если решил импортировать knowledge; `--import all` — vault+tickets) — команда импортирует knowledge до удаления worktree, прогонит QA в parent (integration gate), сделает harvest/archive и удалит worktree/tmux/session. Если knowledge не нужен, вызывай finish без `--import`. Если QA parent уже прогнан и повтор не нужен, добавь `--no-qa`. Если решил ничего не брать — используй `godpack instance delete %s --cwd %s` (registry=deleted), иначе ребёнок останется.\n",
		id, qp, id, qp)
	b.WriteString("6. Сначала коротко отчитайся пользователю: что берёшь/не берёшь и почему. Git-изменения выполняй после его подтверждения, если он уже не дал явного разрешения.\n")
	b.WriteString("\nОграничения:\n")
	b.WriteString("- не делай merge при незавершённом merge; если parent dirty — проверь, что изменения не пересекаются с веткой (harvest/, .mcp.json и кэши в статусе не учитываются);\n")
	b.WriteString("- если child worktree dirty — незакоммиченные файлы не войдут в merge и могут потеряться при finish; сначала разберись с ними (попроси ребёнка закоммитить/перенеси вручную), `--force` не сохраняет произвольные файлы;\n")
	b.WriteString("- не убивай процессы других экземпляров;\n")
	b.WriteString("- local-state ребёнка (inbox/tickets/memory/vault/telegram_out) в ветку не входит; унаследованные копии parent не импортируются, new/modified — только по явному решению через `--import`; archive tag `archive/inst/<id>` сохраняет ветку после finish.\n")
	if snap.ParentMerge {
		b.WriteString("\n⚠️ В parent уже идёт незавершённый merge — сначала заверши или сделай `git merge --abort`.\n")
	}
	return b.String()
}

// writeKnowledgeReview — секция prompt: что ребёнок сделал в local-state
// knowledge и как это импортировать. Inherited-копии parent
// не перечисляются построчно — только счётчиком.
func writeKnowledgeReview(b *strings.Builder, snap mergeReviewSnapshot) {
	b.WriteString("\nKnowledge ребёнка (local-state; в ветку не входит):\n")
	if snap.ChildMissing {
		b.WriteString("  (child worktree отсутствует — смотри harvest/<instance>/local-state/)\n")
		return
	}
	if !snap.KnowBaseline {
		b.WriteString("  ⚠️ baseline недоступен — состав knowledge не определён; импорт отключён.\n")
	} else {
		lines := knowledgeInventoryLines(snap.Knowledge, 15)
		if len(lines) == 0 {
			b.WriteString("  (новых/изменённых knowledge-файлов нет)\n")
		} else {
			for _, line := range lines {
				b.WriteString(line + "\n")
			}
		}
	}
	if snap.KnowStats.Inherited > 0 {
		fmt.Fprintf(b, "  унаследованные копии parent: %d (не импортируются)\n", snap.KnowStats.Inherited)
	}
	if snap.KnowBaseline && snap.KnowStats.importable() > 0 {
		id := strings.TrimPrefix(snap.Instance, snap.Base+"--")
		qp := shellQuotePath(snap.ParentPath)
		b.WriteString("  Импорт — только по твоему решению и ДО finish (worktree удаляется):\n")
		fmt.Fprintf(b, "    godpack instance harvest %s --import vault,tickets --cwd %s\n", id, qp)
		fmt.Fprintf(b, "    или одной командой: godpack instance finish %s --import vault,tickets --cwd %s\n", id, qp)
		b.WriteString("  Без импорта knowledge останется только в harvest/<instance>/local-state/ (архив, не в базе знаний).\n")
	}
}

func writeStatusDetails(b *strings.Builder, label string, lines []string) {
	if len(lines) == 0 {
		return
	}
	fmt.Fprintf(b, "  %s:\n", label)
	limit := 12
	for i, line := range lines {
		if i >= limit {
			fmt.Fprintf(b, "    … ещё %d\n", len(lines)-limit)
			break
		}
		fmt.Fprintf(b, "    %s\n", line)
	}
}

func reviewState(state []string, merge bool) string {
	s := "clean"
	if len(state) > 0 {
		s = fmt.Sprintf("dirty (%d файлов)", len(state))
	}
	if merge {
		s += ", идёт MERGE"
	}
	return s
}

func reviewChildState(snap mergeReviewSnapshot) string {
	if snap.ChildMissing {
		return "missing (ветка есть, worktree нет)"
	}
	state := "clean"
	if len(snap.ChildState) > 0 {
		state = fmt.Sprintf("dirty (%d файлов, не в ветке)", len(snap.ChildState))
	}
	return state
}

func shellQuotePath(p string) string {
	return "'" + strings.ReplaceAll(p, "'", `'\''`) + "'"
}

type mergeRequestMarker struct {
	Instance string `json:"instance"`
	Parent   string `json:"parent"`
	SentAt   string `json:"sent_at"`
}

func mergeRequestMarkerPath(childPath string) (string, error) {
	dir, err := gitOutput(childPath, "rev-parse", "--git-dir")
	if err != nil {
		return "", err
	}
	dir = strings.TrimSpace(dir)
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(childPath, dir)
	}
	return filepath.Join(dir, "godpack-merge-request.json"), nil
}

func readMergeRequestMarker(childPath string) (mergeRequestMarker, bool) {
	var m mergeRequestMarker
	path, err := mergeRequestMarkerPath(childPath)
	if err != nil {
		return m, false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return m, false
	}
	if json.Unmarshal(data, &m) != nil || m.SentAt == "" {
		return m, false
	}
	return m, true
}

func writeMergeRequestMarker(childPath string, m mergeRequestMarker) error {
	path, err := mergeRequestMarkerPath(childPath)
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0o644)
}

// mergeInstance — автоматический whole-branch merge (opt-in).
func mergeInstance(ctx *ActionContext, force, noQA bool) error {
	childSession := ctx.Session
	base := strings.SplitN(childSession, "--", 2)[0]
	parent := ctx.Config.Sessions[base]
	if parent == nil || parent.Path == "" {
		return ctx.Errorf("❌ parent-сессия %q не найдена", base)
	}

	parentCtx := *ctx
	parentCtx.Session = base
	pgBase, root, id, instance, childPath, err := resolveInstanceTarget(&parentCtx, childSession)
	if err != nil {
		return err
	}
	if pgBase != base {
		return ctx.Errorf("❌ instance project %q не совпадает с parent %q", pgBase, base)
	}
	if _, err := os.Stat(childPath); err != nil {
		return ctx.Errorf("❌ child worktree %s не найден: %v", childPath, err)
	}
	parentPath := parent.Path

	if ctx.Config.InstanceMode() != "open" && !force {
		return ctx.Errorf("❌ guarded mode: whole-branch merge запрещён; используй change-unit promote или --force")
	}

	// Local-state ребёнка не должен блокировать merge; он не коммитится.
	if ctx.Config.InstanceMode() == "open" {
		if err := ensureOpenInstanceLocalState(childPath); err != nil {
			logDebug("instance merge: local-state isolation: %v", err)
		}
	}
	if !force {
		if st, _ := gitOutput(childPath, "status", "--porcelain"); reviewStatusText(st) != "" {
			return ctx.Errorf("❌ child worktree dirty:\n%s\ncommit/release или /instance merge --force", reviewStatusText(st))
		}
	}
	if st, _ := gitOutput(parentPath, "status", "--porcelain"); reviewStatusText(st) != "" {
		return ctx.Errorf("❌ parent worktree dirty:\n%s\nпочисти parent перед merge", reviewStatusText(st))
	}
	if _, err := gitOutput(parentPath, "rev-parse", "--verify", "--quiet", "MERGE_HEAD"); err == nil {
		return ctx.Errorf("❌ в parent идёт незавершённый merge; заверши/abort сначала")
	}
	branch, err := gitOutput(parentPath, "symbolic-ref", "--short", "HEAD")
	if err != nil || strings.TrimSpace(branch) == "" {
		return ctx.Errorf("❌ parent не на branch (detached HEAD); merge невозможен")
	}
	branch = strings.TrimSpace(branch)
	childBranch := "inst/" + id
	if _, err := gitOutput(parentPath, "rev-parse", "--verify", "--quiet", "refs/heads/"+childBranch); err != nil {
		return ctx.Errorf("❌ ветка %s не найдена", childBranch)
	}
	if !force && tmuxSessionExists(sessionName(base)) && isClaudeBusy(base) {
		return ctx.Errorf("❌ parent %s busy; дождись/останови или --force", base)
	}

	// QA ребёнка — advisory: в sub-instance часть тестов ожидаемо падает
	// из-за изолированного vault. Интеграционный арбитр — QA parent после
	// merge (ниже).
	if !noQA {
		res, qerr := runInstanceQA(&parentCtx, instance)
		if qerr != nil {
			return qerr
		}
		if !res.Skipped && !res.Passed {
			ctx.Infof("⚠️ QA ребёнка не пройден (exit %d) — это ожидаемо для sub-instance; решает parent QA\nreport: %s", res.ExitCode, res.Report)
		}
	}

	mergeCommit := ""
	if _, aerr := gitOutput(parentPath, "merge-base", "--is-ancestor", childBranch, "HEAD"); aerr == nil {
		ctx.Infof("ℹ️ %s уже содержится в %s; merge пропущен", childBranch, branch)
		mergeCommit, _ = gitOutput(parentPath, "rev-parse", "--short", "HEAD")
	} else {
		msg := fmt.Sprintf("Merge sub-harness %s into %s", instance, branch)
		ctx.Infof("⏳ git merge --no-ff %s в %s…", childBranch, branch)
		mergeArgs := []string{"merge", "--no-ff"}
		if force {
			mergeArgs = append(mergeArgs, "--no-verify")
		}
		mergeArgs = append(mergeArgs, childBranch, "-m", msg)
		if _, merr := gitOutput(parentPath, mergeArgs...); merr != nil {
			conflict, _ := gitOutput(parentPath, "status", "--porcelain")
			_, _ = gitOutput(parentPath, "merge", "--abort")
			return ctx.Errorf("❌ merge conflict; parent возвращён в исходное состояние; child сохранён:\n%s\n%v", conflict, merr)
		}
		mergeCommit, _ = gitOutput(parentPath, "rev-parse", "--short", "HEAD")
	}
	ctx.InfoToTopicf(parent.TopicID, "🔀 %s merged into %s (%s)", instance, branch, mergeCommit)

	// QA parent после merge: тесты — арбитр интеграции.
	if !noQA {
		parentReport := filepath.Join(root, "harvest", instance, "qa-parent-report.md")
		pres, qerr := runQAInDir(&parentCtx, parentPath, parentReport, instance+" (parent)", base)
		if qerr != nil {
			return qerr
		}
		if !pres.Skipped && !pres.Passed {
			return ctx.Errorf("❌ QA parent не пройден после merge %s; child сохранён, parent оставлен с merge-коммитом\nreport: %s", mergeCommit, pres.Report)
		}
	}

	if err := finishInstanceWithOptions(&parentCtx, instance, instances.ClaimMerged, force, true); err != nil {
		return ctx.Errorf("❌ merge %s выполнен, но finish child: %v", mergeCommit, err)
	}
	// Final deletion confirmation отправляет сам finish — последним
	// сообщением; здесь больше ничего не пишем.
	return nil
}
