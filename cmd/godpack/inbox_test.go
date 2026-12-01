package main

// Tests for the inbox hook gate (Phase 1b). Чистый протокол
// (парсинг/валидация/ссылки) тестируется в internal/inbox; здесь — оценка
// хук-событий (без os.Exit и Telegram — только решения).

import (
	"errors"
	"github.com/MaximShalankin/godpack/internal/contracts"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// inboxSampleOK — сообщение, проходящее контракт без замечаний.
const inboxSampleOK = `---
proto: 1
kind: request
from: demo
to: lab_server
date: 2026-09-21
status: actual
due: 2026-09-25
origin: analytics
parent: analytics:notes/article.md
refs:
  - demo:tickets/ticket-044.md
  - lab_server:docs/qwen38-27b-nvfp4.md
extra_field: свободное значение
---

# Замеры NVFP4

## Предпосылка
Статья про видеокарты.

## Что требуется
Замерь prefill на батчах.
`

// inboxHookFixture — два проекта реестра во временных папках: writer (demo)
// и receiver (lab_server), у обоих создан inbox/ (у receiver ещё и archive/).
func inboxHookFixture(t *testing.T) (cfg *Config, writerDir, receiverDir string) {
	t.Helper()
	writerDir = t.TempDir()
	receiverDir = t.TempDir()
	for _, d := range []string{
		filepath.Join(receiverDir, "inbox"),
		filepath.Join(writerDir, "inbox"),
		filepath.Join(writerDir, "inbox", "archive"),
	} {
		if err := os.MkdirAll(d, 0755); err != nil {
			t.Fatal(err)
		}
	}
	cfg = &Config{GroupID: -100, Sessions: map[string]*SessionInfo{
		"demo":       {Path: writerDir},
		"lab_server": {Path: receiverDir},
		"analytics":  {Path: t.TempDir()}, // третий проект для refs/parent
	}}
	return cfg, writerDir, receiverDir
}

func inboxHookEvent(event, tool, cwd string, raw map[string]interface{}) *HookData {
	hd := &HookData{HookEventName: event, ToolName: tool, Cwd: cwd}
	hd.ToolInput.Raw = raw
	return hd
}

// inboxReceivedMsg — сообщение в inbox писателя (from: lab_server → to: demo):
// получатель меняет его статус у себя.
const inboxReceivedMsg = `---
proto: 1
kind: request
from: lab_server
to: demo
date: 2026-09-20
status: actual
due: 2026-09-25
---

# Замеры

## Что требуется
Погоняй бенчмарк.
`

// contractsOff — тесты ниже написаны под встроенный валидатор (прежний
// источник правил): пиним фолбэк-ветку (валидатор
// недоступен → встроенные проверки целиком). Путь с живым vault-core —
// отдельные тесты с фейковым бинарём (см. конец файла).
func contractsOff(t *testing.T) {
	t.Helper()
	old := contracts.BinResolver
	contracts.BinResolver = func() (string, error) { return "", errors.New("vault-core off (test)") }
	t.Cleanup(func() { contracts.BinResolver = old })
}

func TestInboxAssessPreToolUse(t *testing.T) {
	contractsOff(t)
	cfg, writerDir, receiverDir := inboxHookFixture(t)
	dst := filepath.Join(receiverDir, "inbox", "2026-09-21_from-demo_nvfp4-prefill-sweep.md")

	// валидный кросс-проектный Write — молча пропускаем
	d := inboxAssessHookEvent(cfg, inboxHookEvent("PreToolUse", "Write", writerDir, map[string]interface{}{
		"file_path": dst, "content": inboxSampleOK,
	}))
	if d != nil {
		t.Fatalf("valid write must pass, got: %+v", d)
	}

	// не-inbox путь — ветка строго аддитивна
	d = inboxAssessHookEvent(cfg, inboxHookEvent("PreToolUse", "Write", writerDir, map[string]interface{}{
		"file_path": filepath.Join(writerDir, "README.md"), "content": "hi",
	}))
	if d != nil {
		t.Fatalf("non-inbox write must be ignored, got: %+v", d)
	}

	// битый фронтматтер — deny
	d = inboxAssessHookEvent(cfg, inboxHookEvent("PreToolUse", "Write", writerDir, map[string]interface{}{
		"file_path": dst, "content": "no frontmatter",
	}))
	if d == nil || d.Deny == "" {
		t.Fatalf("broken frontmatter must deny, got: %+v", d)
	}

	// подмена from: пишет demo, а from: lab_server — deny
	d = inboxAssessHookEvent(cfg, inboxHookEvent("PreToolUse", "Write", writerDir, map[string]interface{}{
		"file_path": filepath.Join(receiverDir, "inbox", "2026-09-21_from-lab-server_fake.md"),
		"content":   strings.Replace(inboxSampleOK, "from: demo", "from: lab_server", 1),
	}))
	if d == nil || d.Deny == "" {
		t.Fatalf("from substitution must deny, got: %+v", d)
	}

	// неизвестный to — deny
	badTo := strings.Replace(inboxSampleOK, "to: lab_server", "to: nobody", 1)
	d = inboxAssessHookEvent(cfg, inboxHookEvent("PreToolUse", "Write", writerDir, map[string]interface{}{
		"file_path": dst, "content": badTo,
	}))
	if d == nil || d.Deny == "" {
		t.Fatalf("unknown to must deny, got: %+v", d)
	}

	// мягкое замечание (неизвестный статус) на Write — warn, не deny
	d = inboxAssessHookEvent(cfg, inboxHookEvent("PreToolUse", "Write", writerDir, map[string]interface{}{
		"file_path": dst,
		"content":   strings.Replace(inboxSampleOK, "status: actual", "status: someday", 1),
	}))
	if d == nil || d.Deny != "" || d.Warn == "" {
		t.Fatalf("unknown status must warn, got: %+v", d)
	}

	// смена статуса получателем у себя (Edit чужого from) — легальна, warn подавлены
	own := filepath.Join(writerDir, "inbox", "2026-09-20_from-lab-server_bench.md")
	if err := os.WriteFile(own, []byte(inboxReceivedMsg), 0644); err != nil {
		t.Fatal(err)
	}
	d = inboxAssessHookEvent(cfg, inboxHookEvent("PreToolUse", "Edit", writerDir, map[string]interface{}{
		"file_path": own, "old_string": "status: actual", "new_string": "status: accepted",
	}))
	if d != nil {
		t.Fatalf("status edit by receiver must pass, got: %+v", d)
	}

	// фабрикация «входящего» у себя (Write с чужим from) — deny
	d = inboxAssessHookEvent(cfg, inboxHookEvent("PreToolUse", "Write", writerDir, map[string]interface{}{
		"file_path": own, "content": inboxReceivedMsg,
	}))
	if d == nil || d.Deny == "" {
		t.Fatalf("fabricated incoming message must deny, got: %+v", d)
	}
}

func TestInboxAssessPostToolUse(t *testing.T) {
	cfg, writerDir, _ := inboxHookFixture(t)
	own := filepath.Join(writerDir, "inbox", "2026-09-20_from-lab-server_bench.md")
	if err := os.WriteFile(own, []byte(inboxReceivedMsg), 0644); err != nil {
		t.Fatal(err)
	}

	// корректный переход + напоминание о квитанции при закрытии
	d := inboxAssessHookEvent(cfg, inboxHookEvent("PostToolUse", "Edit", writerDir, map[string]interface{}{
		"file_path": own, "old_string": "status: actual", "new_string": "status: resolved",
	}))
	if d == nil || d.Warn != "" || d.Notify == "" || !strings.Contains(d.Notify, "lab_server") {
		t.Fatalf("resolve must produce receipt reminder, got: %+v", d)
	}

	// шаг назад по жизненному циклу — warn о переходе
	d = inboxAssessHookEvent(cfg, inboxHookEvent("PostToolUse", "Edit", writerDir, map[string]interface{}{
		"file_path": own, "old_string": "status: in_progress", "new_string": "status: accepted",
	}))
	if d == nil || d.Warn == "" || d.Notify != "" {
		t.Fatalf("step back must warn, got: %+v", d)
	}

	// штатный переход — тихо
	d = inboxAssessHookEvent(cfg, inboxHookEvent("PostToolUse", "Edit", writerDir, map[string]interface{}{
		"file_path": own, "old_string": "status: actual", "new_string": "status: accepted",
	}))
	if d != nil {
		t.Fatalf("normal transition must be silent, got: %+v", d)
	}

	// правка тела без статуса — тихо
	d = inboxAssessHookEvent(cfg, inboxHookEvent("PostToolUse", "Edit", writerDir, map[string]interface{}{
		"file_path": own, "old_string": "## Замеры", "new_string": "## Замеры NVFP4",
	}))
	if d != nil {
		t.Fatalf("non-status edit must be silent, got: %+v", d)
	}

	// файл с битым фронтматтером на диске — warn
	broken := filepath.Join(writerDir, "inbox", "2026-09-20_from-lab-server_bad.md")
	if err := os.WriteFile(broken, []byte("junk without frontmatter"), 0644); err != nil {
		t.Fatal(err)
	}
	d = inboxAssessHookEvent(cfg, inboxHookEvent("PostToolUse", "Edit", writerDir, map[string]interface{}{
		"file_path": broken, "old_string": "junk", "new_string": "junk2",
	}))
	if d == nil || d.Warn == "" {
		t.Fatalf("broken file on disk must warn, got: %+v", d)
	}
}

func TestInboxAssessBash(t *testing.T) {
	contractsOff(t)
	cfg, writerDir, receiverDir := inboxHookFixture(t)
	dst := filepath.Join(receiverDir, "inbox", "2026-09-21_from-demo_nvfp4-prefill-sweep.md")

	// rm по inbox — deny
	d := inboxAssessHookEvent(cfg, inboxHookEvent("PreToolUse", "Bash", writerDir, map[string]interface{}{
		"command": "rm -f " + dst,
	}))
	if d == nil || d.Deny == "" {
		t.Fatalf("rm on inbox must deny, got: %+v", d)
	}

	// rm вне inbox при упоминании inbox в той же строке — не deny.
	d = inboxAssessHookEvent(cfg, inboxHookEvent("PreToolUse", "Bash", writerDir, map[string]interface{}{
		"command": "rm -f /tmp/skipped.txt; find inbox -type f",
	}))
	if d != nil && d.Deny != "" {
		t.Fatalf("rm outside inbox must not deny, got: %+v", d)
	}

	// контрактный tmp+mv: валидный источник — молча
	tmpSrc := filepath.Join(receiverDir, "tmpmsg.md")
	if err := os.WriteFile(tmpSrc, []byte(inboxSampleOK), 0644); err != nil {
		t.Fatal(err)
	}
	d = inboxAssessHookEvent(cfg, inboxHookEvent("PreToolUse", "Bash", writerDir, map[string]interface{}{
		"command": "mv " + tmpSrc + " " + dst,
	}))
	if d != nil {
		t.Fatalf("valid tmp+mv must pass, got: %+v", d)
	}

	// mv битого источника — deny
	if err := os.WriteFile(tmpSrc, []byte("garbage"), 0644); err != nil {
		t.Fatal(err)
	}
	d = inboxAssessHookEvent(cfg, inboxHookEvent("PreToolUse", "Bash", writerDir, map[string]interface{}{
		"command": "mv " + tmpSrc + " " + dst,
	}))
	if d == nil || d.Deny == "" {
		t.Fatalf("mv of broken source must deny, got: %+v", d)
	}

	// архивация внутри своего inbox — содержимое не меняется, пропускаем
	own := filepath.Join(writerDir, "inbox", "2026-09-20_from-lab-server_bench.md")
	if err := os.WriteFile(own, []byte(inboxReceivedMsg), 0644); err != nil {
		t.Fatal(err)
	}
	d = inboxAssessHookEvent(cfg, inboxHookEvent("PreToolUse", "Bash", writerDir, map[string]interface{}{
		"command": "mv " + own + " " + filepath.Join(writerDir, "inbox", "archive", "2026-09-20_from-lab-server_bench.md"),
	}))
	if d != nil {
		t.Fatalf("archiving within own inbox must pass, got: %+v", d)
	}

	// echo > в чужой inbox — уверенно не парсится, warn (не блокируем)
	d = inboxAssessHookEvent(cfg, inboxHookEvent("PreToolUse", "Bash", writerDir, map[string]interface{}{
		"command": "echo hi > " + dst,
	}))
	if d == nil || d.Deny != "" || d.Warn == "" {
		t.Fatalf("echo redirect must warn, got: %+v", d)
	}

	// команда без inbox — ветка строго аддитивна
	d = inboxAssessHookEvent(cfg, inboxHookEvent("PreToolUse", "Bash", writerDir, map[string]interface{}{
		"command": "ls -la /tmp",
	}))
	if d != nil {
		t.Fatalf("unrelated bash must be ignored, got: %+v", d)
	}
}

func TestInboxPathHelpers(t *testing.T) {
	_, writerDir, _ := inboxHookFixture(t)

	// maybe: относительный путь резолвится от cwd, не-inbox отсеивается
	p, ok := inboxMaybeInboxPath("inbox/msg.md", writerDir)
	if !ok || p != filepath.Join(writerDir, "inbox", "msg.md") {
		t.Errorf("relative inbox path must resolve: %q %v", p, ok)
	}
	if _, ok := inboxMaybeInboxPath("src/main.go", writerDir); ok {
		t.Error("non-inbox path must be filtered out")
	}

	// best-effort resolution: несуществующий файл под существующим каталогом
	evaledWriter, _ := filepath.EvalSymlinks(writerDir)
	got := resolvePathBestEffort(filepath.Join(writerDir, "inbox", "not-yet.md"))
	if want := filepath.Join(evaledWriter, "inbox", "not-yet.md"); got != want {
		t.Errorf("best-effort resolve: got %q want %q", got, want)
	}
}

// --- путь с живым vault-core: структура у vault-core,
// реестро-проверки (анти-подмена from) — у demo поверх ---

func TestInboxVaultCoreStructuralDeny(t *testing.T) {
	fakeVaultCoreOnPATH(t,
		`[{"valid":false,"problems":["status 'someday' не из словаря kind=request"],"warnings":[]}]`, "1")
	cfg, writerDir, receiverDir := inboxHookFixture(t)
	dst := filepath.Join(receiverDir, "inbox", "2026-09-21_from-demo_nvfp4-prefill-sweep.md")

	// Контент с неизвестным status: у встроенного валидатора это был warn,
	// у vault-core — deny (inbox строг в обоих режимах, запрос 2026-11-02).
	d := inboxAssessHookEvent(cfg, inboxHookEvent("PreToolUse", "Write", writerDir, map[string]interface{}{
		"file_path": dst, "content": inboxSampleOK,
	}))
	if d == nil || !strings.Contains(d.Deny, "не из словаря") {
		t.Fatalf("ожидался deny от vault-core, got %+v", d)
	}
}

func TestInboxRegistryChecksOnTopOfVaultCore(t *testing.T) {
	// vault-core пропускает (exit 0), но реестро-проверка анти-подмены
	// from остаётся: пишущий — demo, а в from подделано lab_server.
	fakeVaultCoreOnPATH(t,
		`[{"valid":true,"problems":[],"warnings":[]}]`, "0")
	cfg, writerDir, receiverDir := inboxHookFixture(t)
	dst := filepath.Join(receiverDir, "inbox", "2026-09-21_from-lab-server_spoof.md")
	spoofed := strings.Replace(inboxSampleOK, "from: demo", "from: lab_server", 1)
	d := inboxAssessHookEvent(cfg, inboxHookEvent("PreToolUse", "Write", writerDir, map[string]interface{}{
		"file_path": dst, "content": spoofed,
	}))
	if d == nil || d.Deny == "" {
		t.Fatalf("анти-подмена from должна сработать поверх pass валидатора, got %+v", d)
	}
}
