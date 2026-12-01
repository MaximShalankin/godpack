package pins

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"time"
)

// Event — конверт входа.
type Event struct {
	ID          string    `json:"id"`
	Pin         string    `json:"pin"`
	V           int       `json:"v"`
	TS          time.Time `json:"ts"`
	Session     string    `json:"session,omitempty"`
	Project     string    `json:"project,omitempty"`
	Harness     string    `json:"harness,omitempty"`
	Source      string    `json:"source,omitempty"`
	TraceID     string    `json:"trace_id,omitempty"`
	CausationID string    `json:"causation_id,omitempty"`
	Revision    int64     `json:"revision,omitempty"`
	Hops        int       `json:"hops,omitempty"` // бюджет wires (защита от петель)
	Payload     any       `json:"payload,omitempty"`
}

// PayloadMap приводит payload к map для сопоставления wires.
func (e Event) PayloadMap() map[string]any {
	if m, ok := e.Payload.(map[string]any); ok {
		return m
	}
	return nil
}

// NewEventID — короткий уникальный id события (ULID-подобный, без
// внешних зависимостей).
func NewEventID() string {
	return newID("evt_")
}

// NewCallID — id вызова.
func NewCallID() string {
	return newID("call_")
}

// NewTraceID — id цепочки причин.
func NewTraceID() string {
	return newID("tr_")
}

func newID(prefix string) string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return fmt.Sprintf("%s%d_%s", prefix, time.Now().UnixNano(), hex.EncodeToString(b[:]))
}

// Call — запрос к выходному пину.
type Call struct {
	Pin            string
	V              int
	Caller         Principal
	Session        string
	Project        string
	Target         string
	Payload        any
	IdempotencyKey string
	TimeoutMS      int
	TraceID        string
	CausationID    string
	Hops           int
}

// PayloadMap приводит payload вызова к map.
func (c Call) PayloadMap() map[string]any {
	if m, ok := c.Payload.(map[string]any); ok {
		return m
	}
	return nil
}

// MarshalPayload превращает типизированный payload в any через JSON —
// единый вид для валидации и провайдеров.
func MarshalPayload(v any) (any, error) {
	if v == nil {
		return nil, nil
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var out any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// OperationState — состояние долгой операции.
type OperationState string

const (
	OpAccepted  OperationState = "accepted"
	OpRunning   OperationState = "running"
	OpSucceeded OperationState = "succeeded"
	OpFailed    OperationState = "failed"
	OpUnknown   OperationState = "unknown"
)

// ProviderResult — результат одного провайдера.
type ProviderResult struct {
	Provider  string         `json:"provider"`
	OK        bool           `json:"ok"`
	LatencyMS int64          `json:"latency_ms,omitempty"`
	Detail    map[string]any `json:"detail,omitempty"`
	Error     string         `json:"error,omitempty"`
	ErrorCode string         `json:"error_code,omitempty"`
}

// Result — агрегированный результат вызова.
type Result struct {
	OK          bool             `json:"ok"`
	CallID      string           `json:"call_id"`
	V           int              `json:"v"`
	Status      OperationState   `json:"status,omitempty"`
	OperationID string           `json:"operation_id,omitempty"`
	Results     []ProviderResult `json:"results,omitempty"`
	ErrorCode   string           `json:"error_code,omitempty"`
	Error       string           `json:"error,omitempty"`
	Replayed    bool             `json:"replayed,omitempty"`
}
