package hooks

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tconfig "github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/contracts"
)

// : у проекта со своим check_vault.sh свой enum статусов тикетов;
// deny от vault-core не должен блокировать запись (plans).
func TestTicketsGatePrefersProjectChecker(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "tickets"), 0o755); err != nil {
		t.Fatal(err)
	}
	checker := filepath.Join(dir, "scripts", "check_vault.sh")
	if err := os.MkdirAll(filepath.Dir(checker), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(checker, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	cfg := &tconfig.Config{Enabled: true, GroupID: 1, Sessions: map[string]*tconfig.SessionInfo{
		"plans": {TopicID: 1, Path: dir},
	}}
	hd := &HookData{
		Cwd:           dir,
		HookEventName: "PreToolUse",
		ToolName:      "Write",
		ToolInput: HookToolInput{Raw: map[string]interface{}{
			"file_path": filepath.Join(dir, "tickets", "ticket-029.md"),
			"content":   "---\nstatus: active\n---\n# Ticket-029\n\n**Status:** in progress\n",
		}},
	}

	old := ticketsCheck
	t.Cleanup(func() { ticketsCheck = old })
	ticketsCheck = func(string, string, []byte, bool) contracts.Verdict {
		return contracts.Verdict{Deny: []string{"'active' не из словаря статусов"}}
	}

	// Со своим checker'ом deny понижается до warn (запись разрешена).
	d := AssessTicketsHookEvent(cfg, hd)
	if d == nil {
		t.Fatal("decision = nil, want warn")
	}
	if d.Deny != "" {
		t.Fatalf("deny must be downgraded, got %q", d.Deny)
	}
	if d.Warn == "" || !strings.Contains(d.Warn, "check_vault.sh") || !strings.Contains(d.Warn, "в приоритете") {
		t.Fatalf("warn = %q, want project-checker priority notice", d.Warn)
	}

	// Edit того же файла — тихий пропуск (без спама warn'ов).
	hd.ToolName = "Edit"
	hd.ToolInput = HookToolInput{Raw: map[string]interface{}{
		"file_path":  filepath.Join(dir, "tickets", "ticket-029.md"),
		"old_string": "x",
		"new_string": "y",
	}}
	// Для Edit нужен файл на диске, иначе содержимое не вычисляется.
	if err := os.WriteFile(filepath.Join(dir, "tickets", "ticket-029.md"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if d := AssessTicketsHookEvent(cfg, hd); d != nil && d.Deny != "" {
		t.Fatalf("edit must not be denied, got %+v", d)
	}

	// Без проектного checker'а deny остаётся deny.
	if err := os.Remove(checker); err != nil {
		t.Fatal(err)
	}
	hd.ToolName = "Write"
	hd.ToolInput = HookToolInput{Raw: map[string]interface{}{
		"file_path": filepath.Join(dir, "tickets", "ticket-029.md"),
		"content":   "---\nstatus: active\n---\n# Ticket-029\n",
	}}
	d = AssessTicketsHookEvent(cfg, hd)
	if d == nil || d.Deny == "" {
		t.Fatalf("without project checker: decision = %+v, want deny", d)
	}
}
