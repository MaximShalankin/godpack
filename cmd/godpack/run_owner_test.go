package main

// run_owner_test.go —: прогон принадлежит сессии-воркеру; чужая
// сессия в том же checkout не мутирует стадии/гейты/статус.

import (
	"strings"
	"testing"

	"github.com/MaximShalankin/godpack/internal/recipes"
)

func TestOwnerDecision(t *testing.T) {
	cases := []struct {
		name                        string
		ownerSID, workerPane        string
		callerSID, callerPane, want string // want: "allow" | "allow-no-id" | "deny"
	}{
		{"owner по сессии", "bookworm", "%195", "bookworm", "", "allow"},
		{"owner по pane", "bookworm", "%195", "", "%195", "allow"},
		{"чужая сессия", "bookworm", "%195", "tgtmux", "", "deny"},
		{"чужой pane", "bookworm", "%195", "", "%7", "deny"},
		{"нет идентичности", "bookworm", "%195", "", "", "allow-no-id"},
		{"чужая сессия + pane", "bookworm", "%195", "tgtmux", "%7", "deny"},
		{"pane воркера неизвестен, чужой pane", "bookworm", "", "", "%7", "deny"},
		{"pane воркера неизвестен, своя сессия", "bookworm", "", "bookworm", "", "allow"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			allow, noID := ownerDecision(c.ownerSID, c.workerPane, c.callerSID, c.callerPane)
			got := "deny"
			switch {
			case allow && noID:
				got = "allow-no-id"
			case allow:
				got = "allow"
			}
			if got != c.want {
				t.Fatalf("got %s (allow=%v noID=%v), want %s", got, allow, noID, c.want)
			}
		})
	}
}

func TestEnsureRunOwner(t *testing.T) {
	m := recipes.Meta{RunID: "r1", Recipe: "bookworm", SID: "bookworm", StartedBy: "session:tgtmux", Status: recipes.RunStatusRunning}

	t.Run("своя сессия — ок", func(t *testing.T) {
		t.Setenv("GODPACK_SESSION", "bookworm")
		t.Setenv("TMUX_PANE", "")
		if err := ensureRunOwner(m, false); err != nil {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("чужая сессия — отказ", func(t *testing.T) {
		t.Setenv("GODPACK_SESSION", "tgtmux")
		t.Setenv("TMUX_PANE", "")
		err := ensureRunOwner(m, false)
		if err == nil || !strings.Contains(err.Error(), "не правят прогон") {
			t.Fatalf("err = %v, want отказ «не правят прогон»", err)
		}
	})
	t.Run("чужая сессия --force — ок", func(t *testing.T) {
		t.Setenv("GODPACK_SESSION", "tgtmux")
		t.Setenv("TMUX_PANE", "")
		if err := ensureRunOwner(m, true); err != nil {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("нет идентичности (ручной терминал/listener) — ок", func(t *testing.T) {
		t.Setenv("GODPACK_SESSION", "")
		t.Setenv("TMUX_PANE", "")
		if err := ensureRunOwner(m, false); err != nil {
			t.Fatalf("err = %v", err)
		}
	})
}
