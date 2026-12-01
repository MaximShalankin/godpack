package main

// cmd_wait_test.go —: ожидание состояний сессий и экземпляров.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/MaximShalankin/godpack/internal/instances"
	"github.com/MaximShalankin/godpack/internal/statusfeed"
)

func TestParseSessionUntil(t *testing.T) {
	states, err := parseSessionUntil("blocked")
	if err != nil {
		t.Fatalf("blocked: %v", err)
	}
	if len(states) != 2 || !matchSessionState(statusfeed.StateQuestion, states) ||
		!matchSessionState(statusfeed.StateError, states) {
		t.Fatalf("blocked = %v, want question+error", states)
	}
	if _, err := parseSessionUntil("idle,done"); err != nil {
		t.Fatalf("idle,done: %v", err)
	}
	if _, err := parseSessionUntil("sleeping"); err == nil {
		t.Fatal("ожидали ошибку для неизвестного состояния")
	}
}

func TestParseWaitTimeout(t *testing.T) {
	if d, err := parseWaitTimeout(""); err != nil || d != waitDefaultTimeout {
		t.Fatalf("default = %v, %v", d, err)
	}
	if d, err := parseWaitTimeout("90"); err != nil || d != 90*time.Second {
		t.Fatalf("90 = %v, %v", d, err)
	}
	if d, err := parseWaitTimeout("5m"); err != nil || d != 5*time.Minute {
		t.Fatalf("5m = %v, %v", d, err)
	}
	if _, err := parseWaitTimeout("soon"); err == nil {
		t.Fatal("ожидали ошибку для мусора")
	}
}

func TestSessionWaitReadsSnapshot(t *testing.T) {
	home := isolateHome(t)
	now := time.Now().UTC()
	snap := statusfeed.Snapshot{
		SchemaVersion: statusfeed.SchemaVersion,
		GeneratedAt:   now,
		Sessions: []statusfeed.SessionStatus{{
			SessionID: "demo", State: statusfeed.StateQuestion, StateSince: now,
		}},
	}
	data, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".godpack-status.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}

	row, err := readSessionStatus("demo")
	if err != nil {
		t.Fatalf("readSessionStatus: %v", err)
	}
	if row.State != statusfeed.StateQuestion {
		t.Fatalf("state = %q", row.State)
	}
	if _, err := readSessionStatus("missing"); err == nil {
		t.Fatal("ожидали ошибку для неизвестной сессии")
	}
}

func TestSessionWaitNoSnapshot(t *testing.T) {
	isolateHome(t)
	if _, err := readSessionStatus("demo"); err == nil {
		t.Fatal("ожидали ошибку без status feed")
	}
}

func TestMatchInstanceState(t *testing.T) {
	cases := []struct {
		in   *instances.Instance
		want string
		ok   bool
	}{
		{&instances.Instance{Status: instances.StatusMerged}, "finish", true},
		{&instances.Instance{Status: instances.StatusDeleted}, "finish", true},
		{&instances.Instance{FinishState: instances.FinishDone}, "finish", true},
		{&instances.Instance{Status: instances.StatusFailed}, "finish", false},
		{&instances.Instance{Status: instances.StatusFailed}, "failed", true},
		{&instances.Instance{FinishState: instances.FinishFailed}, "failed", true},
		{&instances.Instance{Status: instances.StatusActive}, "finish", false},
		{&instances.Instance{Status: instances.StatusActive}, "failed", false},
		{nil, "finish", false},
	}
	for _, c := range cases {
		if got := matchInstanceState(c.in, c.want); got != c.ok {
			t.Fatalf("matchInstanceState(%+v, %q) = %v, want %v", c.in, c.want, got, c.ok)
		}
	}
}

func TestMatchInstanceStateDone(t *testing.T) {
	done := []*instances.Instance{
		{Status: instances.StatusMerged},
		{Status: instances.StatusDeleted},
		{Status: instances.StatusFailed},
		{FinishState: instances.FinishDone},
		{FinishState: instances.FinishFailed},
	}
	for _, in := range done {
		if !matchInstanceState(in, "done") {
			t.Fatalf("matchInstanceState(%+v, done) = false", in)
		}
	}
	if matchInstanceState(&instances.Instance{Status: instances.StatusActive}, "done") {
		t.Fatal("active не должен считаться завершённым")
	}
}

func TestPositiveInt64(t *testing.T) {
	if positiveInt64(0) != nil || positiveInt64(-1) != nil {
		t.Fatal("0/отрицательное → nil")
	}
	if p := positiveInt64(42); p == nil || *p != 42 {
		t.Fatalf("positiveInt64(42) = %v", p)
	}
}
