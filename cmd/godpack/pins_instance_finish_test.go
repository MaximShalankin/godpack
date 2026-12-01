package main

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/MaximShalankin/godpack/internal/automation"
	"github.com/MaximShalankin/godpack/internal/instances"
	"github.com/MaximShalankin/godpack/internal/paths"
	"github.com/MaximShalankin/godpack/internal/pins"
)

func finishTestSetup(t *testing.T, in instances.Instance) *instances.Service {
	t.Helper()
	isolateHome(t)
	if in.ID == "" {
		in.ID = "i001"
	}
	if in.Child == "" {
		in.Child = "proj--i001"
	}
	if in.Status == "" {
		in.Status = instances.StatusActive
	}
	if in.FinishState == "" {
		in.FinishState = instances.FinishAwaiting
	}
	svc := instances.NewService(paths.Home())
	if err := svc.RecordCreated("proj", in); err != nil {
		t.Fatal(err)
	}
	return svc
}

func TestInstanceFinishProviderReview(t *testing.T) {
	svc := finishTestSetup(t, instances.Instance{Automation: "nightly", FinishPolicy: automation.InstanceMergeReview})

	oldCfg := pinsLiveConfig
	pinsLiveConfig = func() *Config { return &Config{Sessions: map[string]*SessionInfo{}} }
	t.Cleanup(func() { pinsLiveConfig = oldCfg })

	old := instanceFinishReview
	instanceFinishReview = func(ctx *ActionContext, resend bool) error {
		if ctx.Session != "proj--i001" || resend {
			t.Errorf("review ctx=%+v resend=%v", ctx.Session, resend)
		}
		return nil
	}
	t.Cleanup(func() { instanceFinishReview = old })

	res, err := instanceFinishProvider(context.Background(), pins.Call{
		Session: "proj--i001",
		Payload: map[string]any{"session": "proj--i001"},
	})
	if err != nil || !res.OK {
		t.Fatalf("provider: ok=%v err=%v", res.OK, err)
	}
	in, _, _ := svc.Get("proj", "i001")
	if in.FinishState != instances.FinishReviewRequested {
		t.Errorf("finish state = %q, want %q", in.FinishState, instances.FinishReviewRequested)
	}
}

func TestInstanceFinishProviderDiscardPassesImport(t *testing.T) {
	svc := finishTestSetup(t, instances.Instance{
		Automation: "nightly", FinishPolicy: automation.InstanceMergeDiscard,
		Import: []string{"vault", "tickets"},
	})
	oldCfg := pinsLiveConfig
	pinsLiveConfig = func() *Config { return &Config{Sessions: map[string]*SessionInfo{}} }
	t.Cleanup(func() { pinsLiveConfig = oldCfg })

	old := instanceFinishDiscard
	var gotImport string
	var gotForce, gotNoQA bool
	instanceFinishDiscard = func(ctx *ActionContext, id, status string, force, skipQA bool, importSpec string) error {
		if ctx.Session != "proj" || id != "i001" || status != instances.ClaimDeleted {
			t.Errorf("discard ctx=%q id=%q status=%q", ctx.Session, id, status)
		}
		gotImport, gotForce, gotNoQA = importSpec, force, skipQA
		return nil
	}
	t.Cleanup(func() { instanceFinishDiscard = old })

	_, err := instanceFinishProvider(context.Background(), pins.Call{
		Session: "proj--i001",
		Payload: map[string]any{"session": "proj--i001", "force": true, "no_qa": true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if gotImport != "vault,tickets" || !gotForce || !gotNoQA {
		t.Errorf("discard args = import %q force=%v noQA=%v", gotImport, gotForce, gotNoQA)
	}
	in, _, _ := svc.Get("proj", "i001")
	if in.FinishState != instances.FinishDone {
		t.Errorf("finish state = %q, want %q", in.FinishState, instances.FinishDone)
	}
}

func TestInstanceFinishProviderAuto(t *testing.T) {
	svc := finishTestSetup(t, instances.Instance{Automation: "nightly", FinishPolicy: automation.InstanceMergeAuto})
	oldCfg := pinsLiveConfig
	pinsLiveConfig = func() *Config { return &Config{Sessions: map[string]*SessionInfo{}} }
	t.Cleanup(func() { pinsLiveConfig = oldCfg })

	old := instanceFinishAuto
	called := false
	instanceFinishAuto = func(ctx *ActionContext, force, noQA bool) error {
		called = true
		if ctx.Session != "proj--i001" {
			t.Errorf("auto ctx = %q", ctx.Session)
		}
		return nil
	}
	t.Cleanup(func() { instanceFinishAuto = old })

	if _, err := instanceFinishProvider(context.Background(), pins.Call{
		Session: "proj--i001", Payload: map[string]any{"session": "proj--i001"},
	}); err != nil {
		t.Fatal(err)
	}
	if !called {
		t.Fatal("auto finish not called")
	}
	in, _, _ := svc.Get("proj", "i001")
	if in.FinishState != instances.FinishMerging {
		t.Errorf("finish state = %q, want %q", in.FinishState, instances.FinishMerging)
	}
}

func TestInstanceFinishProviderSkipsManualChild(t *testing.T) {
	finishTestSetup(t, instances.Instance{Automation: ""})
	oldCfg := pinsLiveConfig
	pinsLiveConfig = func() *Config { return &Config{Sessions: map[string]*SessionInfo{}} }
	t.Cleanup(func() { pinsLiveConfig = oldCfg })

	old := instanceFinishReview
	called := false
	instanceFinishReview = func(*ActionContext, bool) error { called = true; return nil }
	t.Cleanup(func() { instanceFinishReview = old })

	res, err := instanceFinishProvider(context.Background(), pins.Call{
		Session: "proj--i001", Payload: map[string]any{"session": "proj--i001"},
	})
	if err != nil || !res.OK {
		t.Fatalf("provider: ok=%v err=%v", res.OK, err)
	}
	if called {
		t.Fatal("manual child must not trigger finish")
	}
}

func TestInstanceFinishProviderSkipsNonChild(t *testing.T) {
	isolateHome(t)
	oldCfg := pinsLiveConfig
	pinsLiveConfig = func() *Config { return &Config{} }
	t.Cleanup(func() { pinsLiveConfig = oldCfg })

	res, err := instanceFinishProvider(context.Background(), pins.Call{Session: "plain"})
	if err != nil || !res.OK {
		t.Fatalf("provider: ok=%v err=%v", res.OK, err)
	}
}

func TestInstanceFinishProviderPropagatesError(t *testing.T) {
	svc := finishTestSetup(t, instances.Instance{Automation: "nightly", FinishPolicy: automation.InstanceMergeReview})
	oldCfg := pinsLiveConfig
	pinsLiveConfig = func() *Config { return &Config{Sessions: map[string]*SessionInfo{}} }
	t.Cleanup(func() { pinsLiveConfig = oldCfg })

	old := instanceFinishReview
	instanceFinishReview = func(*ActionContext, bool) error { return errors.New("review failed") }
	t.Cleanup(func() { instanceFinishReview = old })

	if _, err := instanceFinishProvider(context.Background(), pins.Call{
		Session: "proj--i001", Payload: map[string]any{"session": "proj--i001"},
	}); err == nil {
		t.Fatal("want error")
	}
	in, _, _ := svc.Get("proj", "i001")
	if in.FinishState != instances.FinishFailed {
		t.Errorf("finish state = %q, want %q", in.FinishState, instances.FinishFailed)
	}
}

func TestInstanceFinishProviderFailedKeepsWorktree(t *testing.T) {
	svc := finishTestSetup(t, instances.Instance{Automation: "nightly", FinishPolicy: automation.InstanceMergeReview})
	oldCfg := pinsLiveConfig
	pinsLiveConfig = func() *Config { return &Config{Enabled: false, Sessions: map[string]*SessionInfo{}} }
	t.Cleanup(func() { pinsLiveConfig = oldCfg })

	old := instanceFinishDiscard
	instanceFinishDiscard = func(*ActionContext, string, string, bool, bool, string) error {
		t.Fatal("discard must not run when keep_on_failure is true")
		return nil
	}
	t.Cleanup(func() { instanceFinishDiscard = old })

	if _, err := instanceFinishProvider(context.Background(), pins.Call{
		Session: "proj--i001",
		Payload: map[string]any{"session": "proj--i001", "failed": true, "error": "boom"},
	}); err != nil {
		t.Fatal(err)
	}
	in, _, _ := svc.Get("proj", "i001")
	if in.FinishState != instances.FinishFailed {
		t.Errorf("finish state = %q, want %q", in.FinishState, instances.FinishFailed)
	}
	trace := paths.LogsJoin("instances", "proj--i001", "trace.json")
	data, err := os.ReadFile(trace)
	if err != nil {
		t.Fatalf("trace not written: %v", err)
	}
	if !strings.Contains(string(data), `"keep_worktree": true`) {
		t.Errorf("trace must keep worktree:\n%s", data)
	}
}

func TestInstanceFinishProviderFailedDeletesWhenKeepFalse(t *testing.T) {
	keep := false
	svc := finishTestSetup(t, instances.Instance{
		Automation: "nightly", FinishPolicy: automation.InstanceMergeDiscard,
		KeepOnFailure: &keep,
	})
	oldCfg := pinsLiveConfig
	pinsLiveConfig = func() *Config { return &Config{Enabled: false, Sessions: map[string]*SessionInfo{}} }
	t.Cleanup(func() { pinsLiveConfig = oldCfg })

	old := instanceFinishDiscard
	called := false
	instanceFinishDiscard = func(_ *ActionContext, _, _ string, force, noQA bool, _ string) error {
		called = true
		if !force || !noQA {
			t.Errorf("failure discard must force/no-qa, got force=%v noQA=%v", force, noQA)
		}
		return nil
	}
	t.Cleanup(func() { instanceFinishDiscard = old })

	if _, err := instanceFinishProvider(context.Background(), pins.Call{
		Session: "proj--i001",
		Payload: map[string]any{"session": "proj--i001", "failed": true, "error": "boom"},
	}); err != nil {
		t.Fatal(err)
	}
	if !called {
		t.Fatal("discard must run when keep_on_failure is false")
	}
	in, _, _ := svc.Get("proj", "i001")
	if in.FinishState != instances.FinishFailed {
		t.Errorf("finish state = %q, want %q", in.FinishState, instances.FinishFailed)
	}
}

func TestBuiltinChildErrorWires(t *testing.T) {
	reg := pins.NewRegistry()
	registerCorePins(reg)
	bus := pins.NewBus(reg, pins.DenyDangerous{}, nil)
	set := newPinsWires(bus)
	for _, id := range []string{"child-transcript-error-finish", "child-agent-error-finish"} {
		w, ok := set.Get(id)
		if !ok {
			t.Fatalf("builtin wire %s missing", id)
		}
		if w.To != "out.instance.finish" {
			t.Errorf("wire %s to = %q", id, w.To)
		}
	}
	w, _ := set.Get("child-transcript-error-finish")
	plan, err := pins.NewWireEngine().Plan(pins.Event{
		Pin: "in.transcript.error", Session: "proj--i001",
		Payload: map[string]any{"kind": "api_error", "message": "boom"},
	}, []pins.Wire{w}, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Calls) != 1 || plan.Calls[0].Payload.(map[string]any)["failed"] != true {
		t.Fatalf("error plan = %+v", plan.Calls)
	}
}

func TestBuiltinChildTurnEndWire(t *testing.T) {
	reg := pins.NewRegistry()
	registerCorePins(reg)
	bus := pins.NewBus(reg, pins.DenyDangerous{}, nil)
	w, ok := newPinsWires(bus).Get("child-turn-end-finish")
	if !ok {
		t.Fatal("builtin wire missing")
	}
	if w.From != "in.agent.event" || w.To != "out.instance.finish" {
		t.Errorf("wire = %+v", w)
	}
	if w.Match["payload.event"] != "turn_end" {
		t.Errorf("match = %+v", w.Match)
	}
	plan, err := pins.NewWireEngine().Plan(pins.Event{
		Pin: "in.agent.event", Session: "proj--i001",
		Payload: map[string]any{"event": "turn_end"},
	}, []pins.Wire{w}, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Calls) != 1 || plan.Calls[0].Pin != "out.instance.finish" {
		t.Fatalf("plan = %+v", plan.Calls)
	}
	if got := plan.Calls[0].Payload.(map[string]any)["session"]; got != "proj--i001" {
		t.Errorf("rendered session = %v", got)
	}
}
