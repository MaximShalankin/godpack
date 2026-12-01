package pins

// wire_runtime_test.go — исполнение проводов на живой шине (
// Ф2): match по полям, шаблоны payload, выбор провайдера target.

import (
	"context"
	"testing"
	"time"
)

func newWireTestBus(t *testing.T) *Bus {
	t.Helper()
	reg := NewRegistry()
	reg.Register(Descriptor{
		ID: "in.test.event", Kind: KindIn, Mode: ModeEvent, Title: "test in",
	})
	reg.Register(Descriptor{
		ID: "out.test.call", Kind: KindOut, Mode: ModeCall, Title: "test out",
	})
	return NewBus(reg, AllowAll{}, nil)
}

func TestWireRuntimeDispatchesMatchedCall(t *testing.T) {
	bus := newWireTestBus(t)
	called := make(chan Call, 1)
	if err := bus.RegisterProvider("out.test.call", "fake",
		func(_ context.Context, c Call) (ProviderResult, error) {
			called <- c
			return ProviderResult{OK: true}, nil
		}); err != nil {
		t.Fatal(err)
	}

	set := NewWireSet(bus.Registry())
	if err := set.Add(Wire{
		ID: "matched", Enabled: true,
		From: "in.test.event",
		Match: map[string]any{
			"payload.kind": "answer",
			"session":      "proj",
		},
		To:     "out.test.call",
		Target: "fake",
		Payload: map[string]any{
			"text":    "{{payload.text}}",
			"session": "{{session}}",
		},
	}); err != nil {
		t.Fatal(err)
	}

	rt := NewWireRuntime(bus, set, t.Logf)
	if err := rt.Start(); err != nil {
		t.Fatal(err)
	}
	defer rt.Stop()

	if _, err := bus.Emit(Event{
		Pin: "in.test.event", Session: "proj",
		Payload: map[string]any{"kind": "answer", "text": "готово"},
	}); err != nil {
		t.Fatal(err)
	}

	select {
	case c := <-called:
		if c.Target != "fake" {
			t.Fatalf("target = %q, want fake", c.Target)
		}
		payload := c.PayloadMap()
		if payload["text"] != "готово" || payload["session"] != "proj" {
			t.Fatalf("payload = %#v", payload)
		}
		if c.Caller.Kind != PrincipalOwner || c.Caller.ID != "wire:matched" {
			t.Fatalf("caller = %s", c.Caller)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("провод не вызвал провайдера")
	}
}

func TestWireRuntimeSkipsUnmatchedAndDisabled(t *testing.T) {
	bus := newWireTestBus(t)
	called := make(chan struct{}, 1)
	if err := bus.RegisterProvider("out.test.call", "fake",
		func(_ context.Context, _ Call) (ProviderResult, error) {
			called <- struct{}{}
			return ProviderResult{OK: true}, nil
		}); err != nil {
		t.Fatal(err)
	}

	set := NewWireSet(bus.Registry())
	// Не совпадает по match.
	if err := set.Add(Wire{ID: "nomatch", Enabled: true,
		From: "in.test.event", Match: map[string]any{"payload.kind": "other"},
		To: "out.test.call"}); err != nil {
		t.Fatal(err)
	}
	// Совпадает, но выключен.
	if err := set.Add(Wire{ID: "disabled", Enabled: false,
		From: "in.test.event", Match: map[string]any{"payload.kind": "answer"},
		To: "out.test.call"}); err != nil {
		t.Fatal(err)
	}

	rt := NewWireRuntime(bus, set, t.Logf)
	if err := rt.Start(); err != nil {
		t.Fatal(err)
	}
	defer rt.Stop()

	if _, err := bus.Emit(Event{Pin: "in.test.event",
		Payload: map[string]any{"kind": "answer"}}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-called:
		t.Fatal("провод не должен был сработать")
	case <-time.After(200 * time.Millisecond):
	}
}

func TestWireRuntimeRendersMissingField(t *testing.T) {
	// Пропавшее поле шаблона — не паника и не вызов провайдера.
	bus := newWireTestBus(t)
	called := make(chan struct{}, 1)
	if err := bus.RegisterProvider("out.test.call", "fake",
		func(_ context.Context, _ Call) (ProviderResult, error) {
			called <- struct{}{}
			return ProviderResult{OK: true}, nil
		}); err != nil {
		t.Fatal(err)
	}
	set := NewWireSet(bus.Registry())
	if err := set.Add(Wire{ID: "missing", Enabled: true,
		From: "in.test.event",
		To:   "out.test.call", Payload: map[string]any{"text": "{{payload.text}}"},
	}); err != nil {
		t.Fatal(err)
	}
	rt := NewWireRuntime(bus, set, t.Logf)
	if err := rt.Start(); err != nil {
		t.Fatal(err)
	}
	defer rt.Stop()

	if _, err := bus.Emit(Event{Pin: "in.test.event",
		Payload: map[string]any{"kind": "answer"}}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-called:
		t.Fatal("вызов без обязательного поля не должен исполняться")
	case <-time.After(200 * time.Millisecond):
	}
}

// TestWireRuntimeSubscriptionsAreInternal — рантайм подписан на все in-пины,
// но не должен считаться «слушателем» для ленивых проекций (§10.2).
func TestWireRuntimeSubscriptionsAreInternal(t *testing.T) {
	bus := newWireTestBus(t)
	rt := NewWireRuntime(bus, NewWireSet(bus.Registry()), t.Logf)
	if err := rt.Start(); err != nil {
		t.Fatal(err)
	}
	defer rt.Stop()

	if got := bus.SubscriberCount("in.test.event"); got != 0 {
		t.Fatalf("инфраструктурная подписка посчитана: %d", got)
	}
	sub, err := bus.Subscribe("in.test.event", 4)
	if err != nil {
		t.Fatal(err)
	}
	if got := bus.SubscriberCount("in.test.event"); got != 1 {
		t.Fatalf("внешний подписчик не посчитан: %d", got)
	}
	sub.Close()
	if got := bus.SubscriberCount("in.test.event"); got != 0 {
		t.Fatalf("после Close: %d", got)
	}
}
