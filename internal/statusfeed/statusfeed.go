// Package statusfeed — контракт status feed v1 (docs/status-feed-v1.md,
// F0). Типы снимка и структурная валидация; читательские правила
// (возраст снимка, schema_version) — в reader.go (F4). Writer и
// классификатор — в пакете main (F3), им нужен доступ к tmux/конфигу.
package statusfeed

import (
	"encoding/json"
	"fmt"
	"time"
)

// SchemaVersion — единственная поддерживаемая версия контракта.
const SchemaVersion = 1

// State — допустимые состояния сессии (таблица 7.2 контракта).
type State string

const (
	StateQuestion State = "question" // ждёт ответа на вопрос
	StateError    State = "error"    // свежая ошибка API
	StateWorking  State = "working"  // busy-маркер свежий
	StateDraft    State = "draft"    // черновик в строке ввода
	StateIdle     State = "idle"     // tmux жива, активности нет
	StateDone     State = "done"     // tmux-сессии нет
	StateUnknown  State = "unknown"  // неоднозначность — НЕ догадываемся
)

// validStates — полный enum для валидации.
var validStates = map[State]bool{
	StateQuestion: true, StateError: true, StateWorking: true,
	StateDraft: true, StateIdle: true, StateDone: true, StateUnknown: true,
}

// Rank — приоритет внимания (меньше = срочнее), таблица 7.2.
func (s State) Rank() int {
	switch s {
	case StateQuestion:
		return 0
	case StateError:
		return 1
	case StateDraft, StateUnknown:
		return 2
	case StateWorking:
		return 3
	case StateIdle:
		return 4
	case StateDone:
		return 5
	}
	return 6
}

// Signals — сырые сигналы, из которых writer вывел state. Публикуются для
// прозрачности: читатель может объяснить строку, не переклассифицируя её.
type Signals struct {
	TmuxAlive bool `json:"tmux_alive"`
	BusyAgeS  int  `json:"busy_age_s"` // -1 = маркера нет
	Pending   bool `json:"pending"`
	Draft     bool `json:"draft"`
	APIError  bool `json:"api_error"`
}

// SessionStatus — одна строка снимка.
type SessionStatus struct {
	SessionID   string     `json:"session_id"` // ключ реестра как есть
	TopicID     int64      `json:"topic_id"`
	State       State      `json:"state"`
	StateSince  time.Time  `json:"state_since"`
	LastEventAt *time.Time `json:"last_event_at"` // null — событий не видели
	Backend     string     `json:"backend"`
	Peak        bool       `json:"peak"`
	Summary     string     `json:"summary"`
	Signals     Signals    `json:"signals"`
}

// WriterInfo — кто опубликовал снимок (диагностика рестарта listener'а).
type WriterInfo struct {
	PID               int       `json:"pid"`
	ListenerStartedAt time.Time `json:"listener_started_at"`
}

// Snapshot — корень ~/.godpack-status.json.
type Snapshot struct {
	SchemaVersion int             `json:"schema_version"`
	GeneratedAt   time.Time       `json:"generated_at"`
	Writer        WriterInfo      `json:"writer"`
	Sessions      []SessionStatus `json:"sessions"`
}

// ValidateSnapshot разбирает и структурно валидирует снимок по контракту v1.
// Проверки — только формат и enum; свежесть (generated_at) — забота
// читателя (F4), полнота против реестра — writer'а (F3).
func ValidateSnapshot(data []byte) (*Snapshot, error) {
	var s Snapshot
	if err := json.Unmarshal(data, &s); err != nil {
		return nil, fmt.Errorf("невалидный JSON: %w", err)
	}
	if s.SchemaVersion != SchemaVersion {
		return nil, fmt.Errorf("schema_version=%d, поддерживается %d", s.SchemaVersion, SchemaVersion)
	}
	if s.GeneratedAt.IsZero() {
		return nil, fmt.Errorf("generated_at пуст или не RFC3339")
	}
	seen := make(map[string]bool, len(s.Sessions))
	for i, ss := range s.Sessions {
		if ss.SessionID == "" {
			return nil, fmt.Errorf("sessions[%d]: пустой session_id", i)
		}
		if seen[ss.SessionID] {
			return nil, fmt.Errorf("sessions[%d]: дубль session_id %q", i, ss.SessionID)
		}
		seen[ss.SessionID] = true
		if !validStates[ss.State] {
			return nil, fmt.Errorf("sessions[%d] (%s): недопустимый state %q", i, ss.SessionID, ss.State)
		}
		if ss.StateSince.IsZero() {
			return nil, fmt.Errorf("sessions[%d] (%s): state_since пуст", i, ss.SessionID)
		}
	}
	return &s, nil
}
