package addons

// runtime_test.go — механизм Go-стороны аддонов: пины из
// init() попадают в реестр шины, воркеры стартуют по StartWorkers.

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/MaximShalankin/godpack/internal/pins"
)

// Тестовые регистрации вынесены в отдельные id, чтобы не конфликтовать
// со встроенными аддонами (RegisterPins дубликат — паника).
func TestRuntimePinsAndWorkers(t *testing.T) {
	// Манифест обязателен: пины аддона без Register — пропуск.
	Register(Manifest{ID: "rtpins", Title: "runtime test"})
	RegisterPins("rtpins",
		pins.Descriptor{ID: "in.rtpins.snap", Kind: pins.KindIn, Mode: pins.ModeState, Title: "snap"},
		pins.Descriptor{ID: "in.other.snap", Kind: pins.KindIn, Mode: pins.ModeState, Title: "чужой домен"},
	)
	RegisterPins("unknown-addon",
		pins.Descriptor{ID: "in.unknown-addon.snap", Kind: pins.KindIn, Mode: pins.ModeState, Title: "snap"},
	)

	reg := pins.NewRegistry()
	RegisterAllPins(reg)

	if _, ok := reg.Lookup("in.rtpins.snap"); !ok {
		t.Fatal("пин аддона не зарегистрирован")
	}
	if _, ok := reg.Lookup("in.other.snap"); ok {
		t.Fatal("пин вне домена аддона не должен попадать в реестр")
	}
	if _, ok := reg.Lookup("in.unknown-addon.snap"); ok {
		t.Fatal("пин аддона без манифеста не должен попадать в реестр")
	}

	// Воркеры: старт по StartWorkers, один goroutine на регистрацию.
	started := make(chan struct{}, 2)
	var once sync.Once
	RegisterWorker("rtpins", func(ctx context.Context, d WorkerDeps) {
		once.Do(func() { started <- struct{}{} })
		<-ctx.Done()
	})
	RegisterWorker("rtworker2", func(ctx context.Context, d WorkerDeps) { started <- struct{}{} })

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	StartWorkers(ctx, WorkerDeps{})
	StartWorkers(ctx, WorkerDeps{}) // повторный вызов — те же регистрации
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("воркер не стартовал")
	}
}

func TestRegisterPinsDuplicatePanics(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("дубль RegisterPins должен паниковать")
		}
	}()
	RegisterPins("rtdup", pins.Descriptor{ID: "in.rtdup.a", Kind: pins.KindIn, Mode: pins.ModeEvent, Title: "a"})
	RegisterPins("rtdup", pins.Descriptor{ID: "in.rtdup.b", Kind: pins.KindIn, Mode: pins.ModeEvent, Title: "b"})
}

func TestRegisterOutProviders(t *testing.T) {
	// Провайдер out-пина аддона вешается на шину при её сборке; пин вне
	// домена и аддон без манифеста — пропуск.
	Register(Manifest{ID: "rtprov", Title: "prov test"})
	RegisterPins("rtprov",
		pins.Descriptor{ID: "out.rtprov.do", Kind: pins.KindOut, Mode: pins.ModeCall, Title: "do"},
	)
	called := make(chan struct{}, 1)
	RegisterOutProvider("rtprov", "out.rtprov.do", "rtprov", func(ctx context.Context, c pins.Call) (pins.ProviderResult, error) {
		called <- struct{}{}
		return pins.ProviderResult{OK: true}, nil
	})
	RegisterOutProvider("rtprov", "out.other.do", "x", func(ctx context.Context, c pins.Call) (pins.ProviderResult, error) {
		return pins.ProviderResult{}, nil
	})

	reg := pins.NewRegistry()
	RegisterAllPins(reg)
	bus := pins.NewBus(reg, pins.AllowAll{}, nil)
	RegisterOutProviders(bus)

	if ids := bus.ProviderIDs("out.rtprov.do"); len(ids) != 1 || ids[0] != "rtprov" {
		t.Fatalf("providers = %v", ids)
	}
	if ids := bus.ProviderIDs("out.other.do"); len(ids) != 0 {
		t.Fatalf("чужой домен не должен получить провайдера: %v", ids)
	}
	res, err := bus.Call(context.Background(), pins.Call{
		Pin: "out.rtprov.do", Caller: pins.Principal{Kind: pins.PrincipalOwner, ID: "test"},
	})
	if err != nil || !res.OK {
		t.Fatalf("call = %+v %v", res, err)
	}
	select {
	case <-called:
	default:
		t.Fatal("провайдер не вызван")
	}
}
