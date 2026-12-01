package addons

// external_pins_test.go — advisory-пины дисковых аддонов и мост внешнего
// воркера.

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/MaximShalankin/godpack/internal/pins"
)

// syncTestBus — шина с пустым реестром (без ядровых пинов): advisory-
// регистрация не должна зависеть от вайринга main.
func syncTestBus() *pins.Bus {
	return pins.NewBus(pins.NewRegistry(), nil, nil)
}

func TestSyncExternalPinsAdvisory(t *testing.T) {
	rejected := SyncExternal([]Manifest{{
		ID:           "advtest",
		Title:        "Advisory Test",
		Capabilities: []string{"worker"},
		Pins: PinsDecl{
			Uses:     []string{"in.sessions.snapshot"},
			Provides: []string{"in.advtest.snap", "out.advtest.ping"},
		},
		Worker: &WorkerDecl{Binary: "worker/advtest"},
	}})
	if len(rejected) != 0 {
		t.Fatalf("rejected: %v", rejected)
	}
	t.Cleanup(func() { SyncExternal(nil) })

	bus := syncTestBus()
	if n := SyncExternalPins(bus); n != 2 {
		t.Fatalf("added = %d, want 2", n)
	}
	// idempotентность: второй скан ничего не добавляет и не падает.
	if n := SyncExternalPins(bus); n != 0 {
		t.Fatalf("second sync added = %d, want 0", n)
	}

	in, ok := bus.Registry().Lookup("in.advtest.snap")
	if !ok || in.Kind != pins.KindIn || in.Mode != pins.ModeState || in.Delivery != pins.DeliveryState {
		t.Fatalf("in.advtest.snap = %+v (ok=%v)", in, ok)
	}
	if len(in.Sources) != 1 || in.Sources[0] != "advtest" {
		t.Fatalf("sources = %v", in.Sources)
	}
	out, ok := bus.Registry().Lookup("out.advtest.ping")
	if !ok || out.Kind != pins.KindOut || out.Mode != pins.ModeCall || out.Delivery != pins.DeliveryCall {
		t.Fatalf("out.advtest.ping = %+v (ok=%v)", out, ok)
	}
	if ids := bus.ProviderIDs("out.advtest.ping"); len(ids) != 1 || ids[0] != "advtest" {
		t.Fatalf("relay provider not registered: %v", ids)
	}

	// nil-шина — no-op, не паникуем.
	if n := SyncExternalPins(nil); n != 0 {
		t.Fatalf("nil bus added = %d", n)
	}
}

// Аддон без capability "worker" out-пин получает, но без реле: вызов
// падает в «нет провайдера» — панель увидит явную ошибку, а не тихий
// обрыв воркера.
func TestSyncExternalPinsNoWorkerNoRelay(t *testing.T) {
	rejected := SyncExternal([]Manifest{{
		ID:    "advplain",
		Title: "Plain",
		Pins:  PinsDecl{Provides: []string{"out.advplain.thing"}},
	}})
	if len(rejected) != 0 {
		t.Fatalf("rejected: %v", len(rejected))
	}
	t.Cleanup(func() { SyncExternal(nil) })
	bus := syncTestBus()
	if n := SyncExternalPins(bus); n != 1 {
		t.Fatalf("added = %d, want 1", n)
	}
	if ids := bus.ProviderIDs("out.advplain.thing"); len(ids) != 0 {
		t.Fatalf("unexpected providers: %v", ids)
	}
}

func TestWorkerBridgePollAndPickup(t *testing.T) {
	br := NewWorkerBridge()
	ctx := context.Background()

	// Пустая очередь: long-poll возвращается по таймауту.
	if got := br.Poll("x", 20*time.Millisecond, ctx); got != nil {
		t.Fatalf("poll on empty = %v", got)
	}

	id := br.Enqueue("x", WorkerCall{Pin: "out.x.thing", Payload: map[string]any{"a": 1}})
	if br.Pending("x") != 1 {
		t.Fatalf("pending = %d", br.Pending("x"))
	}
	got := br.Poll("x", time.Second, ctx)
	if len(got) != 1 || got[0].ID != id || got[0].Pin != "out.x.thing" {
		t.Fatalf("poll = %+v", got)
	}
	if br.Pending("x") != 0 {
		t.Fatalf("queue not drained")
	}
	if !br.WaitForPickup("x", id, 10*time.Millisecond, ctx) {
		t.Fatal("picked call not reported")
	}
	// Повторный запрос того же id — false (отметка снята).
	if br.WaitForPickup("x", id, 10*time.Millisecond, ctx) {
		t.Fatal("pickup not one-shot")
	}
}

// Poll ждёт вызов, поставленный из другой горутины (long-poll воркера).
func TestWorkerBridgePollWaits(t *testing.T) {
	br := NewWorkerBridge()
	go func() {
		time.Sleep(30 * time.Millisecond)
		br.Enqueue("y", WorkerCall{Pin: "out.y.thing"})
	}()
	start := time.Now()
	got := br.Poll("y", 2*time.Second, context.Background())
	if len(got) != 1 {
		t.Fatalf("poll = %+v", got)
	}
	if elapsed := time.Since(start); elapsed < 20*time.Millisecond {
		t.Fatalf("poll returned before enqueue: %v", elapsed)
	}
}

func TestRelayProviderQueuedAndTimeout(t *testing.T) {
	prev := WorkerCalls
	WorkerCalls = NewWorkerBridge()
	t.Cleanup(func() { WorkerCalls = prev })

	bus := syncTestBus()
	if err := bus.Registry().RegisterE(AdvisoryDescriptor(
		Manifest{ID: "relaytest", Title: "Relay"}, "out.relaytest.ping")); err != nil {
		t.Fatal(err)
	}
	if err := bus.RegisterProvider("out.relaytest.ping", "relaytest", RelayProvider("relaytest")); err != nil {
		t.Fatal(err)
	}

	// 1) Воркер на связи: вызов забирается long-poll'ом → {queued:true}.
	br := WorkerCalls
	go func() {
		ctx := context.Background()
		for i := 0; i < 50; i++ {
			if calls := br.Poll("relaytest", 50*time.Millisecond, ctx); len(calls) > 0 {
				return
			}
		}
	}()
	res, err := bus.Call(context.Background(), pins.Call{
		Pin: "out.relaytest.ping", V: 1,
		Caller:  pins.Principal{Kind: pins.PrincipalOwner, ID: "ui"},
		Payload: map[string]any{"display": true},
	})
	if err != nil {
		t.Fatalf("call err: %v", err)
	}
	if !res.OK || len(res.Results) != 1 || !res.Results[0].OK {
		t.Fatalf("res = %+v", res)
	}
	if q, _ := res.Results[0].Detail["queued"].(bool); !q {
		t.Fatalf("detail = %v", res.Results[0].Detail)
	}

	// 2) Воркера нет: реле отвечает ошибкой после короткого ожидания.
	// Дедлайн ctx ужимает pickup-таймаут.
	ctx, cancel := context.WithTimeout(context.Background(), 700*time.Millisecond)
	defer cancel()
	res, err = bus.Call(ctx, pins.Call{
		Pin: "out.relaytest.ping", V: 1,
		Caller: pins.Principal{Kind: pins.PrincipalOwner, ID: "ui"},
	})
	if err != nil {
		t.Fatalf("call err: %v", err)
	}
	if res.OK {
		t.Fatalf("expected failure without worker: %+v", res)
	}
	if len(res.Results) == 1 && !strings.Contains(res.Results[0].Error, "не подключён") {
		t.Fatalf("error = %q", res.Results[0].Error)
	}
	// Неполученный вызов не должен висеть в очереди вечно — но он остаётся
	// там до следующего Poll (at-most-once); это ожидаемо.
}

func TestAdvisoryDescriptorDefaults(t *testing.T) {
	m := Manifest{ID: "advdesc", Title: "Desc Test"}
	d := AdvisoryDescriptor(m, "in.advdesc.snap")
	if err := d.Validate(); err != nil {
		t.Fatalf("in descriptor invalid: %v", err)
	}
	if d.Title == "" || d.Stability != pins.StabilityBeta || d.Limits.MaxPayloadBytes <= 0 {
		t.Fatalf("defaults not applied: %+v", d)
	}
	d = AdvisoryDescriptor(m, "out.advdesc.ping")
	if err := d.Validate(); err != nil {
		t.Fatalf("out descriptor invalid: %v", err)
	}
	if d.Capability != pins.CapabilityFor("out.advdesc.ping", pins.ActionCall) {
		t.Fatalf("capability = %q", d.Capability)
	}
}
