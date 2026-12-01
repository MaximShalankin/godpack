package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLocalStateSkipWorktreeAfterScaffold(t *testing.T) {
	base := t.TempDir()
	repo := filepath.Join(base, "repo")
	runGitTest(t, "init", "-q", repo)
	runGitTest(t, "-C", repo, "config", "user.email", "test@example.com")
	runGitTest(t, "-C", repo, "config", "user.name", "Test")
	files := map[string]string{
		"src/a.txt":                "x\n",
		"PAPERCUTS.md":             "parent\n",
		"vault/00_System/STATE.md": "parent state\n",
		"tickets/ticket-001.md":    "# Ticket-001\n",
		".mcp.json":                `{"mcpServers":{}}`,
	}
	for p, content := range files {
		full := filepath.Join(repo, p)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	runGitTest(t, "-C", repo, "add", ".")
	runGitTest(t, "-C", repo, "commit", "-qm", "init")

	wt := filepath.Join(base, "instances", "repo--i001")
	runGitTest(t, "-C", repo, "worktree", "add", "--no-checkout", wt, "-b", "inst/i001", "HEAD")
	runGitTest(t, "-C", wt, "sparse-checkout", "init", "--no-cone")
	runGitTest(t, "-C", wt, "sparse-checkout", "set", "--no-cone", "/*", "!/vault", "!/tickets", "!/PAPERCUTS.md")
	runGitTest(t, "-C", wt, "checkout", "-q")
	removeOpenInstanceLocalFiles(wt)
	// Имитация scaffold: пересоздание файлов сбрасывает skip-worktree.
	for p, content := range files {
		if strings.HasPrefix(p, "src/") {
			continue
		}
		full := filepath.Join(wt, p)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content+"child\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if out := strings.TrimSpace(runGitTest(t, "-C", wt, "ls-files", "--", ".mcp.json")); out == "" {
		t.Fatalf(".mcp.json must be tracked before ensure")
	}
	if err := ensureOpenInstanceLocalState(wt); err != nil {
		t.Fatal(err)
	}
	flags := runGitTest(t, "-C", wt, "ls-files", "-v", "--", "PAPERCUTS.md", "vault", "tickets", ".mcp.json")
	for _, want := range []string{"h PAPERCUTS.md", "h vault/00_System/STATE.md", "h tickets/ticket-001.md", "h .mcp.json"} {
		if !strings.Contains(flags, want) {
			t.Fatalf("assume-unchanged missing %q:\n%s", want, flags)
		}
	}
	if status := strings.TrimSpace(runGitTest(t, "-C", wt, "status", "--porcelain")); status != "" {
		t.Fatalf("local-state must stay out of status:\n%s", status)
	}
}

func TestInstanceVaultMaterializedFromBaseCommit(t *testing.T) {
	base := t.TempDir()
	repo := filepath.Join(base, "repo")
	runGitTest(t, "init", "-q", repo)
	runGitTest(t, "-C", repo, "config", "user.email", "test@example.com")
	runGitTest(t, "-C", repo, "config", "user.name", "Test")
	files := map[string]string{
		"vault/00_System/vault_schema.json": `{"version":2,"types":{"note":{},"result":{},"insight":{}}}`,
		"vault/00_System/STATE.md":          "# STATE — repo\n\nupdated: 2026-01-02\n\n## Сейчас\nparent state\n",
		"vault/10_Notes/20260101-note-x.md": "note\n",
		"vault/.index/chroma.sqlite3":       "generated\n",
	}
	for p, content := range files {
		full := filepath.Join(repo, p)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	runGitTest(t, "-C", repo, "add", ".")
	runGitTest(t, "-C", repo, "commit", "-qm", "init")

	wt := filepath.Join(base, "instances", "repo--i001")
	runGitTest(t, "-C", repo, "worktree", "add", "--no-checkout", wt, "-b", "inst/i001", "HEAD")
	runGitTest(t, "-C", wt, "sparse-checkout", "init", "--no-cone")
	runGitTest(t, "-C", wt, "sparse-checkout", "set", "--no-cone", "/*", "!/vault")
	runGitTest(t, "-C", wt, "checkout", "-q")
	removeOpenInstanceLocalFiles(wt)

	if err := materializeInstanceVault(wt, "HEAD", "repo--i001"); err != nil {
		t.Fatalf("materialize: %v", err)
	}
	schema, err := os.ReadFile(filepath.Join(wt, "vault/00_System/vault_schema.json"))
	if err != nil {
		t.Fatalf("schema: %v", err)
	}
	if !strings.Contains(string(schema), `"result"`) || !strings.Contains(string(schema), `"insight"`) {
		t.Fatalf("schema must be project v2, got:\n%s", schema)
	}
	if got, err := os.ReadFile(filepath.Join(wt, "vault/10_Notes/20260101-note-x.md")); err != nil || string(got) != "note\n" {
		t.Fatalf("note must be materialized: %v %q", err, got)
	}
	state, err := os.ReadFile(filepath.Join(wt, "vault/00_System/STATE.md"))
	if err != nil {
		t.Fatalf("state: %v", err)
	}
	if !strings.Contains(string(state), "# STATE — repo--i001") {
		t.Fatalf("STATE title must name instance:\n%s", state)
	}
	if !strings.Contains(string(state), "updated: "+time.Now().Format("2006-01-02")) {
		t.Fatalf("STATE must have today's date:\n%s", state)
	}
	if strings.Contains(string(state), "YYYY-MM-DD") {
		t.Fatalf("STATE must not keep placeholder:\n%s", state)
	}
	if _, err := os.Stat(filepath.Join(wt, "vault/.index")); !os.IsNotExist(err) {
		t.Fatalf("vault/.index must not be materialized (err=%v)", err)
	}
}
