package main

// tickets_gate_test.go — хук-гейт тикетов (порция 2):
// vault-core check через фейковый бинарь на PATH (контракт exit-кодов).
// Фолбэк «валидатор недоступен» покрыт в internal/contracts.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeVaultCoreOnPATH — скрипт vault-core с заданным payload/exit-кодом
// первым на PATH (контракт вызова — internal/contracts).
func fakeVaultCoreOnPATH(t *testing.T, payload, exitCode string) {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "vault-core")
	ctl := filepath.Join(dir, "payload.json")
	if err := os.WriteFile(ctl, []byte(payload), 0o644); err != nil {
		t.Fatal(err)
	}
	body := "#!/bin/sh\ncat \"" + ctl + "\"\nexit " + exitCode + "\n"
	if err := os.WriteFile(bin, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// ticketsFixture — проект реестра с tickets/ во временной папке.
func ticketsFixture(t *testing.T) (cfg *Config, projDir string) {
	t.Helper()
	projDir = t.TempDir()
	if err := os.MkdirAll(filepath.Join(projDir, "tickets"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg = &Config{GroupID: -100, Sessions: map[string]*SessionInfo{
		"alpha": {Path: projDir},
	}}
	return cfg, projDir
}

func TestTicketsGateDenyOnNew(t *testing.T) {
	fakeVaultCoreOnPATH(t,
		`[{"valid":false,"problems":["нет строки статуса: **Status:** <enum>"],"warnings":[]}]`, "1")
	cfg, projDir := ticketsFixture(t)
	dst := filepath.Join(projDir, "tickets", "ticket-001.md")

	// Создание тикета без валидного Status — deny с причиной (приёмка
	// из запроса vault-core).
	d := ticketsAssessHookEvent(cfg, inboxHookEvent("PreToolUse", "Write", projDir, map[string]interface{}{
		"file_path": dst, "content": "# Ticket-001: Плохой\n\nтекст\n",
	}))
	if d == nil || d.Deny == "" || !strings.Contains(d.Deny, "нет строки статуса") {
		t.Fatalf("ожидался deny, got %+v", d)
	}

	// backlog-файл вне серии — вне контракта (спека: outside_series).
	d = ticketsAssessHookEvent(cfg, inboxHookEvent("PreToolUse", "Write", projDir, map[string]interface{}{
		"file_path": filepath.Join(projDir, "tickets", "tooling-backlog.md"), "content": "anything",
	}))
	if d != nil {
		t.Fatalf("backlog не должен валидироваться, got %+v", d)
	}

	// путь вне tickets/ — аддитивность.
	d = ticketsAssessHookEvent(cfg, inboxHookEvent("PreToolUse", "Write", projDir, map[string]interface{}{
		"file_path": filepath.Join(projDir, "README.md"), "content": "hi",
	}))
	if d != nil {
		t.Fatalf("вне tickets/ — nil, got %+v", d)
	}
}

func TestTicketsGatePassAndWarn(t *testing.T) {
	fakeVaultCoreOnPATH(t,
		`[{"valid":true,"problems":[],"warnings":["статус 'ЗАКРЫТ.' не распознан"]}]`, "0")
	cfg, projDir := ticketsFixture(t)
	dst := filepath.Join(projDir, "tickets", "ticket-002.md")

	// Правка существующего: мягкий legacy — warn, не deny.
	if err := os.WriteFile(dst, []byte("# Ticket-002: Старый\n\n**Status:** ЗАКРЫТ.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	d := ticketsAssessHookEvent(cfg, inboxHookEvent("PreToolUse", "Write", projDir, map[string]interface{}{
		"file_path": dst, "content": "# Ticket-002: Старый\n\n**Status:** ЗАКРЫТ.\n\nправка\n",
	}))
	if d == nil || d.Warn == "" || d.Deny != "" {
		t.Fatalf("ожидался warn без deny, got %+v", d)
	}
}

func TestTicketsGatePostToolUseIgnored(t *testing.T) {
	fakeVaultCoreOnPATH(t, `[{"valid":false,"problems":["x"]}]`, "1")
	cfg, projDir := ticketsFixture(t)
	d := ticketsAssessHookEvent(cfg, inboxHookEvent("PostToolUse", "Write", projDir, map[string]interface{}{
		"file_path": filepath.Join(projDir, "tickets", "ticket-003.md"), "content": "x",
	}))
	if d != nil {
		t.Fatalf("PostToolUse не гейтится (порция 2 — PreToolUse), got %+v", d)
	}
}
