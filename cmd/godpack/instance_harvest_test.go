package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MaximShalankin/godpack/internal/instances"
)

func TestDuplicateAuditSkipsCaches(t *testing.T) {
	for _, p := range []string{".pytest_cache/README.md", ".mypy_cache/x.json", "harvest/a/b", ".venv/lib/x"} {
		if !skipAuditPath(p) {
			t.Fatalf("%s must be skipped by duplicate audit", p)
		}
	}
	if skipAuditPath("src/harness.py") {
		t.Fatal("source must not be skipped")
	}
}

func TestHarvestReportArchiveAndImport(t *testing.T) {
	isolateHome(t)
	base := t.TempDir()
	repo := filepath.Join(base, "repo")
	runGitTest(t, "init", "-q", repo)
	runGitTest(t, "-C", repo, "config", "user.email", "test@example.com")
	runGitTest(t, "-C", repo, "config", "user.name", "Test")
	if err := os.MkdirAll(filepath.Join(repo, "tickets"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(repo, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "tickets", "ticket-001.md"), []byte("# Ticket-001: Mother\n\n**Status:** OPEN\n**Date:** 2026-11-01\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "src", "harness.py"), []byte("print('harness')\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitTest(t, "-C", repo, "add", ".")
	runGitTest(t, "-C", repo, "commit", "-qm", "init")

	oldTopic, oldStart, oldAlive, oldScaffold, oldSend := instanceCreateTopic, instanceStartTmux, instanceTmuxAlive, instanceScaffold, instanceSendText
	t.Cleanup(func() {
		instanceCreateTopic, instanceStartTmux, instanceTmuxAlive, instanceScaffold, instanceSendText = oldTopic, oldStart, oldAlive, oldScaffold, oldSend
	})
	instanceCreateTopic = func(_ *Config, _ string) (int64, error) { return 777, nil }
	instanceStartTmux = func(_, _, _ string, _ bool) error { return nil }
	instanceTmuxAlive = func(string) bool { return true }
	instanceScaffold = func(string) {}
	instanceSendText = func(string, string) error { return nil }

	cfg := &Config{GroupID: 1, Sessions: map[string]*SessionInfo{"repo": {Path: repo, TopicID: 1}}}
	ctx := &ActionContext{Config: cfg, Session: "repo", IO: &fakeActionIO{}}
	if _, err := instanceNewWithZones(ctx, "HEAD", "test", "harvest", "", instances.Zones{}); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(base, "instances", "repo--i001")
	write := func(rel, content string) {
		full := filepath.Join(dest, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("inbox/2026-11-04_from-child.md", "operational\n")
	write("vault/10_Notes/20261104-note-idea.md", "---\nid: 20261104-note-idea\ntype: note\nstatus: actual\ntitle: Idea\ncreated: 2026-11-04\n---\n\nbody\n")
	write("tickets/ticket-007-child.md", "# Ticket-007: Child\n\n**Status:** OPEN\n**Date:** 2026-11-04\n\nbody\n")
	write("projects/073/harness.py", "print('harness')\n") // копия harness-файла

	report, err := harvestInstance(ctx, "i001", "vault,tickets")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(report); err != nil {
		t.Fatalf("report: %v", err)
	}
	if _, err := os.Stat(filepath.Join(repo, "harvest", "repo--i001", "local-state", "inbox", "2026-11-04_from-child.md")); err != nil {
		t.Fatalf("operational archive: %v", err)
	}
	notes, _ := filepath.Glob(filepath.Join(repo, "vault", "10_Notes", "*-from-repo-i001.md"))
	if len(notes) != 1 {
		t.Fatalf("imported vault notes = %v", notes)
	}
	note, _ := os.ReadFile(notes[0])
	stem := strings.TrimSuffix(filepath.Base(notes[0]), ".md")
	if !strings.Contains(string(note), "id: "+stem) || !strings.Contains(string(note), "source: repo--i001:vault/10_Notes/20261104-note-idea.md") {
		t.Fatalf("vault provenance/id missing:\n%s", note)
	}
	ticket := filepath.Join(repo, "tickets", "ticket-002-imported-repo-i001.md")
	body, err := os.ReadFile(ticket)
	if err != nil {
		t.Fatalf("imported ticket: %v", err)
	}
	if !strings.Contains(string(body), "imported from repo--i001:tickets/ticket-007-child.md") {
		t.Fatalf("ticket provenance missing:\n%s", body)
	}
	rep, _ := os.ReadFile(report)
	if !strings.Contains(string(rep), "## Imports") || !strings.Contains(string(rep), "ticket-002-imported-repo-i001.md") {
		t.Fatalf("report lacks imports:\n%s", rep)
	}
	if !strings.Contains(string(rep), "duplicate: `projects/073/harness.py` == `src/harness.py`") {
		t.Fatalf("report lacks duplicate audit:\n%s", rep)
	}
}
