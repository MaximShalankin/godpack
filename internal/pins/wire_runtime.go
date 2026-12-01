package pins

// wire_runtime.go — исполнительная обвязка проводов:
// подписка на все входные пины реестра и исполнение плана WireEngine.
// Движок остаётся чистым планировщиком; здесь только I/O шины и
// best-effort-логирование ошибок исполнения.

import (
	"context"
	"fmt"
	"sync"
)

// WireRuntime связывает шину с набором проводов. Один экземпляр на
// listener; Start идемпотентен только по факту однократного вызова.
type WireRuntime struct {
	bus    *Bus
	set    *WireSet
	engine *WireEngine
	logf   func(format string, args ...any)

	mu     sync.Mutex
	ctx    context.Context
	cancel context.CancelFunc
	subs   []*Subscription
	wg     sync.WaitGroup
}

// NewWireRuntime создаёт рантайм. logf может быть nil.
func NewWireRuntime(bus *Bus, set *WireSet, logf func(string, ...any)) *WireRuntime {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	return &WireRuntime{
		bus:    bus,
		set:    set,
		engine: NewWireEngine(),
		logf:   logf,
	}
}

// Start подписывается на все in-пины реестра и запускает диспетчеры.
func (r *WireRuntime) Start() error {
	if r.bus == nil || r.set == nil {
		return fmt.Errorf("wires: bus/set не заданы")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cancel != nil {
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	r.ctx, r.cancel = ctx, cancel
	for _, d := range r.bus.Registry().List() {
		if d.Kind != KindIn {
			continue
		}
		// Инфраструктурная подписка: провода на всех in-пинах не должны
		// заставлять продюсеров строить тяжёлые проекции без слушателей.
		sub, err := r.bus.SubscribeInternal(d.ID, 256)
		if err != nil {
			r.logf("wires: subscribe %s: %v", d.ID, err)
			continue
		}
		r.subs = append(r.subs, sub)
		r.wg.Add(1)
		go r.loop(ctx, sub)
	}
	return nil
}

// Stop останавливает диспетчеры и отписывает подписки.
func (r *WireRuntime) Stop() {
	r.mu.Lock()
	cancel := r.cancel
	subs := r.subs
	r.cancel, r.subs = nil, nil
	r.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	r.wg.Wait()
	for _, sub := range subs {
		sub.Close()
	}
}

func (r *WireRuntime) loop(ctx context.Context, sub *Subscription) {
	defer r.wg.Done()
	for {
		if !sub.Wait(ctx) {
			return
		}
		events, dropped := sub.Poll()
		if dropped > 0 {
			r.logf("wires: %s: пропущено %d событий", sub.Pin(), dropped)
		}
		for _, ev := range events {
			r.dispatch(ev)
		}
	}
}

// dispatch планирует и исполняет провода для одного события. Ошибки не
// останавливают поток: провод — best-effort обвязка, инцидент виден в логе
// и audit шины.
func (r *WireRuntime) dispatch(ev Event) {
	plan, err := r.engine.Plan(ev, r.set.List(), false)
	if err != nil {
		r.logf("wires: %s: %v", ev.Pin, err)
		return
	}
	for _, id := range plan.Limited {
		r.logf("wires: %s: %s превысил max_per_minute", ev.Pin, id)
	}
	for _, c := range plan.Calls {
		// Таймаут вызова выводит сама шина из лимитов пина.
		res, err := r.bus.Call(context.Background(), c)
		switch {
		case err != nil:
			r.logf("wires: %s → %s: %v", ev.Pin, c.Pin, err)
		case !res.OK:
			r.logf("wires: %s → %s: %s", ev.Pin, c.Pin, res.Error)
		}
	}
}
