package main

// cmd_migrateagents_test.go порция 2: план и применение
// миграции instruction-файлов по реестру.

import (
	"os"
	"path/filepath"
	"testing"
)

func writeAgentsTestFile(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
}

func agentsCfg(paths map[string]string) *Config {
	cfg := &Config{Sessions: map[string]*SessionInfo{}}
	for name, p := range paths {
		cfg.Sessions[name] = &SessionInfo{Path: p}
	}
	return cfg
}

func findAgentsItem(items []agentsMigrateItem, session string) agentsMigrateItem {
	for _, it := range items {
		if it.Session == session {
			return it
		}
	}
	t := testing.T{}
	t.Fatalf("нет %s в плане", session)
	return agentsMigrateItem{}
}

func TestPlanAgentsMigration(t *testing.T) {
	root := t.TempDir()
	legacy := filepath.Join(root, "legacy")     // CLAUDE.md → migrate
	stub := filepath.Join(root, "stubbed")      // AGENTS.md → stub
	okDir := filepath.Join(root, "ok")          // оба, CLAUDE.md = указатель
	conflict := filepath.Join(root, "conflict") // оба полные
	none := filepath.Join(root, "none")         // пусто
	wt := filepath.Join(root, "wt")             // worktree-инстанс
	home := os.Getenv("HOME")                   // исключён

	writeAgentsTestFile(t, legacy, "CLAUDE.md", "# правила проекта\n")
	writeAgentsTestFile(t, stub, "AGENTS.md", "# правила проекта\n")
	writeAgentsTestFile(t, okDir, "AGENTS.md", "# правила проекта\n")
	writeAgentsTestFile(t, okDir, "CLAUDE.md", claudeMdStub)
	writeAgentsTestFile(t, conflict, "AGENTS.md", "# новые правила\n")
	writeAgentsTestFile(t, conflict, "CLAUDE.md", "# старые правила\n")
	writeAgentsTestFile(t, wt, "CLAUDE.md", "# правила инстанса\n")
	writeAgentsTestFile(t, wt, ".git", "gitdir: /Users/x/main/.git/worktrees/i009\n")
	if err := os.MkdirAll(none, 0755); err != nil {
		t.Fatal(err)
	}

	items := planAgentsMigration(agentsCfg(map[string]string{
		"legacy": legacy, "stubbed": stub, "okproj": okDir,
		"conflicted": conflict, "empty": none, "inst": wt, "home": home,
		"samepath": legacy, "nopath": "",
	}))

	cases := map[string]agentsMigrateAction{
		"legacy":     agentsActMigrate,
		"stubbed":    agentsActStub,
		"okproj":     agentsActOk,
		"conflicted": agentsActConflict,
		"empty":      agentsActNone,
		"inst":       agentsActWorktree,
		"home":       agentsActExcluded,
		"samepath":   agentsActDup,
		"nopath":     agentsActNone,
	}
	for session, want := range cases {
		if got := findAgentsItem(items, session).Action; got != want {
			t.Errorf("%s: got %s, want %s", session, got, want)
		}
	}
}

func TestApplyAgentsMigrationMigrateAndStub(t *testing.T) {
	root := t.TempDir()
	legacy := filepath.Join(root, "legacy")
	stub := filepath.Join(root, "stubbed")
	okDir := filepath.Join(root, "ok")
	writeAgentsTestFile(t, legacy, "CLAUDE.md", "# правила проекта\n")
	writeAgentsTestFile(t, stub, "AGENTS.md", "# правила проекта\n")
	writeAgentsTestFile(t, okDir, "AGENTS.md", "# x\n")
	writeAgentsTestFile(t, okDir, "CLAUDE.md", claudeMdStub)

	items := []agentsMigrateItem{
		{Session: "legacy", Path: legacy, Action: agentsActMigrate},
		{Session: "stubbed", Path: stub, Action: agentsActStub},
		{Session: "okproj", Path: okDir, Action: agentsActOk},
	}
	if n := applyAgentsMigration(items); n != 2 {
		t.Fatalf("changed = %d, want 2", n)
	}

	// legacy: контент переехал в AGENTS.md без потерь, CLAUDE.md — stub
	got, err := os.ReadFile(filepath.Join(legacy, "AGENTS.md"))
	if err != nil || string(got) != "# правила проекта\n" {
		t.Fatalf("AGENTS.md после миграции: %q, %v", got, err)
	}
	got, err = os.ReadFile(filepath.Join(legacy, "CLAUDE.md"))
	if err != nil || string(got) != claudeMdStub {
		t.Fatalf("CLAUDE.md после миграции: %q, %v", got, err)
	}
	// stubbed: дописан только указатель, AGENTS.md не тронут
	got, err = os.ReadFile(filepath.Join(stub, "AGENTS.md"))
	if err != nil || string(got) != "# правила проекта\n" {
		t.Fatalf("AGENTS.md не должен меняться: %q, %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(stub, "CLAUDE.md")); err != nil {
		t.Fatalf("CLAUDE.md-stub не дописан: %v", err)
	}
	// ok: не тронут (файлы те же)
	got, _ = os.ReadFile(filepath.Join(okDir, "CLAUDE.md"))
	if string(got) != claudeMdStub {
		t.Fatalf("ok-проект изменился: %q", got)
	}
}
