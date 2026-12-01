// Package pins — универсальный контракт входов и выходов godpack
// : дескрипторы, реестр, конверты, классы доставки,
// capabilities, шина и wires. Пакет не знает о доменах ядра: сессии,
// Telegram и tmux — это продюсеры и провайдеры, которые регистрируют
// пин-возможности снаружи (cmd/godpack и аддоны).
package pins

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
)

// Kind — направление пина.
type Kind string

const (
	KindIn  Kind = "in"  // источник → шина → подписчик
	KindOut Kind = "out" // вызывающий → шина → провайдер
)

// Mode — семантика пина.
type Mode string

const (
	ModeEvent Mode = "event" // «это произошло»
	ModeState Mode = "state" // «вот текущее состояние»
	ModeCall  Mode = "call"  // «прошу выполнить»
)

// Delivery — класс доставки: политика переполнения
// и replay зависит от класса, а не от «универсального drop-oldest».
type Delivery string

const (
	DeliveryTelemetry Delivery = "telemetry" // пропуски допустимы
	DeliveryState     Delivery = "state"     // коалесинг + resync
	DeliveryDurable   Delivery = "durable"   // журнал, потом доставка
	DeliveryLive      Delivery = "live"      // best-effort
	DeliveryCall      Delivery = "call"      // лимит in-flight
)

// Stability — обещание стабильности пина.
type Stability string

const (
	StabilityStable       Stability = "stable"
	StabilityBeta         Stability = "beta"
	StabilityExperimental Stability = "experimental"
)

// Action — что субъект хочет сделать с пином.
type Action string

const (
	ActionSubscribe Action = "subscribe"
	ActionCall      Action = "call"
	ActionEmit      Action = "emit"
)

// Limits — бюджет одного пина.
type Limits struct {
	MaxPayloadBytes  int `json:"max_payload_bytes,omitempty"`
	MaxSubscriptions int `json:"max_subscriptions,omitempty"`
	MaxInflight      int `json:"max_inflight,omitempty"`
	RawMaxBytes      int `json:"raw_max_bytes,omitempty"`
	TimeoutMS        int `json:"timeout_ms,omitempty"`
}

var defaultLimits = Limits{
	MaxPayloadBytes:  64 << 10,
	MaxSubscriptions: 32,
	MaxInflight:      64,
	RawMaxBytes:      16 << 10,
	TimeoutMS:        10_000,
}

// Schemas — три схемы одного пина: вход, выход, ошибка. Для in-пинов
// вместо input используется payload.
type Schemas struct {
	Payload *Schema `json:"payload,omitempty"`
	Input   *Schema `json:"input,omitempty"`
	Output  *Schema `json:"output,omitempty"`
	Error   *Schema `json:"error,omitempty"`
}

// Descriptor — карточка пина.
type Descriptor struct {
	ID          string    `json:"id"`
	V           int       `json:"v"`
	Kind        Kind      `json:"kind"`
	Mode        Mode      `json:"mode"`
	Delivery    Delivery  `json:"delivery,omitempty"`
	Title       string    `json:"title"`
	Description string    `json:"description,omitempty"`
	Capability  string    `json:"capability,omitempty"`
	Stability   Stability `json:"stability,omitempty"`
	Sources     []string  `json:"sources,omitempty"`
	Providers   []string  `json:"providers,omitempty"`
	Schemas     Schemas   `json:"schemas,omitempty"`
	Limits      Limits    `json:"limits,omitempty"`
	Deprecated  bool      `json:"deprecated,omitempty"`
}

// pinIDRe — in|out.<domain>.<name>, домен и имя — kebab-case.
var pinIDRe = regexp.MustCompile(`^(in|out)\.[a-z][a-z0-9-]*\.[a-z][a-z0-9-]*$`)

// ValidID сообщает, что id соответствует формату in|out.<domain>.<name>.
// Нужен потребителям каталога (манифесты аддонов, wires) до регистрации.
func ValidID(id string) bool { return pinIDRe.MatchString(id) }

// ReservedDomains — домены ядра. Аддон публикует пины только в домене
// со своим id.
var ReservedDomains = map[string]bool{
	"agent": true, "session": true, "sessions": true, "inbox": true,
	"schedule": true, "telegram": true, "web": true, "instance": true,
	"instances": true, "transcript": true, "interp": true, "vault": true,
	"tickets": true, "notify": true, "event": true, "http": true,
	"shell": true, "fs": true, "ui": true, "system": true, "core": true,
}

// Domain возвращает домен пина (второй сегмент id).
func Domain(id string) string {
	parts := strings.Split(id, ".")
	if len(parts) < 2 {
		return ""
	}
	return parts[1]
}

// IsReservedDomain сообщает, занят ли домен ядром.
func IsReservedDomain(id string) bool {
	return ReservedDomains[Domain(id)]
}

// CapabilityFor — строка capability для действия.
func CapabilityFor(id string, action Action) string {
	return "pin." + id + ":" + string(action)
}

// Defaults заполняет необязательные поля разумными значениями:
// stability=beta (stable — только проверенное подмножество), delivery
// выводится из mode, capability — из id, limits — дефолтные.
func (d Descriptor) Defaults() Descriptor {
	if d.V == 0 {
		d.V = 1
	}
	if d.Stability == "" {
		d.Stability = StabilityBeta
	}
	if d.Delivery == "" {
		switch {
		case d.Kind == KindOut:
			d.Delivery = DeliveryCall
		case d.Mode == ModeState:
			d.Delivery = DeliveryState
		case d.Mode == ModeEvent:
			d.Delivery = DeliveryLive
		}
	}
	if d.Capability == "" {
		if d.Kind == KindOut {
			d.Capability = CapabilityFor(d.ID, ActionCall)
		} else {
			d.Capability = CapabilityFor(d.ID, ActionSubscribe)
		}
	}
	d.Limits = mergeLimits(d.Limits)
	return d
}

func mergeLimits(l Limits) Limits {
	if l.MaxPayloadBytes <= 0 {
		l.MaxPayloadBytes = defaultLimits.MaxPayloadBytes
	}
	if l.MaxSubscriptions <= 0 {
		l.MaxSubscriptions = defaultLimits.MaxSubscriptions
	}
	if l.MaxInflight <= 0 {
		l.MaxInflight = defaultLimits.MaxInflight
	}
	if l.RawMaxBytes <= 0 {
		l.RawMaxBytes = defaultLimits.RawMaxBytes
	}
	if l.TimeoutMS <= 0 {
		l.TimeoutMS = defaultLimits.TimeoutMS
	}
	return l
}

// Validate проверяет дескриптор (после Defaults).
func (d Descriptor) Validate() error {
	if !pinIDRe.MatchString(d.ID) {
		return fmt.Errorf("pins: неверный id %q (ожидается in|out.<domain>.<name>)", d.ID)
	}
	if d.Kind != KindIn && d.Kind != KindOut {
		return fmt.Errorf("pins: %s: неверный kind %q", d.ID, d.Kind)
	}
	if !strings.HasPrefix(d.ID, string(d.Kind)+".") {
		return fmt.Errorf("pins: %s: kind %q не совпадает с префиксом id", d.ID, d.Kind)
	}
	switch d.Kind {
	case KindIn:
		if d.Mode != ModeEvent && d.Mode != ModeState {
			return fmt.Errorf("pins: %s: in-пин должен быть event|state, получен %q", d.ID, d.Mode)
		}
		if d.Mode == ModeState && d.Delivery != DeliveryState {
			return fmt.Errorf("pins: %s: state-пин должен иметь delivery=state", d.ID)
		}
		if d.Mode == ModeEvent && d.Delivery == DeliveryState {
			return fmt.Errorf("pins: %s: event-пин не может иметь delivery=state", d.ID)
		}
	case KindOut:
		if d.Mode != ModeCall {
			return fmt.Errorf("pins: %s: out-пин должен быть call, получен %q", d.ID, d.Mode)
		}
		if d.Delivery != DeliveryCall {
			return fmt.Errorf("pins: %s: out-пин должен иметь delivery=call", d.ID)
		}
	}
	if strings.TrimSpace(d.Title) == "" {
		return fmt.Errorf("pins: %s: пустой title", d.ID)
	}
	if d.V < 1 {
		return fmt.Errorf("pins: %s: версия должна быть >= 1", d.ID)
	}
	return nil
}

// Registry — потокобезопасный реестр дескрипторов.
type Registry struct {
	mu   sync.RWMutex
	byID map[string]Descriptor
}

// NewRegistry создаёт пустой реестр.
func NewRegistry() *Registry {
	return &Registry{byID: map[string]Descriptor{}}
}

// Register регистрирует дескриптор. Дубликат и невалидный дескриптор —
// ошибка вайринга, поэтому panic (как у actions/addons).
func (r *Registry) Register(d Descriptor) {
	if err := r.RegisterE(d); err != nil {
		panic(err)
	}
}

// RegisterE — вариант с ошибкой вместо panic.
func (r *Registry) RegisterE(d Descriptor) error {
	d = d.Defaults()
	if err := d.Validate(); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.byID[d.ID]; ok {
		return fmt.Errorf("pins: %s уже зарегистрирован", d.ID)
	}
	r.byID[d.ID] = d
	return nil
}

// Lookup возвращает дескриптор по id.
func (r *Registry) Lookup(id string) (Descriptor, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	d, ok := r.byID[id]
	return d, ok
}

// List возвращает каталог, отсортированный по id.
func (r *Registry) List() []Descriptor {
	r.mu.RLock()
	out := make([]Descriptor, 0, len(r.byID))
	for _, d := range r.byID {
		out = append(out, d)
	}
	r.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Len — число пинов.
func (r *Registry) Len() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.byID)
}
