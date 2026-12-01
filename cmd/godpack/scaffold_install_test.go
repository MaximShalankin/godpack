package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// : a brand-new project gets git, .gitignore, the ticket header
// contract and the creation reason in GODPACK.md.
func TestEnsureProjectScaffoldInitializesGit(t *testing.T) {
	isolateHome(t)
	proj := filepath.Join(t.TempDir(), "base_hardware")
	ensureProjectScaffoldReason(proj, "Учётная база парка железа\nвторая строка")

	if _, err := os.Stat(filepath.Join(proj, ".git")); err != nil {
		t.Fatalf(".git not created: %v", err)
	}
	out, err := gitOutput(proj, "log", "--oneline", "-1")
	if err != nil {
		t.Fatalf("git log: %v", err)
	}
	if !strings.Contains(out, "initial godpack scaffold") {
		t.Errorf("first commit missing, log=%q", out)
	}

	gitignore, err := os.ReadFile(filepath.Join(proj, ".gitignore"))
	if err != nil {
		t.Fatalf(".gitignore: %v", err)
	}
	for _, want := range []string{"vault/.index/", "vault/.kg/", "telegram_out/", ".DS_Store"} {
		if !strings.Contains(string(gitignore), want) {
			t.Errorf(".gitignore missing %q:\n%s", want, gitignore)
		}
	}

	readme, err := os.ReadFile(filepath.Join(proj, "tickets", "readme.md"))
	if err != nil {
		t.Fatalf("tickets/readme.md: %v", err)
	}
	for _, want := range []string{"**Status:**", "**Date:**", "ticket-<NNN>"} {
		if !strings.Contains(string(readme), want) {
			t.Errorf("tickets/readme.md missing %q:\n%s", want, readme)
		}
	}

	note, err := os.ReadFile(filepath.Join(proj, "GODPACK.md"))
	if err != nil {
		t.Fatalf("GODPACK.md: %v", err)
	}
	if !strings.Contains(string(note), "Что: Учётная база парка железа") {
		t.Errorf("GODPACK.md missing reason:\n%s", note)
	}
	if strings.Contains(string(note), "YYYY-MM-DD") {
		t.Errorf("GODPACK.md still has a date placeholder:\n%s", note)
	}
	if !strings.Contains(string(note), "Обновлено: ") {
		t.Errorf("GODPACK.md missing update date:\n%s", note)
	}
}

// Existing (non-empty) directories are user projects: no implicit git init.
func TestEnsureProjectScaffoldSkipsGitForExistingDir(t *testing.T) {
	isolateHome(t)
	proj := t.TempDir()
	if err := os.WriteFile(filepath.Join(proj, "notes.txt"), []byte("keep\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ensureProjectScaffold(proj)
	if _, err := os.Stat(filepath.Join(proj, ".git")); !os.IsNotExist(err) {
		t.Fatalf("git init must not run in a non-empty existing project (err=%v)", err)
	}
}

// A project inside an existing repository must not get a nested .git.
func TestEnsureGitRepoSkipsNestedRepository(t *testing.T) {
	isolateHome(t)
	parent := t.TempDir()
	if _, err := gitOutput(parent, "init"); err != nil {
		t.Skipf("git unavailable: %v", err)
	}
	child := filepath.Join(parent, "sub")
	if err := os.MkdirAll(child, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(child, "x"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	ensureGitRepo(child)
	if _, err := os.Stat(filepath.Join(child, ".git")); !os.IsNotExist(err) {
		t.Fatalf("nested .git created (err=%v)", err)
	}
}

// : absolute-path vault MCP server is replaced with the stable
// ~/bin/vault-mcp wrapper, preserving other servers.
func TestEnsureMCPWrapperConfig(t *testing.T) {
	home := isolateHome(t)
	bin := filepath.Join(home, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	core := filepath.Join(bin, "vault-core")
	if err := os.WriteFile(core, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	proj := t.TempDir()
	original := map[string]any{
		"mcpServers": map[string]any{
			"vault": map[string]any{
				"command": "/usr/bin/python3",
				"args":    []string{"-m", "vault_core.mcp", "--project", proj},
			},
			"other": map[string]any{"command": "other-server"},
		},
	}
	data, err := json.Marshal(original)
	if err != nil {
		t.Fatal(err)
	}
	mcpPath := filepath.Join(proj, ".mcp.json")
	if err := os.WriteFile(mcpPath, data, 0o644); err != nil {
		t.Fatal(err)
	}

	ensureMCPWrapperConfig(proj)

	var got struct {
		MCPServers map[string]struct {
			Command string   `json:"command"`
			Args    []string `json:"args"`
		} `json:"mcpServers"`
	}
	raw, err := os.ReadFile(mcpPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("invalid .mcp.json after normalization: %v\n%s", err, raw)
	}
	wrapper := filepath.Join(home, "bin", "vault-mcp")
	if got.MCPServers["vault"].Command != wrapper {
		t.Errorf("vault command = %q, want %q", got.MCPServers["vault"].Command, wrapper)
	}
	if len(got.MCPServers["vault"].Args) != 0 {
		t.Errorf("vault args must be empty, got %v", got.MCPServers["vault"].Args)
	}
	if got.MCPServers["other"].Command != "other-server" {
		t.Errorf("other MCP server was not preserved: %+v", got.MCPServers["other"])
	}

	script, err := os.ReadFile(wrapper)
	if err != nil {
		t.Fatalf("wrapper not created: %v", err)
	}
	if !strings.Contains(string(script), core) || !strings.Contains(string(script), "CLAUDE_PROJECT_DIR") {
		t.Errorf("unexpected wrapper content:\n%s", script)
	}
	fi, err := os.Stat(wrapper)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm()&0o111 == 0 {
		t.Errorf("wrapper is not executable: %v", fi.Mode())
	}
}
