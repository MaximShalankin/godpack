package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// vaultTestSchema — реальная generic-схема из шаблона (templates/vault) —
// тесты ловят рассинхрон кода и шаблона.
func vaultTestSchema(t *testing.T) *vaultSchema {
	t.Helper()
	var s vaultSchema
	if err := json.Unmarshal([]byte(tmpl("vault/vault_schema.json")), &s); err != nil {
		t.Fatalf("generic vault_schema.json не парсится: %v", err)
	}
	return &s
}

// vaultTestNote — валидная заметка типа note.
func vaultTestNote(id string, extra map[string]string) string {
	var b strings.Builder
	b.WriteString("---\n")
	b.WriteString("id: " + id + "\n")
	b.WriteString("type: note\n")
	b.WriteString("status: actual\n")
	b.WriteString("title: Тестовая заметка\n")
	b.WriteString("created: 2026-10-03\n")
	for k, v := range extra {
		b.WriteString(k + ": " + v + "\n")
	}
	b.WriteString("---\n\nТело заметки.\n")
	return b.String()
}

// vaultTestProject — проект с vault-скелетом (схема из шаблона) и одной
// валидной заметкой.
func vaultTestProject(t *testing.T) (dir string, cfg *Config) {
	t.Helper()
	dir = t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "vault", "00_System"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "vault", "10_Notes"), 0o755); err != nil {
		t.Fatal(err)
	}
	schema := tmpl("vault/vault_schema.json")
	if err := os.WriteFile(filepath.Join(dir, "vault", "00_System", "vault_schema.json"), []byte(schema), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg = &Config{Enabled: true, GroupID: 1, Sessions: map[string]*SessionInfo{
		"proj": {TopicID: 7, Path: dir},
	}}
	return dir, cfg
}

func vaultWriteHook(dir, rel, content string) *HookData {
	hd := &HookData{HookEventName: "PreToolUse", ToolName: "Write", Cwd: dir}
	hd.ToolInput.Raw = map[string]interface{}{
		"file_path": filepath.Join(dir, "vault", rel),
		"content":   content,
	}
	return hd
}

func vaultBashHook(dir, cmd string) *HookData {
	hd := &HookData{HookEventName: "PreToolUse", ToolName: "Bash", Cwd: dir}
	hd.ToolInput.Raw = map[string]interface{}{"command": cmd}
	return hd
}

func TestValidateVaultNote(t *testing.T) {
	schema := vaultTestSchema(t)
	valid := vaultTestNote("20261003-note-hello-world", nil)

	cases := []struct {
		name    string
		rel     string
		content string
		wantSub string // подстрока ожидаемой проблемы; "" — проблем нет
	}{
		{"valid", "10_Notes/20261003-note-hello-world.md", valid, ""},
		{"wrong dir", "20_Other/20261003-note-hello-world.md", valid, "обязан лежать в 10_Notes/"},
		{"unknown type", "10_Notes/20261003-notex-hello.md", valid, "не объявлен в vault_schema.json"},
		{"bad date", "10_Notes/20261303-note-hello.md", valid, "дата в имени"},
		{"bad slug", "10_Notes/20261003-note-Hello_World.md", valid, "слаг"},
		{"no frontmatter", "10_Notes/20261003-note-hello-world.md", "# просто текст\n", "нет фронтматтера"},
		{"missing required", "10_Notes/20261003-note-hello-world.md",
			"---\nid: 20261003-note-hello-world\ntype: note\nstatus: actual\ncreated: 2026-10-03\n---\n\nтело\n",
			`нет обязательного поля "title"`},
		{"bad status", "10_Notes/20261003-note-hello-world.md",
			strings.Replace(valid, "status: actual", "status: bogus", 1), "не из словаря типа note"},
		{"id mismatch", "10_Notes/20261003-note-hello-world.md",
			strings.Replace(valid, "id: 20261003-note-hello-world", "id: 20260101-note-other", 1), "не совпадает с именем файла"},
		{"bad created", "10_Notes/20261003-note-hello-world.md",
			strings.Replace(valid, "created: 2026-10-03", "created: 03.10.2026", 1), "не по формату"},
		{"type mismatch", "10_Notes/20261003-note-hello-world.md",
			strings.Replace(valid, "type: note", "type: other", 1), "не совпадает с типом из имени"},
	}
	for _, tc := range cases {
		problems := validateVaultNote(schema, tc.rel, tc.content)
		if tc.wantSub == "" {
			if len(problems) != 0 {
				t.Errorf("%s: ожидалось 0 проблем, получено %v", tc.name, problems)
			}
			continue
		}
		joined := strings.Join(problems, "; ")
		if !strings.Contains(joined, tc.wantSub) {
			t.Errorf("%s: в проблемах %q нет %q", tc.name, joined, tc.wantSub)
		}
	}
}

// : шаблон v2 объявляет result/insight — иначе новые проекты
// получали v1 и не могли создать эти типы заметок.
func TestVaultTemplateV2(t *testing.T) {
	schema := vaultTestSchema(t)
	if schema.Version != 2 {
		t.Fatalf("template version = %d, want 2", schema.Version)
	}
	for typ, dir := range map[string]string{"note": "10_Notes", "result": "50_Results", "insight": "60_Insights"} {
		st, ok := schema.Types[typ]
		if !ok {
			t.Errorf("template has no type %q", typ)
			continue
		}
		if st.Dir != dir {
			t.Errorf("type %q dir = %q, want %q", typ, st.Dir, dir)
		}
	}

	// result с обязательными полями шаблона проходит валидацию.
	result := "---\nid: 20261010-result-run1\ntype: result\nstatus: actual\ntitle: Run 1\ncreated: 2026-10-10\noutcome: confirmed\n---\n\nтело\n"
	if problems := validateVaultNote(schema, "50_Results/20261010-result-run1.md", result); len(problems) > 0 {
		t.Errorf("result note rejected: %v", problems)
	}
	insight := "---\nid: 20261010-insight-pattern1\ntype: insight\nstatus: actual\ntitle: Pattern\ncreated: 2026-10-10\nbacked_by: 20261010-result-run1\n---\n\nтело\n"
	if problems := validateVaultNote(schema, "60_Insights/20261010-insight-pattern1.md", insight); len(problems) > 0 {
		t.Errorf("insight note rejected: %v", problems)
	}
}

// : необязательный токен времени после даты — де-факто конвенция
// fusion/habr ({YYYYMMDD}-{HHMM}-{type}-{slug}); цифры не могут быть типом.
func TestParseVaultNoteNameTimeToken(t *testing.T) {
	schema := vaultTestSchema(t)
	for _, tc := range []struct {
		stem string
		typ  string
		slug string
	}{
		{"20261005-note-plain", "note", "plain"},
		{"20261005-1000-result-run1", "result", "run1"},
		{"20261005-100030-insight-pattern", "insight", "pattern"},
	} {
		date, typ, slug, problem := parseVaultNoteName(tc.stem, schema)
		if problem != "" {
			t.Errorf("%s: %s", tc.stem, problem)
			continue
		}
		if date != "20261005" || typ != tc.typ || slug != tc.slug {
			t.Errorf("%s parsed as (%q,%q,%q)", tc.stem, date, typ, slug)
		}
	}
	if _, _, _, problem := parseVaultNoteName("20261005-10-result-x", schema); problem == "" {
		t.Error("3-значный токен не должен считаться временем")
	}
}

// System-файлы README/STATE и skip_dirs не валидируются.
func TestVaultSkipSystemFiles(t *testing.T) {
	schema := vaultTestSchema(t)
	for _, rel := range []string{"README.md", "STATE.md", "00_System/README.md", "sub/README.md", "10_Notes/../STATE.md"} {
		if !vaultSkipRel(schema, rel) {
			t.Errorf("SkipRel(%q) = false, want true", rel)
		}
	}
	for _, rel := range []string{"10_Notes/20261003-note-hello.md", "50_Results/20261010-result-run1.md"} {
		if vaultSkipRel(schema, rel) {
			t.Errorf("SkipRel(%q) = true, want false", rel)
		}
	}
}

func TestValidateVaultLegacyDirs(t *testing.T) {
	schema := vaultTestSchema(t)
	schema.LegacyDirs = []string{"memory"}

	// slug-only имя и отсутствие фронтматтера в легаси-секции — не проблема
	if problems := validateVaultNote(schema, "memory/foo-bar.md", "просто текст"); len(problems) != 0 {
		t.Fatalf("legacy: ожидалось 0 проблем, получено %v", problems)
	}
	if problems := validateVaultNote(schema, "memory/sub/foo.md", "текст"); len(problems) != 0 {
		t.Fatalf("legacy subdir: ожидалось 0 проблем, получено %v", problems)
	}
	// вне legacy валидация продолжает работать
	if problems := validateVaultNote(schema, "10_Notes/foo.md", "текст"); len(problems) == 0 {
		t.Fatal("вне legacy ожидалась ошибка")
	}
}

func TestVaultGateWrite(t *testing.T) {
	dir, cfg := vaultTestProject(t)

	// Валидная заметка — тишина.
	rel := "10_Notes/20261003-note-ok.md"
	if d := vaultAssessHookEvent(cfg, vaultWriteHook(dir, rel, vaultTestNote("20261003-note-ok", nil))); d != nil {
		t.Errorf("валидная заметка: ожидалось nil, получено %+v", d)
	}

	// Невалидная — deny с причиной.
	d := vaultAssessHookEvent(cfg, vaultWriteHook(dir, rel, "# без фронтматтера\n"))
	if d == nil || d.Deny == "" {
		t.Fatalf("невалидная заметка: ожидался deny, получено %+v", d)
	}
	if !strings.Contains(d.Deny, "vault_schema.json") {
		t.Errorf("deny без ссылки на схему: %q", d.Deny)
	}

	// Служебные папки (skip_dirs) не валидируются.
	if d := vaultAssessHookEvent(cfg, vaultWriteHook(dir, "00_System/20261003-note-sys.md", "# что угодно\n")); d != nil {
		t.Errorf("skip_dirs: ожидалось nil, получено %+v", d)
	}

	// Файлы вне vault/ проект не касаются.
	outside := &HookData{HookEventName: "PreToolUse", ToolName: "Write", Cwd: dir}
	outside.ToolInput.Raw = map[string]interface{}{
		"file_path": filepath.Join(dir, "notes", "20261003-note-x.md"),
		"content":   "# что угодно\n",
	}
	if d := vaultAssessHookEvent(cfg, outside); d != nil {
		t.Errorf("путь вне vault/: ожидалось nil, получено %+v", d)
	}

	// Проект без schema.json — гейт выключен (обратная совместимость).
	plain := t.TempDir()
	if err := os.MkdirAll(filepath.Join(plain, "vault", "10_Notes"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg2 := &Config{Enabled: true, GroupID: 1, Sessions: map[string]*SessionInfo{
		"plain": {TopicID: 8, Path: plain},
	}}
	if d := vaultAssessHookEvent(cfg2, vaultWriteHook(plain, "10_Notes/20261003-note-x.md", "# что угодно\n")); d != nil {
		t.Errorf("проект без схемы: ожидалось nil, получено %+v", d)
	}
}

// Edit заметки, которая УЖЕ нарушает схему (легаси), не блокируется — иначе
// агент не смог бы починить файл пошагово; warn вместо deny.
func TestVaultGateEditLegacy(t *testing.T) {
	dir, cfg := vaultTestProject(t)
	rel := "10_Notes/20261003-note-legacy.md"
	path := filepath.Join(dir, "vault", rel)
	legacy := "---\nid: 20261003-note-legacy\ntype: note\nstatus: actual\ncreated: 2026-10-03\n---\n\nнет title\n"
	if err := os.WriteFile(path, []byte(legacy), 0o644); err != nil {
		t.Fatal(err)
	}

	hd := &HookData{HookEventName: "PreToolUse", ToolName: "Edit", Cwd: dir}
	hd.ToolInput.Raw = map[string]interface{}{
		"file_path":  path,
		"old_string": "нет title",
		"new_string": "нет title, но правка тела",
	}
	d := vaultAssessHookEvent(cfg, hd)
	if d == nil || d.Warn == "" || d.Deny != "" {
		t.Fatalf("легаси-заметка: ожидался warn без deny, получено %+v", d)
	}

	// Правка валидной заметки, ломающая поле, — deny.
	okRel := "10_Notes/20261003-note-fix.md"
	okPath := filepath.Join(dir, "vault", okRel)
	ok := vaultTestNote("20261003-note-fix", nil)
	if err := os.WriteFile(okPath, []byte(ok), 0o644); err != nil {
		t.Fatal(err)
	}
	hd2 := &HookData{HookEventName: "PreToolUse", ToolName: "Edit", Cwd: dir}
	hd2.ToolInput.Raw = map[string]interface{}{
		"file_path":  okPath,
		"old_string": "status: actual",
		"new_string": "status: bogus",
	}
	if d := vaultAssessHookEvent(cfg, hd2); d == nil || d.Deny == "" {
		t.Errorf("порча валидной заметки: ожидался deny, получено %+v", d)
	}
}

func TestVaultGateBash(t *testing.T) {
	dir, cfg := vaultTestProject(t)

	// Удаление заметки — deny («архивируй»).
	if d := vaultAssessHookEvent(cfg, vaultBashHook(dir, "rm vault/10_Notes/20261003-note-old.md")); d == nil || d.Deny == "" {
		t.Errorf("rm заметки: ожидался deny, получено %+v", d)
	}
	// rm вне vault при упоминании заметки в той же строке — не deny.
	if d := vaultAssessHookEvent(cfg, vaultBashHook(dir, "rm -f /tmp/skipped.txt; ls vault/10_Notes/20261003-note-x.md")); d != nil && d.Deny != "" {
		t.Errorf("rm вне vault не должен давать deny, получено %+v", d)
	}
	// Запись через shell — warn (содержимое не извлекается уверенно).
	if d := vaultAssessHookEvent(cfg, vaultBashHook(dir, "echo '---' > vault/10_Notes/20261003-note-x.md")); d == nil || d.Warn == "" {
		t.Errorf("запись через Bash: ожидался warn, получено %+v", d)
	}
	// Чтение — тишина.
	if d := vaultAssessHookEvent(cfg, vaultBashHook(dir, "ls vault/10_Notes/")); d != nil {
		t.Errorf("ls: ожидалось nil, получено %+v", d)
	}
}

// Без установленного vault-core скелет обязан собираться как раньше: пакет —
// усилитель, а не зависимость (фаза C).
func TestVaultCoreAbsentIsNoop(t *testing.T) {
	isolateHome(t)
	t.Setenv("PATH", "/nonexistent")
	if got := vaultCoreBin(); got != "" {
		t.Fatalf("vaultCoreBin() = %q при отсутствии пакета, ожидалось пусто", got)
	}

	dir := t.TempDir()
	proj := filepath.Join(dir, "newproj")
	ensureProjectScaffold(proj)

	for _, p := range []string{"AGENTS.md", "CLAUDE.md", "vault/00_System/vault_schema.json"} {
		if _, err := os.Stat(filepath.Join(proj, p)); err != nil {
			t.Errorf("скелет без vault-core: %s не создан: %v", p, err)
		}
	}
	//: .mcp.json теперь создаётся всегда (сервер godpack-inbox) —
	// инвариант сместился: без vault-core в нём НЕ должно быть сервера vault.
	mcpRaw, err := os.ReadFile(filepath.Join(proj, ".mcp.json"))
	if err != nil {
		t.Fatalf(".mcp.json не создан scaffold'ом: %v", err)
	}
	var mcp map[string]any
	if err := json.Unmarshal(mcpRaw, &mcp); err != nil {
		t.Fatalf(".mcp.json битый: %v", err)
	}
	servers, _ := mcp["mcpServers"].(map[string]any)
	if _, ok := servers["vault"]; ok {
		t.Errorf(".mcp.json содержит vault-сервер без vault-core — не должен")
	}
	if _, ok := servers["godpack-inbox"]; !ok {
		t.Errorf(".mcp.json без godpack-inbox: %s", mcpRaw)
	}
}

// С установленным vault-core scaffold досоздаёт rag-конфиг и .mcp.json
// (провижининг фазы C). Тест машинно-зависимый — скипается без пакета.
func TestVaultCoreProvisioning(t *testing.T) {
	isolateHome(t)
	if vaultCoreBin() == "" {
		t.Skip("vault-core не установлен на машине")
	}
	proj := filepath.Join(t.TempDir(), "newproj")
	ensureProjectScaffold(proj)

	cfg := filepath.Join(proj, "vault", "00_System", "vault.config.yaml")
	if _, err := os.Stat(cfg); err != nil {
		t.Errorf("vault.config.yaml не создан: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(proj, ".mcp.json"))
	if err != nil {
		t.Fatalf(".mcp.json не создан: %v", err)
	}
	if !strings.Contains(string(data), `"vault"`) {
		t.Errorf(".mcp.json без сервера vault:\n%s", data)
	}

	// Идемпотентность и дешёвый повтор: второй прогон не должен переписывать
	// конфиг (проверяем по mtime).
	fi1, _ := os.Stat(cfg)
	ensureProjectScaffold(proj)
	fi2, _ := os.Stat(cfg)
	if fi1 != nil && fi2 != nil && !fi1.ModTime().Equal(fi2.ModTime()) {
		t.Errorf("повторный scaffold перезаписал vault.config.yaml")
	}
}

func TestVaultStateLine(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "vault", "00_System"), 0o755); err != nil {
		t.Fatal(err)
	}
	statePath := filepath.Join(dir, "vault", "00_System", "STATE.md")

	// Нет файла — тишина.
	if s := vaultStateLine(dir); s != "" {
		t.Errorf("нет STATE.md: ожидалась тишина, получено %q", s)
	}

	// Пустой стаб (плейсхолдеры) — тишина.
	if err := os.WriteFile(statePath, []byte(tmplProject("vault/STATE.md", "/tmp/myproj")), 0o644); err != nil {
		t.Fatal(err)
	}
	if s := vaultStateLine(dir); s != "" {
		t.Errorf("пустой стаб: ожидалась тишина, получено %q", s)
	}

	// Заполненный STATE — строка с датой и первым пунктом «Сейчас».
	filled := "# STATE — myproj\n\nupdated: 2026-10-03\n\n## Сейчас\n- пишем vault-гейт\n- и тесты\n"
	if err := os.WriteFile(statePath, []byte(filled), 0o644); err != nil {
		t.Fatal(err)
	}
	s := vaultStateLine(dir)
	if !strings.Contains(s, "2026-10-03") || !strings.Contains(s, "пишем vault-гейт") {
		t.Errorf("заполненный STATE: получено %q", s)
	}

	// Фолбэк на корневой STATE.md (де-факто-практика экосистемы) и
	// секция «Сейчас активно».
	dir2 := t.TempDir()
	rootState := "# STATE — живой указатель\n\nupdated: 2026-09-23\n\n## Сейчас активно\n\n### 1. Подзаголовок\n\n- **реальный пункт**\n"
	if err := os.WriteFile(filepath.Join(dir2, "STATE.md"), []byte(rootState), 0o644); err != nil {
		t.Fatal(err)
	}
	s2 := vaultStateLine(dir2)
	if !strings.Contains(s2, "2026-09-23") || !strings.Contains(s2, "реальный пункт") || strings.Contains(s2, "*") {
		t.Errorf("корневой STATE.md: получено %q", s2)
	}
}
