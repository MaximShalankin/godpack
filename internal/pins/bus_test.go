package pins

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

func TestEmitFanout(t *testing.T) {
	r := testRegistry(t)
	bus := NewBus(r, nil, nil)
	a, err := bus.Subscribe("in.agent.event", 4)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := bus.Subscribe("in.agent.event", 4)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()

	ev := Event{Pin: "in.agent.event", Session: "demo", Payload: map[string]any{"event": "turn_end"}}
	if _, err := bus.Emit(ev); err != nil {
		t.Fatal(err)
	}
	for name, sub := range map[string]*Subscription{"a": a, "b": b} {
		events, dropped := sub.Poll()
		if len(events) != 1 || dropped != 0 {
			t.Fatalf("%s: events=%d dropped=%d", name, len(events), dropped)
		}
		if events[0].ID == "" || events[0].TS.IsZero() {
			t.Fatalf("%s: id/ts не заполнены", name)
		}
		if events[0].V != 1 {
			t.Fatalf("%s: v=%d", name, events[0].V)
		}
	}
}

func TestSlowSubscriberDropsOldest(t *testing.T) {
	r := testRegistry(t)
	bus := NewBus(r, nil, nil)
	sub, err := bus.Subscribe("in.agent.event", 1)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()

	for i := 0; i < 3; i++ {
		if _, err := bus.Emit(Event{Pin: "in.agent.event", Payload: map[string]any{"event": "e", "tool": string(rune('a' + i))}}); err != nil {
			t.Fatal(err)
		}
	}
	events, dropped := sub.Poll()
	if len(events) != 1 {
		t.Fatalf("events=%d, want 1", len(events))
	}
	if dropped != 2 {
		t.Fatalf("dropped=%d, want 2", dropped)
	}
	if got := events[0].PayloadMap()["tool"]; got != "c" {
		t.Fatalf("остался не последний event: %v", got)
	}
}

func TestStateSnapshotOnSubscribe(t *testing.T) {
	r := testRegistry(t)
	bus := NewBus(r, nil, nil)
	if _, err := bus.Emit(Event{Pin: "in.session.state", Session: "demo", Payload: map[string]any{"state": "busy"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := bus.Emit(Event{Pin: "in.session.state", Session: "demo", Payload: map[string]any{"state": "idle"}}); err != nil {
		t.Fatal(err)
	}
	sub, err := bus.Subscribe("in.session.state", 4)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	events, _ := sub.Poll()
	if len(events) != 1 || events[0].Revision != 2 {
		t.Fatalf("снапшот: %+v", events)
	}
	if got := events[0].PayloadMap()["state"]; got != "idle" {
		t.Fatalf("state=%v", got)
	}
	if _, err := bus.Emit(Event{Pin: "in.session.state", Payload: map[string]any{"state": "question"}}); err != nil {
		t.Fatal(err)
	}
	events, _ = sub.Poll()
	if len(events) != 1 || events[0].Revision != 3 {
		t.Fatalf("дельта: %+v", events)
	}
}

func TestSubscribeLimit(t *testing.T) {
	r := testRegistry(t)
	bus := NewBus(r, nil, nil)
	first, err := bus.Subscribe("in.session.state", 1)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	if _, err := bus.Subscribe("in.session.state", 1); !errors.Is(err, ErrLimited) {
		t.Fatalf("err=%v, want ErrLimited", err)
	}
}

func TestEmitValidation(t *testing.T) {
	r := testRegistry(t)
	bus := NewBus(r, nil, nil)
	if _, err := bus.Emit(Event{Pin: "in.agent.event", Payload: map[string]any{"tool": "Bash"}}); !errors.Is(err, ErrBadRequest) {
		t.Fatalf("missing required: %v", err)
	}
	if _, err := bus.Emit(Event{Pin: "in.agent.event", V: 2, Payload: map[string]any{"event": "x"}}); !errors.Is(err, ErrUnsupportedVersion) {
		t.Fatalf("version: %v", err)
	}
	if _, err := bus.Emit(Event{Pin: "out.notify.text", Payload: map[string]any{}}); !errors.Is(err, ErrBadRequest) {
		t.Fatalf("out-пин в Emit: %v", err)
	}
}

func TestPayloadTooLarge(t *testing.T) {
	r := NewRegistry()
	r.Register(Descriptor{
		ID: "in.agent.event", Kind: KindIn, Mode: ModeEvent, Title: "x",
		Limits: Limits{MaxPayloadBytes: 32},
	})
	bus := NewBus(r, nil, nil)
	_, err := bus.Emit(Event{Pin: "in.agent.event", Payload: map[string]any{"event": strings.Repeat("a", 100)}})
	if !errors.Is(err, ErrPayloadTooLarge) {
		t.Fatalf("err=%v", err)
	}
}

func TestCallProvidersAndTarget(t *testing.T) {
	r := testRegistry(t)
	bus := NewBus(r, nil, nil)
	var calls int
	if err := bus.RegisterProvider("out.notify.text", "telegram", func(context.Context, Call) (ProviderResult, error) {
		calls++
		return ProviderResult{OK: true, Detail: map[string]any{"message_id": 1}}, nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := bus.RegisterProvider("out.notify.text", "web", func(context.Context, Call) (ProviderResult, error) {
		calls++
		return ProviderResult{OK: true}, nil
	}); err != nil {
		t.Fatal(err)
	}

	res, err := bus.Call(context.Background(), Call{
		Pin:     "out.notify.text",
		Caller:  Principal{Kind: PrincipalOwner},
		Payload: map[string]any{"text": "hi"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !res.OK || len(res.Results) != 2 || calls != 2 {
		t.Fatalf("res=%+v calls=%d", res, calls)
	}

	res, err = bus.Call(context.Background(), Call{
		Pin:     "out.notify.text",
		Caller:  Principal{Kind: PrincipalOwner},
		Target:  "telegram",
		Payload: map[string]any{"text": "hi"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Results) != 1 || res.Results[0].Provider != "telegram" {
		t.Fatalf("target: %+v", res.Results)
	}
}

func TestCallForbiddenAndNoProvider(t *testing.T) {
	r := testRegistry(t)
	bus := NewBus(r, DenyDangerous{Dangerous: map[string]bool{"out.shell.exec": true}}, nil)
	_, err := bus.Call(context.Background(), Call{
		Pin: "out.shell.exec", Caller: Principal{Kind: PrincipalExternal, ID: "x"},
	})
	if !errors.Is(err, ErrForbidden) {
		t.Fatalf("err=%v, want forbidden", err)
	}
	_, err = bus.Call(context.Background(), Call{
		Pin: "out.notify.text", Caller: Principal{Kind: PrincipalOwner},
		Payload: map[string]any{"text": "hi"},
	})
	if !errors.Is(err, ErrNoProvider) {
		t.Fatalf("err=%v, want no_provider", err)
	}
	if _, err := bus.Call(context.Background(), Call{Pin: "out.notify.text"}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("пустой caller: %v", err)
	}
}

func TestIdempotency(t *testing.T) {
	r := testRegistry(t)
	bus := NewBus(r, nil, nil)
	var calls int
	if err := bus.RegisterProvider("out.notify.text", "telegram", func(context.Context, Call) (ProviderResult, error) {
		calls++
		return ProviderResult{OK: true}, nil
	}); err != nil {
		t.Fatal(err)
	}
	call := Call{
		Pin: "out.notify.text", Caller: Principal{Kind: PrincipalOwner},
		Payload: map[string]any{"text": "hi"}, IdempotencyKey: "k1",
	}
	first, err := bus.Call(context.Background(), call)
	if err != nil || !first.OK {
		t.Fatalf("first: %+v %v", first, err)
	}
	second, err := bus.Call(context.Background(), call)
	if err != nil || !second.OK || !second.Replayed {
		t.Fatalf("second: %+v %v", second, err)
	}
	if calls != 1 {
		t.Fatalf("calls=%d, want 1", calls)
	}
	call.Payload = map[string]any{"text": "other"}
	if _, err := bus.Call(context.Background(), call); !errors.Is(err, ErrConflict) {
		t.Fatalf("conflict: %v", err)
	}
}

func TestAuditWritesMetadataOnly(t *testing.T) {
	dir := t.TempDir()
	audit, err := NewAudit(dir + "/pins.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	r := testRegistry(t)
	bus := NewBus(r, nil, audit)
	if _, err := bus.Emit(Event{Pin: "in.agent.event", Session: "demo", Payload: map[string]any{"event": "secret-text"}}); err != nil {
		t.Fatal(err)
	}
	if err := bus.RegisterProvider("out.notify.text", "telegram", func(context.Context, Call) (ProviderResult, error) {
		return ProviderResult{OK: true}, nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := bus.Call(context.Background(), Call{
		Pin: "out.notify.text", Caller: Principal{Kind: PrincipalOwner},
		Payload: map[string]any{"text": "secret-text"},
	}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(dir + "/pins.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	if !strings.Contains(text, `"kind":"emit"`) || !strings.Contains(text, `"kind":"call"`) {
		t.Fatalf("audit=%s", text)
	}
	if strings.Contains(text, "secret-text") {
		t.Fatalf("payload попал в audit: %s", text)
	}
}

func TestWaitWakesOnEmit(t *testing.T) {
	r := testRegistry(t)
	bus := NewBus(r, nil, nil)
	sub, err := bus.Subscribe("in.agent.event", 2)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	go func() {
		time.Sleep(10 * time.Millisecond)
		_, _ = bus.Emit(Event{Pin: "in.agent.event", Payload: map[string]any{"event": "x"}})
	}()
	if !sub.Wait(ctx) {
		t.Fatal("Wait не проснулся")
	}
}

// TestSubscriberCountIgnoresInfra — ленивые проекции (in.sessions.snapshot)
// не должны строиться ради инфраструктурных подписок рантайма проводов.
func TestSubscriberCountIgnoresInfra(t *testing.T) {
	r := testRegistry(t)
	bus := NewBus(r, nil, nil)
	if got := bus.SubscriberCount("in.agent.event"); got != 0 {
		t.Fatalf("пустая шина: count=%d", got)
	}

	infra, err := bus.SubscribeInternal("in.agent.event", 4)
	if err != nil {
		t.Fatal(err)
	}
	defer infra.Close()
	if got := bus.SubscriberCount("in.agent.event"); got != 0 {
		t.Fatalf("infra-подписка посчитана: %d", got)
	}
	// События infra получает как обычный подписчик.
	if _, err := bus.Emit(Event{Pin: "in.agent.event", Payload: map[string]any{"event": "turn_end"}}); err != nil {
		t.Fatal(err)
	}
	if evs, _ := infra.Poll(); len(evs) != 1 {
		t.Fatalf("infra events=%d, want 1", len(evs))
	}

	a, err := bus.Subscribe("in.agent.event", 4)
	if err != nil {
		t.Fatal(err)
	}
	b, err := bus.Subscribe("in.agent.event", 4)
	if err != nil {
		t.Fatal(err)
	}
	if got := bus.SubscriberCount("in.agent.event"); got != 2 {
		t.Fatalf("внешних=%d, want 2", got)
	}
	a.Close()
	b.Close()
	if got := bus.SubscriberCount("in.agent.event"); got != 0 {
		t.Fatalf("после Close: %d", got)
	}
}
