package inbox

// Tests for the inter-project inbox protocol (Phase 1a).
// All functions under test are pure: config is built in memory, no HOME
// substitution needed (CLAUDE.md rule applies only to load/save of real files).

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tconfig "github.com/MaximShalankin/godpack/internal/config"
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

func TestParseInboxFrontmatter(t *testing.T) {
	fm, err := ParseFrontmatter(inboxSampleOK)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if fm.Proto != "1" || fm.Kind != "request" || fm.From != "demo" || fm.To != "lab_server" {
		t.Errorf("scalar fields wrong: %+v", fm)
	}
	if fm.Status != "actual" || fm.Due != "2026-09-25" || fm.Origin != "analytics" {
		t.Errorf("status/due/origin wrong: %+v", fm)
	}
	if len(fm.Refs) != 2 || fm.Refs[0] != "demo:tickets/ticket-044.md" || fm.Refs[1] != "lab_server:docs/qwen38-27b-nvfp4.md" {
		t.Errorf("refs wrong: %v", fm.Refs)
	}
	if fm.Raw["extra_field"] != "свободное значение" {
		t.Errorf("unknown key must land in Raw: %+v", fm.Raw)
	}

	// кавычки снимаются
	fm, err = ParseFrontmatter("---\nfrom: \"quoted project\"\n---\n")
	if err != nil || fm.From != "quoted project" {
		t.Errorf("quote stripping failed: %q err=%v", fm.From, err)
	}

	// ошибки: нет открывающего/закрывающего ---, список без ключа, мусорная строка
	if _, err := ParseFrontmatter("# just markdown\n"); err == nil {
		t.Error("missing opening --- must error")
	}
	if _, err := ParseFrontmatter("---\nkind: request\n"); err == nil {
		t.Error("unterminated frontmatter must error")
	}
	if _, err := ParseFrontmatter("---\n- orphan\n---\n"); err == nil {
		t.Error("list item without key must error")
	}
	if _, err := ParseFrontmatter("---\nno-colon-line\n---\n"); err == nil {
		t.Error("line without colon must error")
	}
}

func TestProjectSlug(t *testing.T) {
	cases := []struct{ in, want string }{
		{"demo", "demo"},
		{"LAB_SERVER", "lab-server"},
		{"home/user/projects/billing", "home-user-projects-billing"},
		{"  EdgeNPU-API  ", "edgenpu-api"},
		{"a//b", "a-b"},
		{"---", ""},
	}
	for _, c := range cases {
		if got := ProjectSlug(c.in); got != c.want {
			t.Errorf("ProjectSlug(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestParseInboxFilename(t *testing.T) {
	fn, err := ParseFilename("2026-09-21_from-lab-server_nvfp4-prefill-sweep.md")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if fn.Date != "2026-09-21" || fn.FromSlug != "lab-server" || fn.MsgSlug != "nvfp4-prefill-sweep" {
		t.Errorf("fields wrong: %+v", fn)
	}

	bad := []string{
		"nvfp4-sweep.md",                  // нет даты и from-
		"2026-13-01_from-a_b.md",          // несуществующая дата
		"2026-09-21_from-A_B.md",          // верхний регистр slug
		"2026-09-21_from-a_b.md.txt",      // не .md
		"2026-09-21_from-a.md",            // нет слага сообщения
		"2026-09-21_from-lab_server_b.md", // подчёркивание внутри slug (слаг = дефисы)
		"2026-09-21_from-a_re-b.md",       // ok: квитанция
	}
	for i, name := range bad {
		_, err := ParseFilename(name)
		wantErr := i < len(bad)-1
		if (err != nil) != wantErr {
			t.Errorf("ParseFilename(%q) err=%v, wantErr=%v", name, err, wantErr)
		}
	}
}

func inboxValidationOKCtx() ValidationInput {
	return ValidationInput{
		Filename:      "2026-09-21_from-demo_nvfp4-prefill-sweep.md",
		Content:       inboxSampleOK,
		ExpectedFrom:  "demo",
		TargetProject: "lab_server",
		KnownProjects: map[string]bool{"demo": true, "lab_server": true, "analytics": true},
	}
}

func TestValidateInboxMessageOK(t *testing.T) {
	fm, checks := Validate(inboxValidationOKCtx())
	if len(checks) != 0 {
		t.Fatalf("clean sample must produce no checks, got: %+v", checks)
	}
	if fm.From != "demo" || len(fm.Refs) != 2 {
		t.Errorf("frontmatter not returned intact: %+v", fm)
	}
}

func TestValidateInboxMessageDeny(t *testing.T) {
	cases := []struct {
		name string
		mut  func(in ValidationInput) ValidationInput
		code string
	}{
		{"bad filename", func(in ValidationInput) ValidationInput {
			in.Filename = "request.md"
			return in
		}, "FILENAME"},
		{"bad frontmatter", func(in ValidationInput) ValidationInput {
			in.Content = "no frontmatter here"
			return in
		}, "FRONTMATTER"},
		{"unknown kind", func(in ValidationInput) ValidationInput {
			in.Content = strings.Replace(inboxSampleOK, "kind: request", "kind: task", 1)
			return in
		}, "KIND"},
		{"missing field", func(in ValidationInput) ValidationInput {
			in.Content = strings.Replace(inboxSampleOK, "to: lab_server\n", "", 1)
			return in
		}, "FIELD_REQUIRED"},
		{"missing status", func(in ValidationInput) ValidationInput {
			in.Content = strings.Replace(inboxSampleOK, "status: actual\n", "", 1)
			return in
		}, "FIELD_REQUIRED"},
		{"bad date", func(in ValidationInput) ValidationInput {
			in.Content = strings.Replace(inboxSampleOK, "date: 2026-09-21", "date: 21.09.2026", 1)
			return in
		}, "DATE_INVALID"},
		{"filename/from slug mismatch", func(in ValidationInput) ValidationInput {
			in.Filename = "2026-09-21_from-other-project_nvfp4-prefill-sweep.md"
			return in
		}, "FILENAME_FROM_MISMATCH"},
		{"from substitution", func(in ValidationInput) ValidationInput {
			in.ExpectedFrom = "lab_server" // пишет lab_server, а from: demo
			return in
		}, "FROM_MISMATCH"},
		{"to not in registry", func(in ValidationInput) ValidationInput {
			in.KnownProjects = map[string]bool{"demo": true}
			return in
		}, "TO_UNKNOWN"},
		{"to != target folder owner", func(in ValidationInput) ValidationInput {
			in.TargetProject = "demo"
			return in
		}, "TO_MISMATCH"},
		{"bad ref format", func(in ValidationInput) ValidationInput {
			in.Content = strings.Replace(inboxSampleOK, "demo:tickets/ticket-044.md", "tickets/ticket-044.md", 1)
			return in
		}, "REF_FORMAT"},
		{"ref with ..", func(in ValidationInput) ValidationInput {
			in.Content = strings.Replace(inboxSampleOK, "lab_server:docs/qwen38-27b-nvfp4.md", "lab_server:../secrets.md", 1)
			return in
		}, "REF_FORMAT"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, checks := Validate(tc.mut(inboxValidationOKCtx()))
			if !HasDeny(checks) {
				t.Fatalf("expected a deny, got: %+v", checks)
			}
			found := false
			for _, c := range checks {
				if c.Severity == Deny && c.Code == tc.code {
					found = true
				}
			}
			if !found {
				t.Errorf("expected deny code %s, got: %+v", tc.code, checks)
			}
		})
	}
}

func TestValidateInboxMessageWarn(t *testing.T) {
	// неизвестный статус — warn, не deny
	in := inboxValidationOKCtx()
	in.Content = strings.Replace(inboxSampleOK, "status: actual", "status: someday", 1)
	_, checks := Validate(in)
	if HasDeny(checks) {
		t.Fatalf("unknown status must not deny: %+v", checks)
	}
	if !strings.Contains(JoinMessages(checks, Warn), "someday") {
		t.Errorf("expected STATUS_UNKNOWN warn, got: %+v", checks)
	}

	// нет proto — warn
	in = inboxValidationOKCtx()
	in.Content = strings.Replace(inboxSampleOK, "proto: 1\n", "", 1)
	_, checks = Validate(in)
	if HasDeny(checks) || !strings.Contains(JoinMessages(checks, Warn), "proto") {
		t.Errorf("expected PROTO_MISSING warn without deny, got: %+v", checks)
	}

	// квитанция без re- — warn (kind во фронтматтере главнее имени)
	in = inboxValidationOKCtx()
	in.Content = strings.Replace(inboxSampleOK, "kind: request", "kind: receipt", 1)
	in.Content = strings.Replace(in.Content, "status: actual\n", "", 1) // receipt без статуса — норма
	_, checks = Validate(in)
	if HasDeny(checks) {
		t.Fatalf("receipt without re- prefix must not deny: %+v", checks)
	}
	if !strings.Contains(JoinMessages(checks, Warn), "re-") {
		t.Errorf("expected RECEIPT_SLUG warn, got: %+v", checks)
	}

	// request с «Что требуется», но без due — warn
	in = inboxValidationOKCtx()
	in.Content = strings.Replace(inboxSampleOK, "due: 2026-09-25\n", "", 1)
	_, checks = Validate(in)
	if HasDeny(checks) || !strings.Contains(JoinMessages(checks, Warn), "due") {
		t.Errorf("expected NO_DUE warn without deny, got: %+v", checks)
	}

	// refs на проект вне реестра — warn (реестр мог измениться), формат ок
	in = inboxValidationOKCtx()
	in.Content = strings.Replace(inboxSampleOK, "lab_server:docs/qwen38-27b-nvfp4.md", "legacy:docs/old.md", 1)
	_, checks = Validate(in)
	if HasDeny(checks) || !strings.Contains(JoinMessages(checks, Warn), "legacy") {
		t.Errorf("expected REF_PROJECT_UNKNOWN warn without deny, got: %+v", checks)
	}
}

func TestInboxTransitionChecks(t *testing.T) {
	ok := []struct{ kind, from, to string }{
		{"request", "actual", "accepted"},
		{"request", "accepted", "in_progress"},
		{"request", "in_progress", "resolved"},
		{"request", "actual", "cancelled"},
		{"request", "resolved", "resolved"}, // идемпотентный самопереход
		{"request", "actual", "resolved"},   // вперёд с пропуском шагов — ок
		{"request", "actual", "in_progress"},
		{"info", "actual", "stale"},
		{"request", "someday", "whenever"}, // расширяемый словарь
		{"receipt", "", ""},                // квитанция без статусов
	}
	for _, c := range ok {
		if checks := TransitionChecks(c.kind, c.from, c.to); len(checks) != 0 {
			t.Errorf("transition %s: %s → %s must be silent, got %+v", c.kind, c.from, c.to, checks)
		}
	}
	if checks := TransitionChecks("request", "resolved", "actual"); len(checks) != 1 {
		t.Errorf("terminal → actual must warn, got %+v", checks)
	}
	if checks := TransitionChecks("request", "in_progress", "accepted"); len(checks) != 1 {
		t.Errorf("step back must warn, got %+v", checks)
	}
}

func TestInboxOverdue(t *testing.T) {
	now := time.Date(2026, 9, 26, 12, 0, 0, 0, time.Local)
	base := Frontmatter{Kind: KindRequest, Status: "in_progress", Due: "2026-09-25"}

	if !Overdue(base, now) {
		t.Error("due passed, status open → overdue")
	}
	if Overdue(Frontmatter{Kind: KindRequest, Status: "in_progress", Due: "2026-09-25"}, time.Date(2026, 9, 25, 23, 0, 0, 0, time.Local)) {
		t.Error("due-day itself is not yet overdue")
	}
	resolved := base
	resolved.Status = "resolved"
	if Overdue(resolved, now) {
		t.Error("resolved is never overdue")
	}
	noDue := base
	noDue.Due = ""
	if Overdue(noDue, now) {
		t.Error("no due → never overdue")
	}
	receipt := base
	receipt.Kind = KindReceipt
	if Overdue(receipt, now) {
		t.Error("receipts have no deadlines")
	}
	infoStale := Frontmatter{Kind: KindInfo, Status: "stale", Due: "2026-09-25"}
	if Overdue(infoStale, now) {
		t.Error("terminal info status is not overdue")
	}
}

func TestResolveProjectRefPath(t *testing.T) {
	cfg := &tconfig.Config{Sessions: map[string]*tconfig.SessionInfo{
		"demo":       {Path: "/home/user/projects/demo"},
		"lab_server": {Path: "/home/user/projects/lab_server"},
	}}
	p, err := ResolveProjectRefPath(cfg, "lab_server:docs/qwen38.md")
	if err != nil || p != "/home/user/projects/lab_server/docs/qwen38.md" {
		t.Errorf("resolve failed: %q err=%v", p, err)
	}
	if _, err := ResolveProjectRefPath(cfg, "unknown:x.md"); err == nil {
		t.Error("unknown project must error")
	}
	if _, err := ResolveProjectRefPath(cfg, "no-format.md"); err == nil {
		t.Error("reference without project part must error")
	}
}

func TestCanonicalProjectForPath(t *testing.T) {
	dir := t.TempDir() // may contain symlinks on macOS — resolver must handle
	sub := dir + "/nested"
	if err := os.Mkdir(sub, 0755); err != nil {
		t.Fatal(err)
	}
	cfg := &tconfig.Config{Sessions: map[string]*tconfig.SessionInfo{
		"demo":       {Path: dir},
		"lab_server": {Path: "/definitely/not/here"},
	}}
	if name, ok := CanonicalProjectForPath(cfg, dir); !ok || name != "demo" {
		t.Errorf("exact match failed: %q ok=%v", name, ok)
	}
	if name, ok := CanonicalProjectForPath(cfg, sub); !ok || name != "demo" {
		t.Errorf("prefix match failed: %q ok=%v", name, ok)
	}
	if _, ok := CanonicalProjectForPath(cfg, "/elsewhere"); ok {
		t.Error("unrelated path must not match")
	}
}

func TestInboxBody(t *testing.T) {
	body := Body(inboxSampleOK)
	if !strings.Contains(body, "## Что требуется") {
		t.Errorf("body must contain sections, got: %q", body)
	}
	if strings.Contains(body, "kind:") {
		t.Error("body must not contain frontmatter")
	}
}

func TestInboxSummaryInfoReceiptNotOpen(t *testing.T) {
	dir := t.TempDir()
	in := filepath.Join(dir, "inbox")
	os.MkdirAll(in, 0755)
	os.WriteFile(filepath.Join(in, "2026-10-28_from-a_req.md"), []byte(
		"---\nkind: request\nfrom: a\nto: b\ndate: 2026-10-28\nstatus: actual\n---\n"), 0644)
	os.WriteFile(filepath.Join(in, "2026-10-28_from-a_info.md"), []byte(
		"---\nkind: info\nfrom: a\nto: b\ndate: 2026-10-28\nstatus: actual\n---\n"), 0644)
	os.WriteFile(filepath.Join(in, "2026-10-28_from-a_rcpt.md"), []byte(
		"---\nkind: receipt\nfrom: a\nto: b\ndate: 2026-10-28\n---\n"), 0644)

	s := SummaryLine(dir)
	if !strings.Contains(s, "3 входящих") || !strings.Contains(s, "1 необработанных") {
		t.Fatalf("info/receipt must not count as open, got: %q", s)
	}
}

func TestInboxSummaryLine(t *testing.T) {
	dir := t.TempDir()

	// нет inbox/ — тишина
	if s := SummaryLine(dir); s != "" {
		t.Fatalf("no inbox must be silent, got: %q", s)
	}
	in := filepath.Join(dir, "inbox")
	os.MkdirAll(filepath.Join(in, "archive"), 0755)

	// пустой inbox — тишина
	if s := SummaryLine(dir); s != "" {
		t.Fatalf("empty inbox must be silent, got: %q", s)
	}

	// три файла: actual (open), resolved (closed), битый (open) + архивный (игнор)
	os.WriteFile(filepath.Join(in, "2026-09-20_from-a_x.md"), []byte(
		"---\nkind: request\nfrom: a\nto: b\ndate: 2026-09-20\nstatus: actual\n---\nтело"), 0644)
	os.WriteFile(filepath.Join(in, "2026-09-21_from-a_y.md"), []byte(
		"---\nkind: request\nfrom: a\nto: b\ndate: 2026-09-21\nstatus: resolved\n---\nтело"), 0644)
	os.WriteFile(filepath.Join(in, "2026-09-22_from-a_z.md"), []byte("битый"), 0644)
	os.WriteFile(filepath.Join(in, "archive", "2026-09-19_from-a_old.md"), []byte(
		"---\nkind: info\nfrom: a\nto: b\ndate: 2026-09-19\nstatus: actual\n---\n"), 0644)

	s := SummaryLine(dir)
	for _, want := range []string{"3 входящих", "2 необработанных", "старейший 2026-09-20", "interproj"} {
		if !strings.Contains(s, want) {
			t.Errorf("summary must contain %q, got: %q", want, s)
		}
	}

	// все закрыты — строка есть, но без «необработанных»
	os.Remove(filepath.Join(in, "2026-09-22_from-a_z.md"))
	xf := filepath.Join(in, "2026-09-20_from-a_x.md")
	if data, err := os.ReadFile(xf); err == nil {
		os.WriteFile(xf, []byte(strings.Replace(string(data), "status: actual", "status: resolved", 1)), 0644)
	}
	s = SummaryLine(dir)
	if !strings.Contains(s, "2 входящих") || strings.Contains(s, "необработанных") {
		t.Errorf("all closed must drop the open counter, got: %q", s)
	}
}

func TestParseProjectRefPathLikeName(t *testing.T) {
	project, rel, err := ParseProjectRef("home/user/projects/billing:inbox/archive/x.md")
	if err != nil {
		t.Fatalf("path-like project name must parse: %v", err)
	}
	if project != "home/user/projects/billing" || rel != "inbox/archive/x.md" {
		t.Fatalf("parsed wrong: %q %q", project, rel)
	}
	if _, _, err := ParseProjectRef("bad name:path.md"); err == nil {
		t.Fatal("whitespace in project name must be rejected")
	}
}

func TestResolveKnownProject(t *testing.T) {
	known := map[string]bool{"demo": true, "home/user/projects/billing": true}
	if got := ResolveKnownProject(known, "billing"); got != "home/user/projects/billing" {
		t.Fatalf("unique alias must resolve, got %q", got)
	}
	known["home/user/projects/other/billing"] = true
	if got := ResolveKnownProject(known, "billing"); got != "" {
		t.Fatalf("ambiguous alias must not resolve, got %q", got)
	}
	if got := ResolveKnownProject(known, "demo"); got != "demo" {
		t.Fatalf("exact key must win, got %q", got)
	}
}

func TestValidateInboxAliasToPathKey(t *testing.T) {
	in := inboxValidationOKCtx()
	in.Content = strings.Replace(inboxSampleOK, "to: lab_server", "to: billing", 1)
	in.TargetProject = "home/user/projects/billing"
	in.KnownProjects = map[string]bool{
		"demo": true, "lab_server": true,
		"home/user/projects/billing": true,
	}
	_, checks := Validate(in)
	if HasDeny(checks) {
		t.Fatalf("unique short alias in to: must be accepted: %+v", checks)
	}
}

func TestValidateInboxFilenameHint(t *testing.T) {
	in := inboxValidationOKCtx()
	in.Filename = "2026-09-21_from-EdgeNPU-API_x.md"
	in.Content = strings.Replace(inboxSampleOK, "from: demo", "from: EdgeNPU-API", 1)
	_, checks := Validate(in)
	for _, c := range checks {
		if c.Code == "FILENAME" && strings.Contains(c.Message, "edgenpu-api") {
			return
		}
	}
	t.Fatalf("filename error must suggest the expected slug: %+v", checks)
}

// : владелец inbox на общем path — каноническая сессия (без
// recipe-маркера), детерминированно при любом порядке map.
func TestOwnerForPathPrefersCanonical(t *testing.T) {
	dir := t.TempDir()
	cfg := &tconfig.Config{Sessions: map[string]*tconfig.SessionInfo{
		"demo_project":  {Path: dir},
		"bookworm-demo": {Path: dir, Recipe: "bookworm-demo"},
		"aaa-decoy":     {Path: dir, Recipe: "x"},
	}}
	inboxDir := filepath.Join(dir, "inbox")
	for range 20 { // недетерминизм map должен быть нейтрализован
		if got := OwnerForPath(cfg, filepath.Join(inboxDir, "m.md")); got != "demo_project" {
			t.Fatalf("owner = %q, want demo_project", got)
		}
		name, ok := CanonicalProjectForPath(cfg, dir)
		if !ok || name != "demo_project" {
			t.Fatalf("canonical = %q %v", name, ok)
		}
	}
	// без маркеров — детерминированно лексикографически
	cfg2 := &tconfig.Config{Sessions: map[string]*tconfig.SessionInfo{
		"b": {Path: dir}, "a": {Path: dir},
	}}
	if got := OwnerForPath(cfg2, inboxDir); got != "a" {
		t.Fatalf("без маркеров owner = %q, want a", got)
	}
}

// D5 (контейнерная приёмка W4): статус чужого жизненного цикла — warn,
// а не молчаливый пропуск; совсем неизвестный — по-прежнему допустим.
func TestTransitionChecksForeignStatus(t *testing.T) {
	checks := TransitionChecks(KindInfo, "actual", "accepted")
	if len(checks) != 1 || checks[0].Severity != Warn || checks[0].Code != "STATUS_FOREIGN" {
		t.Fatalf("foreign: %+v", checks)
	}
	// неизвестный статус — расширяемость, молча
	if c := TransitionChecks(KindInfo, "actual", "paused"); len(c) != 0 {
		t.Fatalf("unknown status: %+v", c)
	}
	// свой цикл — как раньше
	if c := TransitionChecks(KindRequest, "accepted", "resolved"); len(c) != 0 {
		t.Fatalf("вперёд по своему циклу: %+v", c)
	}
	// receipt статуса не имеет — правило не применяется
	if c := TransitionChecks(KindReceipt, "", "accepted"); len(c) != 0 {
		t.Fatalf("receipt: %+v", c)
	}
}

// G-2 (fixtest4): warn звучит и при foreign→foreign цепочке (D-6) —
// после первой порчи статуса (info: accepted) дальнейшие шаги не молчат.
func TestTransitionChecksForeignChain(t *testing.T) {
	checks := TransitionChecks(KindInfo, "accepted", "resolved")
	if len(checks) != 1 || checks[0].Code != "STATUS_FOREIGN" {
		t.Fatalf("foreign→foreign: %+v", checks)
	}
	// совсем неизвестный целевой — по-прежнему молча (расширяемость)
	if c := TransitionChecks(KindInfo, "accepted", "paused"); len(c) != 0 {
		t.Fatalf("unknown target: %+v", c)
	}
}
