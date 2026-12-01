package main

// tickets_watch_test.go — in.tickets.change: базовая
// линия без эмиссии, modified/created/deleted, сброс без подписчиков.

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestTicketsWatcherEmitsChanges(t *testing.T) {
	isolateHome(t)
	oldActive := pinsBusActive
	pinsBusActive = true
	t.Cleanup(func() { pinsBusActive = oldActive })

	sub, err := pinsBus.Subscribe("in.tickets.change", 16)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()

	proj := t.TempDir()
	dir := filepath.Join(proj, "tickets")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(path, body string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	file1 := filepath.Join(dir, "ticket-001.md")
	write(file1, "# Ticket-001: A\n\n**Status:** OPEN\n")

	cfg := &Config{Sessions: map[string]*SessionInfo{"proj": {Path: proj}}}
	w := &ticketsWatcher{}
	w.scan(cfg, time.Now()) // базовая линия — без событий
	if events, _ := sub.Poll(); len(events) != 0 {
		t.Fatalf("baseline: %d событий", len(events))
	}

	write(file1, "# Ticket-001: A\n\n**Status:** DONE\n\nextra\n")
	w.scan(cfg, time.Now())
	events, _ := sub.Poll()
	if len(events) != 1 {
		t.Fatalf("modified: %d событий", len(events))
	}
	p := events[0].PayloadMap()
	if p["change"] != "modified" || p["status"] != "DONE" || p["ticket"] != "ticket-001.md" {
		t.Fatalf("modified payload: %v", p)
	}

	file2 := filepath.Join(dir, "ticket-002.md")
	write(file2, "# Ticket-002: B\n\n**Status:** OPEN\n")
	w.scan(cfg, time.Now())
	events, _ = sub.Poll()
	if len(events) != 1 || events[0].PayloadMap()["change"] != "created" {
		t.Fatalf("created: %v", events)
	}

	if err := os.Remove(file2); err != nil {
		t.Fatal(err)
	}
	w.scan(cfg, time.Now())
	events, _ = sub.Poll()
	if len(events) != 1 || events[0].PayloadMap()["change"] != "deleted" {
		t.Fatalf("deleted: %v", events)
	}

	// Без подписчиков baseline сбрасывается: повторная подписка не даёт
	// шторм created.
	sub.Close()
	w.scan(cfg, time.Now())
	if w.initialized {
		t.Fatal("baseline не сброшен без подписчиков")
	}
}
