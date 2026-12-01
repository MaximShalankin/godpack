package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// ensureRegistryMd creates a stub GODPACK.md named after the project dir, and
// never overwrites an existing (already filled-in) file.
func TestEnsureGodpackMd(t *testing.T) {
	dir := t.TempDir()
	proj := filepath.Join(dir, "myproj")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}

	ensureRegistryMd(proj)
	data, err := os.ReadFile(filepath.Join(proj, "GODPACK.md"))
	if err != nil {
		t.Fatalf("GODPACK.md not created: %v", err)
	}
	if !strings.Contains(string(data), "# myproj") {
		t.Errorf("stub missing project name header, got:\n%s", data)
	}
	if !strings.Contains(string(data), "Что:") {
		t.Errorf("stub missing template fields, got:\n%s", data)
	}

	// Second call must not touch an existing file.
	custom := "# myproj\n\nЧто: заполнено вручную\n"
	if err := os.WriteFile(filepath.Join(proj, "GODPACK.md"), []byte(custom), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	ensureRegistryMd(proj)
	data, _ = os.ReadFile(filepath.Join(proj, "GODPACK.md"))
	if string(data) != custom {
		t.Errorf("ensureRegistryMd overwrote existing file, got:\n%s", data)
	}
}

// Legacy note: an existing TGTMUX.md is left alone and no GODPACK.md is
// created next to it.
func TestEnsureRegistryMdLegacy(t *testing.T) {
	proj := t.TempDir()
	legacy := "# myproj\n\nЧто: legacy TGTMUX.md\n"
	if err := os.WriteFile(filepath.Join(proj, "TGTMUX.md"), []byte(legacy), 0o644); err != nil {
		t.Fatal(err)
	}
	ensureRegistryMd(proj)
	if _, err := os.Stat(filepath.Join(proj, "GODPACK.md")); !os.IsNotExist(err) {
		t.Fatalf("GODPACK.md must not be created next to legacy TGTMUX.md, err=%v", err)
	}
	data, _ := os.ReadFile(filepath.Join(proj, "TGTMUX.md"))
	if string(data) != legacy {
		t.Fatalf("legacy TGTMUX.md modified:\n%s", data)
	}
}

// ensureProjectScaffold must create the full project skeleton — telegram_out/,
// inbox/archive/, vault/ and tickets/ skeletons,
// AGENTS.md with a CLAUDE.md pointer, GODPACK.md and
// PAPERCUTS.md stubs — from any callsite, including a
// workdir that does not exist yet, and must never overwrite existing files.
// Regression test for: the /new and restartSession paths used to miss
// inbox/ or the whole skeleton.
func TestEnsureProjectScaffold(t *testing.T) {
	isolateHome(t)
	dir := t.TempDir()
	proj := filepath.Join(dir, "newproj") // deliberately not created yet

	ensureProjectScaffold(proj)

	for _, p := range []string{
		filepath.Join(proj, "telegram_out"),
		filepath.Join(proj, "inbox", "archive"),
		filepath.Join(proj, "vault", "00_System"),
		filepath.Join(proj, "vault", "10_Notes"),
		filepath.Join(proj, "vault", "50_Results"),
		filepath.Join(proj, "vault", "60_Insights"),
		filepath.Join(proj, "vault", "90_Archive"),
		filepath.Join(proj, "tickets"),
	} {
		fi, err := os.Stat(p)
		if err != nil {
			t.Errorf("scaffold: %s not created: %v", p, err)
			continue
		}
		if !fi.IsDir() {
			t.Errorf("scaffold: %s is not a directory", p)
		}
	}
	for _, p := range []string{
		"AGENTS.md",
		"CLAUDE.md",
		"GODPACK.md",
		"PAPERCUTS.md",
		filepath.Join("vault", "00_System", "README.md"),
		filepath.Join("vault", "00_System", "STATE.md"),
		filepath.Join("vault", "00_System", "vault_schema.json"),
		filepath.Join("tickets", "readme.md"),
	} {
		data, err := os.ReadFile(filepath.Join(proj, p))
		if err != nil {
			t.Errorf("scaffold: %s not created: %v", p, err)
			continue
		}
		if len(data) == 0 {
			t.Errorf("scaffold: %s is empty", p)
		}
	}

	// AGENTS.md must carry the rules the project session relies on —
	// otherwise it doesn't know the protocols exist; CLAUDE.md is a
	// one-line pointer, not a second copy.
	data, err := os.ReadFile(filepath.Join(proj, "AGENTS.md"))
	if err != nil {
		t.Fatalf("ReadFile AGENTS.md: %v", err)
	}
	for _, rule := range []string{"## Inbox-протокол", "## Vault (память проекта)", "## Log papercuts"} {
		if !strings.Contains(string(data), rule) {
			t.Errorf("AGENTS.md template missing %q, got:\n%s", rule, data)
		}
	}
	stub, err := os.ReadFile(filepath.Join(proj, "CLAUDE.md"))
	if err != nil {
		t.Fatalf("ReadFile CLAUDE.md: %v", err)
	}
	if string(stub) != "@AGENTS.md\n" {
		t.Errorf("CLAUDE.md = %q, want exactly \"@AGENTS.md\\n\"", stub)
	}

	// STATE.md is a per-project stub (project name substituted).
	state, err := os.ReadFile(filepath.Join(proj, "vault", "00_System", "STATE.md"))
	if err != nil {
		t.Fatalf("ReadFile STATE.md: %v", err)
	}
	if !strings.Contains(string(state), "# STATE — newproj") {
		t.Errorf("STATE.md stub missing project name, got:\n%s", state)
	}

	// Idempotent: a second call must not touch filled-in files.
	custom := "# newproj\n\nЧто: заполнено вручную\n"
	if err := os.WriteFile(filepath.Join(proj, "GODPACK.md"), []byte(custom), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	stateCustom := "# STATE — newproj\n\nupdated: 2026-10-03\n\n## Сейчас\nпишем тесты\n"
	if err := os.WriteFile(filepath.Join(proj, "vault", "00_System", "STATE.md"), []byte(stateCustom), 0o644); err != nil {
		t.Fatalf("WriteFile STATE.md: %v", err)
	}
	ensureProjectScaffold(proj)
	data, _ = os.ReadFile(filepath.Join(proj, "GODPACK.md"))
	if string(data) != custom {
		t.Errorf("ensureProjectScaffold overwrote existing GODPACK.md, got:\n%s", data)
	}
	state, _ = os.ReadFile(filepath.Join(proj, "vault", "00_System", "STATE.md"))
	if string(state) != stateCustom {
		t.Errorf("ensureProjectScaffold overwrote existing STATE.md, got:\n%s", state)
	}
}

// : $HOME — не проект. Сессия, запущенная в домашнем каталоге, не
// должна создавать там CLAUDE.md, .mcp.json или vault/: эти файлы видны
// всем сессиям ниже по дереву (в инциденте 2026-11-07 домашний vault-MCP
// указывал на домашний каталог пользователя).
func TestEnsureProjectScaffoldSkipsHome(t *testing.T) {
	home := isolateHome(t)
	ensureProjectScaffold(home)
	for _, p := range []string{
		"AGENTS.md", "CLAUDE.md", "GODPACK.md", "PAPERCUTS.md", ".mcp.json",
		"vault", "tickets", "telegram_out", "inbox",
	} {
		if _, err := os.Stat(filepath.Join(home, p)); !os.IsNotExist(err) {
			t.Errorf("scaffold must not create %s in $HOME (stat err=%v)", p, err)
		}
	}
}

// : если vault уже живёт по своей конвенции (есть заметки), схема
// не создаётся — иначе гейт включает чужие правила и блокирует записи
// (реальный случай: 138 заметок и собственная схема v1).
func TestEnsureVaultSkeletonSkipsSchemaWhenNotesExist(t *testing.T) {
	dir := t.TempDir()
	note := filepath.Join(dir, "vault", "20_Sources", "20260809-0900-source-judging.md")
	if err := os.MkdirAll(filepath.Dir(note), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(note, []byte("# source\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	ensureVaultSkeleton(dir)

	schemaPath := filepath.Join(dir, "vault", "00_System", "vault_schema.json")
	if _, err := os.Stat(schemaPath); !os.IsNotExist(err) {
		t.Fatalf("schema scaffolded over an existing vault (stat err=%v)", err)
	}
	// Скелет остальных файлов при этом создаётся.
	if _, err := os.Stat(filepath.Join(dir, "vault", "00_System", "README.md")); err != nil {
		t.Errorf("README not scaffolded: %v", err)
	}
	// Заметка не тронута.
	if data, err := os.ReadFile(note); err != nil || string(data) != "# source\n" {
		t.Errorf("existing note changed: %v %q", err, data)
	}
}

// Vault skeleton: the schema is the write-gate switch — it must
// be valid JSON with the generic note type; a project-extended schema must
// survive later scaffold calls untouched.
func TestEnsureVaultSkeleton(t *testing.T) {
	dir := t.TempDir()

	ensureVaultSkeleton(dir)

	schemaPath := filepath.Join(dir, "vault", "00_System", "vault_schema.json")
	raw, err := os.ReadFile(schemaPath)
	if err != nil {
		t.Fatalf("vault_schema.json not created: %v", err)
	}
	var schema struct {
		Naming string                     `json:"naming"`
		Types  map[string]json.RawMessage `json:"types"`
	}
	if err := json.Unmarshal(raw, &schema); err != nil {
		t.Fatalf("vault_schema.json is not valid JSON: %v", err)
	}
	if schema.Naming != "{YYYYMMDD}-{type}-{slug}.md" {
		t.Errorf("naming = %q, want placeholder naming", schema.Naming)
	}
	if _, ok := schema.Types["note"]; !ok {
		t.Errorf("generic schema must define the note type, got types=%v", schema.Types)
	}

	// A project-extended schema must survive the next scaffold call.
	custom := `{"version": 9, "naming": "{YYYYMMDD}-{type}-{slug}.md", "types": {"note": {"dir": "10_Notes"}}}`
	if err := os.WriteFile(schemaPath, []byte(custom), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	ensureVaultSkeleton(dir)
	if got, _ := os.ReadFile(schemaPath); string(got) != custom {
		t.Errorf("ensureVaultSkeleton overwrote existing vault_schema.json, got:\n%s", got)
	}
}

// New AGENTS.md files must carry the GODPACK.md maintenance rule,
// so project sessions know to fill in and update GODPACK.md.
func TestEnsureAgentsMdContainsGodpackRule(t *testing.T) {
	dir := t.TempDir()
	ensureAgentsMd(dir)
	data, err := os.ReadFile(filepath.Join(dir, "AGENTS.md"))
	if err != nil {
		t.Fatalf("AGENTS.md not created: %v", err)
	}
	if !strings.Contains(string(data), "## GODPACK.md") {
		t.Errorf("AGENTS.md template missing GODPACK.md rule, got:\n%s", data)
	}
}
