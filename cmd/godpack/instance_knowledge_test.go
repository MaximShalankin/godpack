package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MaximShalankin/godpack/internal/instances"
)

func writeKnowledgeFile(t *testing.T, dest, rel, content string) {
	t.Helper()
	full := filepath.Join(dest, rel)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func knowledgeNote(body string) string {
	return "---\nid: note\ntype: note\nstatus: actual\ntitle: Note\ncreated: 2026-11-01\n---\n\n" + body + "\n"
}

func TestHarvestImportsOnlyNewOrModifiedKnowledge(t *testing.T) {
	repo, _, ctx := setupLifecycle(t)
	inheritedNote := knowledgeNote("inherited body")
	modifiedNote := knowledgeNote("base body")
	inheritedTicket := "# Ticket-001: Mother\n\n**Status:** OPEN\n**Date:** 2026-11-01\n\nmother\n"
	writeKnowledgeFile(t, repo, "vault/10_Notes/20261101-note-mother.md", inheritedNote)
	writeKnowledgeFile(t, repo, "vault/10_Notes/20261102-note-mother2.md", modifiedNote)
	writeKnowledgeFile(t, repo, "tickets/ticket-001.md", inheritedTicket)
	runGitTest(t, "-C", repo, "add", ".")
	runGitTest(t, "-C", repo, "commit", "-qm", "knowledge base")

	createLifecycleInstance(t, ctx)
	dest := filepath.Join(filepath.Dir(repo), "instances", "repo--i001")

	// inherited: материализованная копия parent (как git checkout HEAD -- vault)
	writeKnowledgeFile(t, dest, "vault/10_Notes/20261101-note-mother.md", inheritedNote)
	writeKnowledgeFile(t, dest, "tickets/ticket-001.md", inheritedTicket)
	// modified: правка унаследованной заметки
	writeKnowledgeFile(t, dest, "vault/10_Notes/20261102-note-mother2.md", knowledgeNote("EDITED by child"))
	// new: собственные файлы ребёнка
	writeKnowledgeFile(t, dest, "vault/10_Notes/20261103-note-child.md", knowledgeNote("child idea"))
	writeKnowledgeFile(t, dest, "tickets/ticket-007-child.md", "# Ticket-007: Child\n\n**Status:** OPEN\n**Date:** 2026-11-06\n\nchild\n")

	if _, err := harvestInstance(ctx, "i001", "vault,tickets"); err != nil {
		t.Fatal(err)
	}
	notes, _ := filepath.Glob(filepath.Join(repo, "vault", "10_Notes", "*-from-repo-i001.md"))
	if len(notes) != 2 {
		t.Fatalf("imported notes = %v, want modified+new only (2)", notes)
	}
	tickets, _ := filepath.Glob(filepath.Join(repo, "tickets", "ticket-*-imported-repo-i001.md"))
	if len(tickets) != 1 {
		t.Fatalf("imported tickets = %v, want child ticket only (1)", tickets)
	}
	report, err := os.ReadFile(filepath.Join(repo, "harvest", "repo--i001", "harvest-report.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"inherited: 2", "new: 2", "modified: 1", "не импортируются"} {
		if !strings.Contains(string(report), want) {
			t.Fatalf("report missing %q:\n%s", want, report)
		}
	}

	// Повторный импорт идемпотентен: те же 2 заметки / 1 тикет.
	if _, err := harvestInstance(ctx, "i001", "vault,tickets"); err != nil {
		t.Fatal(err)
	}
	notes, _ = filepath.Glob(filepath.Join(repo, "vault", "10_Notes", "*-from-repo-i001.md"))
	if len(notes) != 2 {
		t.Fatalf("re-import duplicated notes: %v", notes)
	}
	tickets, _ = filepath.Glob(filepath.Join(repo, "tickets", "ticket-*-imported-repo-i001.md"))
	if len(tickets) != 1 {
		t.Fatalf("re-import duplicated tickets: %v", tickets)
	}
	report, _ = os.ReadFile(filepath.Join(repo, "harvest", "repo--i001", "harvest-report.md"))
	if !strings.Contains(string(report), "уже импортировано") {
		t.Fatalf("report must mention dedup:\n%s", report)
	}
}

func TestMergeReviewPromptIncludesKnowledge(t *testing.T) {
	repo, cfg, ctx := setupLifecycle(t)
	createLifecycleInstance(t, ctx)
	dest := filepath.Join(filepath.Dir(repo), "instances", "repo--i001")
	writeKnowledgeFile(t, dest, "vault/10_Notes/20261106-note-child.md", knowledgeNote("review me"))

	childCtx := &ActionContext{Config: cfg, Session: "repo--i001", IO: &fakeActionIO{}}
	snap, err := collectMergeReview(childCtx, "repo--i001", "repo")
	if err != nil {
		t.Fatal(err)
	}
	if !snap.KnowBaseline || snap.KnowStats.New != 1 || snap.KnowStats.importable() != 1 {
		t.Fatalf("knowledge snapshot = baseline %v stats %+v", snap.KnowBaseline, snap.KnowStats)
	}
	prompt := formatMergeReviewPrompt(snap)
	for _, want := range []string{
		"Knowledge ребёнка",
		"vault/10_Notes/20261106-note-child.md",
		"godpack instance harvest i001 --import vault,tickets",
		"godpack instance finish i001 --import vault,tickets",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("prompt missing %q:\n%s", want, prompt)
		}
	}
}

func TestFinishWithImportKnowledge(t *testing.T) {
	repo, _, ctx := setupLifecycle(t)
	createLifecycleInstance(t, ctx)
	dest := filepath.Join(filepath.Dir(repo), "instances", "repo--i001")
	writeKnowledgeFile(t, dest, "vault/10_Notes/20261106-note-child.md", knowledgeNote("finish import"))

	if err := finishInstanceWithImport(ctx, "i001", instances.ClaimMerged, false, true, "vault"); err != nil {
		t.Fatal(err)
	}
	notes, _ := filepath.Glob(filepath.Join(repo, "vault", "10_Notes", "*-from-repo-i001.md"))
	if len(notes) != 1 {
		t.Fatalf("finish --import vault must import note before worktree removal: %v", notes)
	}
	io := ctx.IO.(*fakeActionIO)
	last := ""
	if len(io.info) > 0 {
		last = io.info[len(io.info)-1]
	}
	if !strings.Contains(last, "knowledge: импортировано 1") {
		t.Fatalf("final receipt must mention imported knowledge:\n%s", last)
	}
}

func TestKnowledgeReceiptLineNotImported(t *testing.T) {
	line := knowledgeReceiptLine(harvestResult{
		Baseline: true,
		Stats:    knowledgeStats{New: 2, Modified: 1, Inherited: 31},
	})
	if !strings.Contains(line, "2 new / 1 modified") || !strings.Contains(line, "НЕ импортированы") {
		t.Fatalf("receipt line = %q", line)
	}
}
