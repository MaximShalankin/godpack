package addons

// Advisory-пины дисковых аддонов. Внешний аддон не
// компилируется в ядро, поэтому у него нет Go-стороны RegisterPins:
// дескрипторы пинов регистрируются из манифеста (pins.provides).
// Гранты advisory: in.* — state-пин без схемы payload
// (формат данных — контракт самого аддона), out.* — call-пин; если аддон
// объявил capabilities:["worker"], на out.*-пин встаёт реле-провайдер
// (worker_bridge.go), доставляющий вызовы внешнему воркеру.
//
// Регистрация идемпотентна: пин, уже присутствующий в реестре (встроенный
// аддон или предыдущий скан), не перетирается. Снятие пинов при удалении
// аддона не поддерживается — каталог живёт до рестарта (как и гранты
// встроенных аддонов).

import (
	"fmt"
	"strings"

	"github.com/MaximShalankin/godpack/internal/pins"
)

// AdvisoryDescriptor — дескриптор пина, задекларированного в манифесте
// дискового аддона. Домен пина = id аддона (проверяет validateManifest).
func AdvisoryDescriptor(m Manifest, pinID string) pins.Descriptor {
	d := pins.Descriptor{
		ID:          pinID,
		V:           1,
		Title:       fmt.Sprintf("%s — %s", m.Title, pinID),
		Description: "advisory-пин дискового аддона (манифест pins.provides)",
		Sources:     []string{m.ID},
	}
	if strings.HasPrefix(pinID, "out.") {
		d.Kind = pins.KindOut
		d.Mode = pins.ModeCall
	} else {
		d.Kind = pins.KindIn
		d.Mode = pins.ModeState
	}
	return d.Defaults()
}

// SyncExternalPins — зарегистрировать advisory-пины дисковых аддонов в
// шине. Вызывается webui при скане .godpack-addons (подхват без
// рестарта). bus == nil (пины выключены) — no-op. Возвращает число
// впервые зарегистрированных дескрипторов (для лога).
func SyncExternalPins(bus *pins.Bus) int {
	if bus == nil {
		return 0
	}
	reg := bus.Registry()
	added := 0
	for _, m := range Externals() {
		for _, pid := range m.Pins.Provides {
			if _, exists := reg.Lookup(pid); !exists {
				if err := reg.RegisterE(AdvisoryDescriptor(m, pid)); err != nil {
					continue // невалидный/гонка — пин остаётся незарегистрированным
				}
				added++
			}
			if strings.HasPrefix(pid, "out.") && m.HasCapability("worker") {
				if len(bus.ProviderIDs(pid)) == 0 {
					_ = bus.RegisterProvider(pid, m.ID, RelayProvider(m.ID))
				}
			}
		}
	}
	return added
}
