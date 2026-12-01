package tickets

// spec.go — спека tickets от vault-core (порция 1):
// `vault-core spec tickets` — единственный источник enum'а статусов,
// синоним-карты легаси и рекомендованных секций. Кэш с TTL, чтобы доска
// не дёргала бинарь на каждый запрос; при недоступном/битом vault-core —
// встроенный канон (доска работает всегда, фолбэк-контракт запроса).

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// TicketSpec — нужная доске выжимка спеки vault-core.
type TicketSpec struct {
	Enum          []string          // порядок канонических колонок
	SynonymToEnum map[string]string // UPPER токен → enum (enum маппится сам в себя)
	Sections      []string          // рекомендованные секции (шаблон создания)
}

// builtinSpec — фолбэк: канон доски до появления спеки.
var builtinSpec = &TicketSpec{
	Enum:          []string{"OPEN", "IN_PROGRESS", "CLOSED", "PARKED"},
	SynonymToEnum: map[string]string{},
	Sections:      []string{"Цель", "Порции", "DoD", "Риски и ограничения", "Хронология"},
}

var (
	specMu    sync.Mutex
	specCache *TicketSpec
	specAt    time.Time
	specTTL   = 60 * time.Second
	// execSpec — шов для тестов (подмена вызова vault-core).
	// Listener живёт под launchd с урезанным PATH — поэтому после
	// LookPath пробуем ~/bin/vault-core (там лежит шим).
	execSpec = func() ([]byte, error) {
		bin, err := exec.LookPath("vault-core")
		if err != nil {
			home, herr := os.UserHomeDir()
			if herr != nil {
				return nil, err
			}
			bin = filepath.Join(home, "bin", "vault-core")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		return exec.CommandContext(ctx, bin, "spec", "tickets").Output()
	}
)

// SpecTickets — спека из кэша или свежий вызов; любой сбой → встроенный
// канон (и лог). Контракт запроса: недоступный валидатор не блокирует.
func SpecTickets() *TicketSpec {
	specMu.Lock()
	defer specMu.Unlock()
	if specCache != nil && time.Since(specAt) < specTTL {
		return specCache
	}
	spec := builtinSpec
	out, err := execSpec()
	if err != nil {
		DebugLog("tickets: vault-core spec недоступен (%v) — встроенный канон", err)
	} else if parsed, perr := parseSpec(out); perr != nil {
		DebugLog("tickets: битая спека (%v) — встроенный канон", perr)
	} else {
		spec = parsed
	}
	specCache = spec
	specAt = time.Now()
	return spec
}

// parseSpec — разбор JSON `vault-core spec tickets`.
func parseSpec(data []byte) (*TicketSpec, error) {
	var raw struct {
		Header struct {
			Required struct {
				Status struct {
					Enum []string `json:"enum"`
				} `json:"Status"`
			} `json:"required"`
		} `json:"header"`
		Sections struct {
			Recommended []string `json:"recommended"`
		} `json:"sections"`
		Legacy struct {
			Synonyms map[string][]string `json:"status_synonyms"`
		} `json:"legacy"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, err
	}
	enum := raw.Header.Required.Status.Enum
	if len(enum) == 0 {
		return nil, errors.New("spec: пустой status enum")
	}
	syn := map[string]string{}
	for _, e := range enum {
		syn[strings.ToUpper(e)] = e
	}
	for e, list := range raw.Legacy.Synonyms {
		for _, s := range list {
			syn[strings.ToUpper(s)] = e
		}
	}
	return &TicketSpec{Enum: enum, SynonymToEnum: syn, Sections: raw.Sections.Recommended}, nil
}

// NormalizeStatus — enum-статус по спеке; "" — неизвестный (колонка
// остаётся вербатим).
func (sp *TicketSpec) NormalizeStatus(token string) string {
	if sp == nil {
		return ""
	}
	return sp.SynonymToEnum[strings.ToUpper(token)]
}
