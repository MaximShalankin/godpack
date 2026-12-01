package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// порция 1: новый проект скаффолдится как AGENTS.md (полный
// шаблон) + CLAUDE.md-указатель (ровно @AGENTS.md). Существующие проекты
// не мигрируются здесь — только недостающий stub рядом с уже мигрированным
// AGENTS.md.
func TestEnsureAgentsMdFreshProject(t *testing.T) {
	dir := t.TempDir()

	ensureAgentsMd(dir)

	agents, err := os.ReadFile(filepath.Join(dir, "AGENTS.md"))
	if err != nil {
		t.Fatalf("AGENTS.md not created: %v", err)
	}
	// Полный шаблон: маркеры всех секций, от которых зависит сессия проекта.
	for _, marker := range []string{
		"telegram_out/",
		"## Inbox-протокол",
		"## Vault (память проекта)",
		"## GODPACK.md",
		"## AskUserQuestion is disabled",
		"## Log papercuts",
	} {
		if !strings.Contains(string(agents), marker) {
			t.Errorf("AGENTS.md template missing %q, got:\n%s", marker, agents)
		}
	}

	// CLAUDE.md — байт-в-байт указатель: двойная загрузка инструкций
	// запрещена (при живом CLAUDE.md Claude игнорирует AGENTS.md нативно).
	claude, err := os.ReadFile(filepath.Join(dir, "CLAUDE.md"))
	if err != nil {
		t.Fatalf("CLAUDE.md stub not created: %v", err)
	}
	if string(claude) != "@AGENTS.md\n" {
		t.Errorf("CLAUDE.md stub = %q, want exactly \"@AGENTS.md\\n\"", claude)
	}
}

// Повторный прогон не меняет файлы — даже если их отредактировали руками
// (инвариант: существующие файлы не правятся).
func TestEnsureAgentsMdIdempotent(t *testing.T) {
	dir := t.TempDir()
	ensureAgentsMd(dir)

	custom := "# мой AGENTS.md\nсвои конвенции\n"
	if err := os.WriteFile(filepath.Join(dir, "AGENTS.md"), []byte(custom), 0o644); err != nil {
		t.Fatal(err)
	}
	customStub := "@AGENTS.md\n"
	_ = os.WriteFile(filepath.Join(dir, "CLAUDE.md"), []byte(customStub), 0o644)

	ensureAgentsMd(dir)

	if got, _ := os.ReadFile(filepath.Join(dir, "AGENTS.md")); string(got) != custom {
		t.Errorf("ensureAgentsMd overwrote existing AGENTS.md, got:\n%s", got)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "CLAUDE.md")); string(got) != customStub {
		t.Errorf("ensureAgentsMd overwrote existing CLAUDE.md, got:\n%s", got)
	}
}

// Легаси-проект с живым CLAUDE.md не трогаем: скаффолд-шаблон рядом с
// настоящими конвенциями расползался бы на два источника. Миграция реестра
// — отдельная команда (порция 2).
func TestEnsureAgentsMdSkipsLegacyClaudeProject(t *testing.T) {
	dir := t.TempDir()
	legacy := "# конвенции проекта\nсвои правила\n"
	if err := os.WriteFile(filepath.Join(dir, "CLAUDE.md"), []byte(legacy), 0o644); err != nil {
		t.Fatal(err)
	}

	ensureAgentsMd(dir)

	if _, err := os.Stat(filepath.Join(dir, "AGENTS.md")); !os.IsNotExist(err) {
		t.Errorf("AGENTS.md created next to legacy CLAUDE.md (err=%v)", err)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "CLAUDE.md")); err != nil || string(got) != legacy {
		t.Errorf("legacy CLAUDE.md changed: err=%v got=%q", err, got)
	}
}

// Уже мигрированный проект (AGENTS.md есть, CLAUDE.md нет): дописывается
// только stub, AGENTS.md не правится.
func TestEnsureAgentsMdAddsOnlyStub(t *testing.T) {
	dir := t.TempDir()
	migrated := "# migrated AGENTS.md\n"
	if err := os.WriteFile(filepath.Join(dir, "AGENTS.md"), []byte(migrated), 0o644); err != nil {
		t.Fatal(err)
	}

	ensureAgentsMd(dir)

	if got, _ := os.ReadFile(filepath.Join(dir, "AGENTS.md")); string(got) != migrated {
		t.Errorf("existing AGENTS.md modified, got:\n%s", got)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "CLAUDE.md")); err != nil || string(got) != "@AGENTS.md\n" {
		t.Errorf("CLAUDE.md stub not added: err=%v got=%q", err, got)
	}
}
