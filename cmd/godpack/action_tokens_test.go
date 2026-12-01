package main

// action_tokens_test.go — /tokens: сегодняшняя сводка из
// usage-файлов и валидация окна.

import (
	"strings"
	"testing"
	"time"

	"github.com/MaximShalankin/godpack/internal/usage"
)

func TestActionTokensReportsToday(t *testing.T) {
	isolateHome(t)
	now := time.Now()
	if err := usage.Append(usage.Record{
		TS: now, Project: "proj-a", Backend: "ds", Model: "m", MsgID: "m1",
		In: 1200, CacheRead: 2_000_000, Out: 300,
	}); err != nil {
		t.Fatal(err)
	}
	io := &fakeActionIO{}
	ctx := &ActionContext{Config: &Config{}, LiveConfig: &Config{}, IO: io}
	if err := actionTokens(ctx, ""); err != nil {
		t.Fatal(err)
	}
	if len(io.info) != 1 {
		t.Fatalf("info=%+v", io.info)
	}
	got := io.info[0]
	if !strings.Contains(got, "tokens today") || !strings.Contains(got, "proj-a · ds: 1 calls") ||
		!strings.Contains(got, "in 1.2k") || !strings.Contains(got, "cr 2.0M") {
		t.Fatalf("reply=%q", got)
	}
}

func TestActionTokensRejectsUnknownWindow(t *testing.T) {
	isolateHome(t)
	io := &fakeActionIO{}
	ctx := &ActionContext{Config: &Config{}, LiveConfig: &Config{}, IO: io}
	if err := actionTokens(ctx, "week"); err == nil {
		t.Fatal("unknown window must fail")
	}
}

func TestActionTokensFootnoteNonClaude(t *testing.T) {
	isolateHome(t)
	cfg := &Config{Sessions: map[string]*SessionInfo{
		"alpha": {Harness: "opencode"},
		"beta":  {Harness: "claudecode"},
		"gamma": {},
		"delta": {Harness: "generic"},
	}}
	io := &fakeActionIO{}
	ctx := &ActionContext{Config: cfg, LiveConfig: cfg, IO: io}
	if err := actionTokens(ctx, ""); err != nil {
		t.Fatal(err)
	}
	if len(io.info) != 1 {
		t.Fatalf("info=%+v", io.info)
	}
	got := io.info[0]
	if !strings.Contains(got, "Не учитываются") ||
		!strings.Contains(got, "alpha (opencode)") ||
		!strings.Contains(got, "delta (generic)") {
		t.Fatalf("footnote missing/incomplete: %q", got)
	}
	if strings.Contains(got, "beta") || strings.Contains(got, "gamma") {
		t.Fatalf("claude sessions must not be listed: %q", got)
	}
}

func TestActionTokensNoFootnoteAllClaude(t *testing.T) {
	isolateHome(t)
	cfg := &Config{Sessions: map[string]*SessionInfo{
		"beta": {Harness: "claudecode"},
	}}
	io := &fakeActionIO{}
	ctx := &ActionContext{Config: cfg, LiveConfig: cfg, IO: io}
	if err := actionTokens(ctx, ""); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(io.info[0], "Не учитываются") {
		t.Fatalf("unexpected footnote: %q", io.info[0])
	}
}
