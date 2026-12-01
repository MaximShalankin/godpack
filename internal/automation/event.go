// event.go — event-триггеры автоматизаций (slice 5).
//
// Первый и пока единственный источник — in.instance.event; subscriber
// живёт в listener'е (cmd/godpack). Child-события не создают child:
// action.type=instance для event-триггера запрещён в validation (петля).
package automation

import (
	"strings"

	tconfig "github.com/MaximShalankin/godpack/internal/config"
)

const DefaultEventPin = "in.instance.event"

// InstanceEventKinds — допустимые payload.kind для in.instance.event.
var InstanceEventKinds = map[string]bool{
	"created":  true,
	"failed":   true,
	"finished": true,
	"merged":   true,
}

// EffectiveEventPin — пин события; пусто = in.instance.event.
func EffectiveEventPin(a *tconfig.Automation) string {
	if a == nil {
		return DefaultEventPin
	}
	p := strings.TrimSpace(a.Trigger.Event)
	if p == "" {
		return DefaultEventPin
	}
	return p
}

// EventKindAllowed — пустой Kinds = любой kind; иначе точное совпадение.
func EventKindAllowed(kinds []string, kind string) bool {
	if len(kinds) == 0 {
		return true
	}
	kind = strings.TrimSpace(kind)
	if kind == "" {
		return false
	}
	for _, k := range kinds {
		if strings.TrimSpace(k) == kind {
			return true
		}
	}
	return false
}
