package hooks

// pretool_pipeline_test.go — регресс-тесты: enforcement без
// Telegram (сессия без топика), deny до tool-событий, warn без
// топика не уходит в группу, cwd-fallback (policy-only) и resolve=miss.

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tconfig "github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/contracts"
	"github.com/MaximShalankin/godpack/internal/eventlog"
	"github.com/MaximShalankin/godpack/internal/instances"
)

// pipelineHome — изоляция data-root: аудит pipeline'а пишется через
// eventlog.Default() в $GODPACK_HOME/.godpack-logs.
func pipelineHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GODPACK_HOME", home)
	t.Setenv("TGTMUX_HOME", home)
	return home
}

// contractsOff — пинит фолбэк-ветку валидатора (как в main-тестах inbox):
// встроенные проверки целиком, без зависимости от установленного vault-core.
func contractsOff(t *testing.T) {
	t.Helper()
	old := contracts.BinResolver
	contracts.BinResolver = func() (string, error) { return "", errors.New("vault-core off (test)") }
	t.Cleanup(func() { contracts.BinResolver = old })
}

// captureSeams — перехват швов, через которые хук мог бы оставить след
// (пины tool_start, события tool_started, Telegram-уведомления).
func captureSeams(t *testing.T) (pins *[]string, events *[]string, notifies *[]int64) {
	t.Helper()
	pins = &[]string{}
	events = &[]string{}
	notifies = &[]int64{}
	oldEmit, oldAppend, oldAppendU, oldNotify := EmitPin, AppendEvent, AppendEventUnique, NotifyAsync
	EmitPin = func(_ *tconfig.Config, ev PinEvent) { *pins = append(*pins, ev.Event) }
	AppendEvent = func(session string, ev eventlog.Event) { *events = append(*events, string(ev.Type)) }
	AppendEventUnique = func(session string, ev eventlog.Event) { *events = append(*events, string(ev.Type)) }
	NotifyAsync = func(_ *tconfig.Config, chatID, threadID int64, text, dedup string) error {
		*notifies = append(*notifies, threadID)
		return nil
	}
	t.Cleanup(func() {
		EmitPin, AppendEvent, AppendEventUnique, NotifyAsync = oldEmit, oldAppend, oldAppendU, oldNotify
	})
	return pins, events, notifies
}

// auditLog — склейка всех jsonl аудита из изолированного home.
func auditLog(t *testing.T, home string) string {
	t.Helper()
	dir := filepath.Join(home, ".godpack-logs", "events")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	var b strings.Builder
	for _, e := range entries {
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err == nil {
			b.Write(data)
		}
	}
	return b.String()
}

// --- deny без топика: минимум по одному на гейт (критерий) ---

func TestPreToolPipelineDenyWithoutTopic(t *testing.T) {
	pipelineHome(t)
	contractsOff(t)

	t.Run("tool-policy", func(t *testing.T) {
		dir := t.TempDir()
		cfg := &tconfig.Config{
			GroupID:  -100,
			Sessions: map[string]*tconfig.SessionInfo{"proj": {TopicID: 0, Path: dir}},
			Permissions: tconfig.PermissionsConfig{Projects: map[string]tconfig.ProjectPermissions{
				"proj": {Tools: tconfig.ToolPermissions{Deny: []string{"Bash"}}},
			}},
		}
		hd := &HookData{HookEventName: "PreToolUse", ToolName: "Bash", Cwd: dir}
		deny, _ := runPreToolPipeline(cfg, hd, "proj")
		if deny == nil || deny.Gate != "tool-policy" {
			t.Fatalf("deny = %+v, want tool-policy deny", deny)
		}
	})

	t.Run("instance-zone", func(t *testing.T) {
		repo := setupZoneRepo(t)
		cfg := &tconfig.Config{GroupID: -100, Instance: tconfig.InstanceConfig{Mode: "guarded"}}
		mkClaim(t, repo, "repo--i001", "projects/073", instances.ClaimActive)
		hd := writeEvent(repo, filepath.Join(repo, "src/harness.txt"))
		deny, _ := runPreToolPipeline(cfg, hd, "repo--i001")
		if deny == nil || deny.Gate != "instance-zone" {
			t.Fatalf("deny = %+v, want instance-zone deny", deny)
		}
	})

	t.Run("inbox", func(t *testing.T) {
		writerDir, receiverDir := t.TempDir(), t.TempDir()
		for _, d := range []string{filepath.Join(receiverDir, "inbox"), filepath.Join(writerDir, "inbox")} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		cfg := &tconfig.Config{GroupID: -100, Sessions: map[string]*tconfig.SessionInfo{
			"demo":       {TopicID: 0, Path: writerDir},
			"lab_server": {TopicID: 0, Path: receiverDir},
		}}
		hd := &HookData{HookEventName: "PreToolUse", ToolName: "Write", Cwd: writerDir}
		hd.ToolInput.Raw = map[string]interface{}{
			"file_path": filepath.Join(receiverDir, "inbox", "2026-11-26_from-demo_bad.md"),
			"content":   "без фронтматтера\n",
		}
		deny, _ := runPreToolPipeline(cfg, hd, "demo")
		if deny == nil || deny.Gate != "inbox" {
			t.Fatalf("deny = %+v, want inbox deny", deny)
		}
	})

	t.Run("tickets", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(dir, "tickets"), 0o755); err != nil {
			t.Fatal(err)
		}
		cfg := &tconfig.Config{GroupID: -100, Sessions: map[string]*tconfig.SessionInfo{
			"proj": {TopicID: 0, Path: dir},
		}}
		old := ticketsCheck
		t.Cleanup(func() { ticketsCheck = old })
		ticketsCheck = func(string, string, []byte, bool) contracts.Verdict {
			return contracts.Verdict{Deny: []string{"битый фронтматтер"}}
		}
		hd := &HookData{HookEventName: "PreToolUse", ToolName: "Write", Cwd: dir}
		hd.ToolInput.Raw = map[string]interface{}{
			"file_path": filepath.Join(dir, "tickets", "ticket-001.md"),
			"content":   "---\nstatus: weird\n---\n",
		}
		deny, _ := runPreToolPipeline(cfg, hd, "proj")
		if deny == nil || deny.Gate != "tickets" {
			t.Fatalf("deny = %+v, want tickets deny", deny)
		}
	})

	t.Run("vault", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(dir, "vault", "00_System"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(dir, "vault", "10_Notes"), 0o755); err != nil {
			t.Fatal(err)
		}
		schema := `{"version": 2, "naming": "{YYYYMMDD}-{type}-{slug}.md", "types": {"note": {"dir": "10_Notes", "statuses": ["actual"], "required": ["id", "type", "status", "title", "created"]}}, "skip_dirs": ["00_System", "90_Archive"]}`
		if err := os.WriteFile(filepath.Join(dir, "vault", "00_System", "vault_schema.json"), []byte(schema), 0o644); err != nil {
			t.Fatal(err)
		}
		cfg := &tconfig.Config{GroupID: -100, Sessions: map[string]*tconfig.SessionInfo{
			"proj": {TopicID: 0, Path: dir},
		}}
		hd := &HookData{HookEventName: "PreToolUse", ToolName: "Write", Cwd: dir}
		hd.ToolInput.Raw = map[string]interface{}{
			"file_path": filepath.Join(dir, "vault", "10_Notes", "20261126-note-bad.md"),
			"content":   "# без фронтматтера\n",
		}
		deny, _ := runPreToolPipeline(cfg, hd, "proj")
		if deny == nil || deny.Gate != "vault" {
			t.Fatalf("deny = %+v, want vault deny", deny)
		}
	})
}

// --- deny не оставляет tool_started (структурно) ---

func TestPreToolDenyLeavesNoToolStarted(t *testing.T) {
	home := pipelineHome(t)
	contractsOff(t)
	pins, events, notifies := captureSeams(t)

	writerDir, receiverDir := t.TempDir(), t.TempDir()
	if err := os.MkdirAll(filepath.Join(receiverDir, "inbox"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := &tconfig.Config{GroupID: -100, Sessions: map[string]*tconfig.SessionInfo{
		"demo":       {TopicID: 0, Path: writerDir}, // сессия без топика
		"lab_server": {TopicID: 0, Path: receiverDir},
	}}
	hd := &HookData{HookEventName: "PreToolUse", ToolName: "Write", Cwd: writerDir}
	hd.ToolInput.Raw = map[string]interface{}{
		"file_path": filepath.Join(receiverDir, "inbox", "2026-11-26_from-demo_bad.md"),
		"content":   "без фронтматтера\n",
	}

	err := handleOutputEvent(cfg, hd)
	var deny *gateDenyError
	if !errors.As(err, &deny) {
		t.Fatalf("err = %v, want gateDenyError", err)
	}
	if deny.v.Gate != "inbox" {
		t.Fatalf("deny gate = %q, want inbox", deny.v.Gate)
	}
	if len(*pins) != 0 || len(*events) != 0 {
		t.Fatalf("deny оставил следы: pins=%v events=%v", *pins, *events)
	}
	if len(*notifies) != 0 {
		t.Fatalf("deny без топика не должен ничего отправлять: %v", *notifies)
	}
	log := auditLog(t, home)
	if !strings.Contains(log, `"verdict":"deny"`) || !strings.Contains(log, "gate:inbox") ||
		!strings.Contains(log, `"actor":"hook"`) {
		t.Fatalf("аудит deny не найден или без actor=hook: %q", log)
	}
}

// --- warn без топика не уходит в группу (threadID 0) ---

func TestPreToolWarnWithoutTopicNotNotified(t *testing.T) {
	home := pipelineHome(t)
	contractsOff(t)
	_, _, notifies := captureSeams(t)

	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "tickets"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := &tconfig.Config{GroupID: -100, Sessions: map[string]*tconfig.SessionInfo{
		"proj": {TopicID: 0, Path: dir}, // без топика
	}}
	old := ticketsCheck
	t.Cleanup(func() { ticketsCheck = old })
	ticketsCheck = func(string, string, []byte, bool) contracts.Verdict {
		return contracts.Verdict{Warn: []string{"мягкое замечание"}}
	}
	hd := &HookData{HookEventName: "PreToolUse", ToolName: "Write", Cwd: dir}
	hd.ToolInput.Raw = map[string]interface{}{
		"file_path": filepath.Join(dir, "tickets", "ticket-001.md"),
		"content":   "---\nstatus: active\n---\n",
	}

	if err := handleOutputEvent(cfg, hd); err != nil {
		t.Fatalf("warn не должен блокировать: %v", err)
	}
	if len(*notifies) != 0 {
		t.Fatalf("warn без топика уехал в Telegram (threadID=%v) — должен остаться только в аудите", *notifies)
	}
	log := auditLog(t, home)
	if !strings.Contains(log, `"verdict":"warn"`) || !strings.Contains(log, "gate:tickets") ||
		!strings.Contains(log, `"actor":"hook"`) {
		t.Fatalf("аудит warn не найден или без actor=hook: %q", log)
	}
}

// --- warn с топиком доходит в топик сессии (Notify-часть расщепления) ---

func TestPreToolWarnWithTopicNotified(t *testing.T) {
	pipelineHome(t)
	contractsOff(t)
	_, _, notifies := captureSeams(t)

	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "tickets"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := &tconfig.Config{Enabled: true, GroupID: -100, Sessions: map[string]*tconfig.SessionInfo{
		"proj": {TopicID: 7, Path: dir},
	}}
	old := ticketsCheck
	t.Cleanup(func() { ticketsCheck = old })
	ticketsCheck = func(string, string, []byte, bool) contracts.Verdict {
		return contracts.Verdict{Warn: []string{"мягкое замечание"}}
	}
	hd := &HookData{HookEventName: "PreToolUse", ToolName: "Write", Cwd: dir}
	hd.ToolInput.Raw = map[string]interface{}{
		"file_path": filepath.Join(dir, "tickets", "ticket-001.md"),
		"content":   "---\nstatus: active\n---\n",
	}

	if err := handleOutputEvent(cfg, hd); err != nil {
		t.Fatalf("warn не должен блокировать: %v", err)
	}
	if len(*notifies) != 1 || (*notifies)[0] != 7 {
		t.Fatalf("warn с топиком должен уйти в топик 7, notifies=%v", *notifies)
	}
}

// --- cwd-fallback: сессия не резолвится, но cwd внутри path проекта ---

func TestCwdFallbackAppliesProjectPolicy(t *testing.T) {
	pipelineHome(t)
	contractsOff(t)

	dir := t.TempDir()
	sub := filepath.Join(dir, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	// Манифест экземпляра в sub — rail FindByCwdDetailed (fail-closed):
	// обычный резолв промахивается, срабатывает policy-only fallback.
	if err := os.WriteFile(filepath.Join(sub, instances.ManifestName), []byte(`{"instance":"proj--i999"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := &tconfig.Config{
		GroupID:  -100,
		Sessions: map[string]*tconfig.SessionInfo{"proj": {TopicID: 5, Path: dir}},
		Permissions: tconfig.PermissionsConfig{Projects: map[string]tconfig.ProjectPermissions{
			"proj": {Tools: tconfig.ToolPermissions{Deny: []string{"Bash"}}},
		}},
	}
	hd := &HookData{HookEventName: "PreToolUse", ToolName: "Bash", Cwd: sub}

	err := handleOutputEvent(cfg, hd)
	var deny *gateDenyError
	if !errors.As(err, &deny) {
		t.Fatalf("err = %v, want gateDenyError (политика проекта через cwd-fallback)", err)
	}
	if deny.v.Gate != "tool-policy" {
		t.Fatalf("deny gate = %q, want tool-policy", deny.v.Gate)
	}
}

// --- вне всех проектов: прежнее поведение + аудит resolve=miss ---

func TestResolveMissAudited(t *testing.T) {
	home := pipelineHome(t)
	contractsOff(t)

	cfg := &tconfig.Config{GroupID: -100, Sessions: map[string]*tconfig.SessionInfo{
		"proj": {TopicID: 5, Path: t.TempDir()},
	}}
	hd := &HookData{HookEventName: "PreToolUse", ToolName: "Bash", Cwd: t.TempDir()}

	if err := handleOutputEvent(cfg, hd); err != nil {
		t.Fatalf("miss не должен блокировать: %v", err)
	}
	log := auditLog(t, home)
	if !strings.Contains(log, "resolve=miss") || !strings.Contains(log, `"actor":"hook"`) {
		t.Fatalf("аудит resolve=miss не найден: %q", log)
	}
}

// : resolve=miss аудит пишется и для PostToolUse — Post может
// промахнуться независимо от Pre (сбой pane между вызовами).
func TestResolveMissAuditedPostToolUse(t *testing.T) {
	home := pipelineHome(t)
	contractsOff(t)

	cfg := &tconfig.Config{GroupID: -100, Sessions: map[string]*tconfig.SessionInfo{
		"proj": {TopicID: 5, Path: t.TempDir()},
	}}
	hd := &HookData{HookEventName: "PostToolUse", ToolName: "Bash", Cwd: t.TempDir()}

	if err := handleOutputEvent(cfg, hd); err != nil {
		t.Fatalf("miss не должен блокировать: %v", err)
	}
	log := auditLog(t, home)
	if !strings.Contains(log, "resolve=miss") || !strings.Contains(log, `"actor":"hook"`) {
		t.Fatalf("аудит resolve=miss (PostToolUse) не найден: %q", log)
	}
}

// --- cwd-fallback для PostToolUse ---
// Сессия не резолвится (rail манифеста экземпляра), но cwd внутри path
// проекта: post-часть pipeline применяется policy-only — inbox-переход
// фиксируется в аудите (notify без топика молчит), vault-реиндекс вызван.

func TestCwdFallbackPostToolUse(t *testing.T) {
	home := pipelineHome(t)
	contractsOff(t)

	dir := t.TempDir()
	sub := filepath.Join(dir, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	// Манифест экземпляра в sub — rail FindByCwdDetailed (fail-closed):
	// обычный резолв промахивается, срабатывает policy-only fallback.
	if err := os.WriteFile(filepath.Join(sub, instances.ManifestName), []byte(`{"instance":"proj--i999"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	// inbox-файл проекта; Edit откатывает статус назад по жизненному
	// циклу (resolved → actual) → warn-переход, который fallback обязан
	// отработать.
	inboxDir := filepath.Join(dir, "inbox")
	if err := os.MkdirAll(inboxDir, 0o755); err != nil {
		t.Fatal(err)
	}
	msg := filepath.Join(inboxDir, "2026-11-26_from-demo_req.md")
	content := "---\nproto: 1\nkind: request\nfrom: demo\nto: proj\ndate: 2026-11-26\nstatus: actual\n---\n\n# тело\n"
	if err := os.WriteFile(msg, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := &tconfig.Config{
		GroupID:  -100,
		Sessions: map[string]*tconfig.SessionInfo{"proj": {TopicID: 5, Path: dir}},
	}
	// Шов реиндекса: фиксируем вызов без vault-core CLI.
	var reindexed []string
	oldReindex := vaultReindexAfterWrite
	t.Cleanup(func() { vaultReindexAfterWrite = oldReindex })
	vaultReindexAfterWrite = func(_ *tconfig.Config, _ *HookData, session string) {
		reindexed = append(reindexed, session)
	}

	hd := &HookData{HookEventName: "PostToolUse", ToolName: "Edit", Cwd: sub}
	hd.ToolInput.Raw = map[string]interface{}{
		"file_path":  msg,
		"old_string": "status: resolved",
		"new_string": "status: actual",
	}

	if err := handleOutputEvent(cfg, hd); err != nil {
		t.Fatalf("PostToolUse fallback не должен блокировать: %v", err)
	}
	// inbox-переход отработал: warn (resolved → actual, назад по циклу) в
	// аудите с gate:inbox; notify без топика молча пропадает (policy-only).
	log := auditLog(t, home)
	if !strings.Contains(log, "gate:inbox") || !strings.Contains(log, `"verdict":"warn"`) {
		t.Fatalf("inbox-переход через fallback не в аудите: %q", log)
	}
	// vault-реиндекс вызван для проекта из fallback-резолва.
	if len(reindexed) != 1 || reindexed[0] != "proj" {
		t.Fatalf("vault-реиндекс через fallback: %v", reindexed)
	}
}

// : allow-переход inbox в cwd-fallback (топика нет, notice
// некуда доставить) обязан оставить след в аудите — docs/harness.md §6
// обещает «их след — в аудите».
func TestCwdFallbackPostToolUseAuditsNotice(t *testing.T) {
	home := pipelineHome(t)
	contractsOff(t)
	captureSeams(t)

	dir := t.TempDir()
	sub := filepath.Join(dir, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, instances.ManifestName), []byte(`{"instance":"proj--i999"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	inboxDir := filepath.Join(dir, "inbox")
	if err := os.MkdirAll(inboxDir, 0o755); err != nil {
		t.Fatal(err)
	}
	msg := filepath.Join(inboxDir, "2026-11-26_from-demo_req.md")
	content := "---\nproto: 1\nkind: request\nfrom: demo\nto: proj\ndate: 2026-11-26\nstatus: actual\n---\n\n# тело\n"
	if err := os.WriteFile(msg, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := &tconfig.Config{
		GroupID:  -100,
		Sessions: map[string]*tconfig.SessionInfo{"proj": {TopicID: 5, Path: dir}},
	}

	hd := &HookData{HookEventName: "PostToolUse", ToolName: "Edit", Cwd: sub}
	hd.ToolInput.Raw = map[string]interface{}{
		"file_path":  msg,
		"old_string": "status: actual",
		"new_string": "status: resolved",
	}

	if err := handleOutputEvent(cfg, hd); err != nil {
		t.Fatalf("fallback PostToolUse: %v", err)
	}
	log := auditLog(t, home)
	if !strings.Contains(log, "gate:inbox") || !strings.Contains(log, `"verdict":"allow"`) {
		t.Fatalf("allow-переход в fallback не попал в аудит: %q", log)
	}
}
