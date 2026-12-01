package addons

// runtime.go — жизненный цикл Go-стороны аддонов. Аддон может
// быть не только манифестом + статикой, но и фоновым воркером со своими
// пинами; первым таким был esllimits, с он вынесен во
// внешний Go-воркер (заготовка godpack-addon-esllimits), а внутрипроцессный
// реестр остаётся инфраструктурой. Конвенция прежняя (как у actions):
// аддон регистрируется из init() своего пакета, ядро зовёт хуки в двух
// точках:
//
// - newPinsBus → RegisterAllPins: дескрипторы пинов аддона попадают в
// каталог шины (домен пина обязан совпадать с id аддона, §2.1);
// - startBackgroundWorkers → StartWorkers: воркеры слушателя. Горутина
// живёт до конца процесса; выключение аддона воркер проверяет сам на
// каждом цикле (addons.Enabled) — хот-тоггл без рестарта.

import (
	"context"
	"fmt"
	"strings"
	"sync"

	tconfig "github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/pins"
)

// normalizeID — канонический вид id аддона (как в Register).
func normalizeID(id string) string { return strings.ToLower(strings.TrimSpace(id)) }

// WorkerDeps — зависимости воркера аддона от main-склейки.
type WorkerDeps struct {
	// Config — текущий конфиг (снапшот configStore, может меняться).
	Config func() *tconfig.Config
	// Bus — шина пинов слушателя.
	Bus *pins.Bus
	// DebugLog — хвост listener'а (~/.godpack.log).
	DebugLog func(format string, args ...any)
}

func (d WorkerDeps) debugf(format string, args ...any) {
	if d.DebugLog != nil {
		d.DebugLog(format, args...)
	}
}

var runtimeMu sync.Mutex
var pinRegistrars = map[string][]pins.Descriptor{}
var providerRegistrars = map[string][]providerReg{}
var workerStarts = map[string]func(ctx context.Context, d WorkerDeps){}

// providerReg — провайдер out-пина, объявленный аддоном.
type providerReg struct {
	pinID      string
	providerID string
	fn         pins.ProviderFunc
}

// RegisterPins — объявить пины аддона (из init() пакета-аддона; дубликат
// id аддона — паника вайринга, как у Register). Реальная регистрация в
// реестре — RegisterAllPins при сборке шины.
func RegisterPins(id string, ds ...pins.Descriptor) {
	id = normalizeID(id)
	if id == "" || len(ds) == 0 {
		panic("addons: RegisterPins: пустой id или список пинов")
	}
	runtimeMu.Lock()
	defer runtimeMu.Unlock()
	if _, dup := pinRegistrars[id]; dup {
		panic(fmt.Sprintf("addons: duplicate pin registration %q", id))
	}
	pinRegistrars[id] = ds
}

// RegisterAllPins регистрирует пины всех аддонов в реестре шины.
// Вызывается из newPinsBus после registerCorePins. Неизвестный аддон или
// зарезервированный домен — ошибка в лог (не паника: реестр уже живёт).
func RegisterAllPins(reg *pins.Registry) {
	if reg == nil {
		return
	}
	runtimeMu.Lock()
	ids := make([]string, 0, len(pinRegistrars))
	for id := range pinRegistrars {
		ids = append(ids, id)
	}
	snapshot := make(map[string][]pins.Descriptor, len(pinRegistrars))
	for id, ds := range pinRegistrars {
		snapshot[id] = ds
	}
	runtimeMu.Unlock()
	for _, id := range ids {
		if !Known(id) {
			fmt.Printf("[addons] %s: пины без Register манифеста — пропуск\n", id)
			continue
		}
		for _, d := range snapshot[id] {
			if pins.Domain(d.ID) != id {
				fmt.Printf("[addons] %s: пин %s вне домена аддона — пропуск\n", id, d.ID)
				continue
			}
			if err := reg.RegisterE(d); err != nil {
				fmt.Printf("[addons] %s: пин %s: %v\n", id, d.ID, err)
			}
		}
	}
}

// RegisterOutProvider — объявить провайдер out-пина аддона (из init()).
// Контракт каталога: out-пин обязан иметь провайдера при сборке шины
// (pins_contract_test), поэтому провайдер вешается в newPinsBus, а не при
// старте воркера; сам провайдер маршрутизирует вызов в живой воркер.
func RegisterOutProvider(id, pinID, providerID string, fn pins.ProviderFunc) {
	id = normalizeID(id)
	if id == "" || fn == nil {
		panic("addons: RegisterOutProvider: пустой id или nil")
	}
	runtimeMu.Lock()
	defer runtimeMu.Unlock()
	providerRegistrars[id] = append(providerRegistrars[id],
		providerReg{pinID: pinID, providerID: providerID, fn: fn})
}

// RegisterOutProviders вешает провайдеры аддонов на шину (вызывается из
// newPinsBus после RegisterAllPins; домен пина = id аддона).
func RegisterOutProviders(bus *pins.Bus) {
	if bus == nil {
		return
	}
	runtimeMu.Lock()
	snapshot := make(map[string][]providerReg, len(providerRegistrars))
	for id, regs := range providerRegistrars {
		snapshot[id] = append([]providerReg(nil), regs...)
	}
	runtimeMu.Unlock()
	for id, regs := range snapshot {
		if !Known(id) {
			fmt.Printf("[addons] %s: провайдер без Register манифеста — пропуск\n", id)
			continue
		}
		for _, reg := range regs {
			if pins.Domain(reg.pinID) != id {
				fmt.Printf("[addons] %s: провайдер пина %s вне домена аддона — пропуск\n", id, reg.pinID)
				continue
			}
			if err := bus.RegisterProvider(reg.pinID, reg.providerID, reg.fn); err != nil {
				fmt.Printf("[addons] %s: провайдер %s: %v\n", id, reg.pinID, err)
			}
		}
	}
}

// RegisterWorker — зарегистрировать старт воркера аддона (из init()).
// Старт — один goroutine на аддон; повторный RegisterWorker с тем же id —
// паника вайринга.
func RegisterWorker(id string, fn func(ctx context.Context, d WorkerDeps)) {
	id = normalizeID(id)
	if id == "" || fn == nil {
		panic("addons: RegisterWorker: пустой id или nil")
	}
	runtimeMu.Lock()
	defer runtimeMu.Unlock()
	if _, dup := workerStarts[id]; dup {
		panic(fmt.Sprintf("addons: duplicate worker %q", id))
	}
	workerStarts[id] = fn
}

// StartWorkers запускает воркеры всех зарегистрированных аддонов
// (вызывается слушателем один раз за процесс). Горутины живут до отмены
// ctx; проверка addons.Enabled — ответственность самого воркера.
func StartWorkers(ctx context.Context, d WorkerDeps) {
	runtimeMu.Lock()
	fns := make([]func(context.Context, WorkerDeps), 0, len(workerStarts))
	for _, fn := range workerStarts {
		fns = append(fns, fn)
	}
	runtimeMu.Unlock()
	for _, fn := range fns {
		go fn(ctx, d)
	}
}
