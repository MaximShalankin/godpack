package pins

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sync"
	"time"
)

// ProviderFunc — исполнитель выходного пина. Провайдер получает уже
// нормализованный payload (map/JSON-значения).
type ProviderFunc func(ctx context.Context, c Call) (ProviderResult, error)

type providerEntry struct {
	id string
	fn ProviderFunc
}

type idemEntry struct {
	hash    string
	result  Result
	expires time.Time
}

// Bus — шина пинов: подписки, эмит событий, вызовы провайдеров,
// idempotency-кэш и аудит. Никакой доменной логики здесь нет.
type Bus struct {
	reg   *Registry
	auth  Authorizer
	audit *Audit

	mu        sync.RWMutex
	subs      map[string]map[int64]*Subscription
	nextSub   int64
	providers map[string][]providerEntry
	states    map[string]Event
	revisions map[string]int64

	idemMu  sync.Mutex
	idem    map[string]idemEntry
	idemTTL time.Duration

	journal *Journal // durable replay; nil — replay недоступен

	now func() time.Time
}

// NewBus создаёт шину. auth=nil → AllowAll; audit=nil → без аудита.
func NewBus(reg *Registry, auth Authorizer, audit *Audit) *Bus {
	if reg == nil {
		reg = NewRegistry()
	}
	if auth == nil {
		auth = AllowAll{}
	}
	return &Bus{
		reg:       reg,
		auth:      auth,
		audit:     audit,
		subs:      map[string]map[int64]*Subscription{},
		providers: map[string][]providerEntry{},
		states:    map[string]Event{},
		revisions: map[string]int64{},
		idem:      map[string]idemEntry{},
		idemTTL:   24 * time.Hour,
		now:       time.Now,
	}
}

// Registry возвращает реестр шины.
func (b *Bus) Registry() *Registry { return b.reg }

// SetJournal включает durable replay: каждое Emit дописывается в журнал.
func (b *Bus) SetJournal(j *Journal) { b.journal = j }

// DurableReplay сообщает, доступен ли журнал.
func (b *Bus) DurableReplay() bool { return b.journal != nil }

// Replay читает хвост журнала (nil-журнал → nil).
func (b *Bus) Replay(pin, sinceID string, limit int) []Event {
	if b.journal == nil {
		return nil
	}
	return b.journal.Replay(pin, sinceID, limit)
}

// SetClock подменяет время (тесты).
func (b *Bus) SetClock(fn func() time.Time) {
	if fn != nil {
		b.now = fn
	}
}

// SetIdempotencyTTL меняет TTL кэша (тесты).
func (b *Bus) SetIdempotencyTTL(d time.Duration) {
	if d > 0 {
		b.idemTTL = d
	}
}

// --- подписки ---

// Subscription — буфер подписчика. Продюсер никогда не блокируется:
// при переполнении теряется самый старый элемент, счётчик dropped
// отдаётся в следующем Poll.
type Subscription struct {
	id     int64
	pin    string
	max    int
	notify chan struct{}

	mu      sync.Mutex
	buf     []Event
	dropped int64
	closed  bool

	remove func(*Subscription)

	// infra — подписка инфраструктуры (рантайм проводов), а не
	// слушателя: не учитывается в SubscriberCount, чтобы ленивые
	// проекции (in.sessions.snapshot) не строились ради самих проводов.
	infra bool
}

// Pin — пин подписки.
func (s *Subscription) Pin() string { return s.pin }

// Poll забирает накопленные события и счётчик пропущенных.
func (s *Subscription) Poll() ([]Event, int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	events := s.buf
	dropped := s.dropped
	s.buf = nil
	s.dropped = 0
	return events, dropped
}

// Wait ждёт новое событие или отмену контекста.
func (s *Subscription) Wait(ctx context.Context) bool {
	select {
	case <-s.notify:
		return true
	case <-ctx.Done():
		return false
	}
}

// Dropped — накопленный счётчик пропущенных.
func (s *Subscription) Dropped() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.dropped
}

// Close отписывает и освобождает буфер.
func (s *Subscription) Close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	s.buf = nil
	s.mu.Unlock()
	if s.remove != nil {
		s.remove(s)
	}
}

func (s *Subscription) push(ev Event) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	if len(s.buf) >= s.max {
		s.buf = s.buf[1:]
		s.dropped++
	}
	s.buf = append(s.buf, ev)
	s.mu.Unlock()
	select {
	case s.notify <- struct{}{}:
	default:
	}
}

// Subscribe открывает подписку на входной пин. Для state-пина буфер
// сразу получает текущий снапшот.
func (b *Bus) Subscribe(pinID string, buffer int) (*Subscription, error) {
	return b.subscribe(pinID, buffer, false)
}

// SubscribeInternal — подписка инфраструктуры (WireRuntime и подобные):
// события приходят как обычно, но подписчик не считается «слушателем»
// в SubscriberCount. Продюсеры ленивых проекций (in.sessions.snapshot)
// строят rich-payload только при наличии внешних подписчиков.
func (b *Bus) SubscribeInternal(pinID string, buffer int) (*Subscription, error) {
	return b.subscribe(pinID, buffer, true)
}

func (b *Bus) subscribe(pinID string, buffer int, infra bool) (*Subscription, error) {
	d, ok := b.reg.Lookup(pinID)
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrNotFound, pinID)
	}
	if d.Kind != KindIn {
		return nil, fmt.Errorf("%w: %s не входной пин", ErrBadRequest, pinID)
	}
	if buffer <= 0 {
		buffer = 64
	}
	if buffer > 4096 {
		buffer = 4096
	}
	b.mu.Lock()
	if len(b.subs[pinID]) >= d.Limits.MaxSubscriptions {
		b.mu.Unlock()
		return nil, fmt.Errorf("%w: %s", ErrLimited, pinID)
	}
	b.nextSub++
	sub := &Subscription{
		id:     b.nextSub,
		pin:    pinID,
		max:    buffer,
		notify: make(chan struct{}, 1),
		infra:  infra,
	}
	sub.remove = b.removeSub
	if b.subs[pinID] == nil {
		b.subs[pinID] = map[int64]*Subscription{}
	}
	b.subs[pinID][sub.id] = sub
	if d.Mode == ModeState {
		if ev, ok := b.states[pinID]; ok {
			sub.push(ev)
		}
	}
	b.mu.Unlock()
	return sub, nil
}

// SubscriberCount — число внешних подписчиков пина (инфраструктурные,
// например WireRuntime, не считаются).
func (b *Bus) SubscriberCount(pinID string) int {
	b.mu.RLock()
	defer b.mu.RUnlock()
	n := 0
	for _, s := range b.subs[pinID] {
		if !s.infra {
			n++
		}
	}
	return n
}

func (b *Bus) removeSub(s *Subscription) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if subs, ok := b.subs[s.pin]; ok {
		delete(subs, s.id)
		if len(subs) == 0 {
			delete(b.subs, s.pin)
		}
	}
}

// --- эмит ---

// Emit публикует событие и возвращает обогащённый конверт (id, ts,
// revision). Продюсер не ждёт подписчиков; state-пин получает монотонную
// revision и запоминается как снапшот.
func (b *Bus) Emit(ev Event) (Event, error) {
	d, ok := b.reg.Lookup(ev.Pin)
	if !ok {
		return Event{}, fmt.Errorf("%w: %s", ErrNotFound, ev.Pin)
	}
	if d.Kind != KindIn {
		return Event{}, fmt.Errorf("%w: %s не входной пин", ErrBadRequest, ev.Pin)
	}
	if ev.V == 0 {
		ev.V = d.V
	}
	if ev.V != d.V {
		return Event{}, fmt.Errorf("%w: %s v%d (нужен v%d)", ErrUnsupportedVersion, ev.Pin, ev.V, d.V)
	}
	if ev.ID == "" {
		ev.ID = NewEventID()
	}
	if ev.TS.IsZero() {
		ev.TS = b.now()
	}
	payload, err := MarshalPayload(ev.Payload)
	if err != nil {
		return Event{}, fmt.Errorf("%w: payload: %v", ErrBadRequest, err)
	}
	ev.Payload = payload
	if err := validateSchema(d.Schemas.Payload, payload, d.Limits.MaxPayloadBytes); err != nil {
		return Event{}, err
	}
	if d.Mode == ModeState {
		b.mu.Lock()
		b.revisions[ev.Pin]++
		ev.Revision = b.revisions[ev.Pin]
		b.states[ev.Pin] = ev
		b.mu.Unlock()
	}
	b.audit.Write(AuditRecord{
		Kind: "emit", Pin: ev.Pin, V: ev.V,
		Session: ev.Session, Project: ev.Project,
		OK: true, EventID: ev.ID,
	})
	// Durable replay: журнал пишется до доставки подписчикам.
	// State-пины (снапшоты) не журналируем: подписчик получает снапшот
	// при подключении, а журнал раздувался бы копиями богатого состояния.
	if b.journal != nil && d.Mode == ModeEvent {
		b.journal.Append(ev)
	}
	b.mu.RLock()
	subs := make([]*Subscription, 0, len(b.subs[ev.Pin]))
	for _, s := range b.subs[ev.Pin] {
		subs = append(subs, s)
	}
	b.mu.RUnlock()
	for _, s := range subs {
		s.push(ev)
	}
	return ev, nil
}

func validateSchema(s *Schema, payload any, maxBytes int) error {
	if payload == nil {
		return s.Validate(nil)
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("%w: payload: %v", ErrBadRequest, err)
	}
	if maxBytes > 0 && len(raw) > maxBytes {
		return fmt.Errorf("%w: %d > %d байт", ErrPayloadTooLarge, len(raw), maxBytes)
	}
	if err := s.Validate(payload); err != nil {
		return fmt.Errorf("%w: %v", ErrBadRequest, err)
	}
	return nil
}

// --- провайдеры и вызовы ---

// RegisterProvider регистрирует исполнителя выходного пина.
func (b *Bus) RegisterProvider(pinID, providerID string, fn ProviderFunc) error {
	d, ok := b.reg.Lookup(pinID)
	if !ok {
		return fmt.Errorf("%w: %s", ErrNotFound, pinID)
	}
	if d.Kind != KindOut {
		return fmt.Errorf("%w: %s не выходной пин", ErrBadRequest, pinID)
	}
	if providerID == "" || fn == nil {
		return fmt.Errorf("%w: провайдер %q", ErrBadRequest, providerID)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, p := range b.providers[pinID] {
		if p.id == providerID {
			return fmt.Errorf("pins: провайдер %s уже есть у %s", providerID, pinID)
		}
	}
	b.providers[pinID] = append(b.providers[pinID], providerEntry{id: providerID, fn: fn})
	return nil
}

// ProviderIDs — имена провайдеров пина (порядок регистрации).
func (b *Bus) ProviderIDs(pinID string) []string {
	b.mu.RLock()
	defer b.mu.RUnlock()
	out := make([]string, 0, len(b.providers[pinID]))
	for _, p := range b.providers[pinID] {
		out = append(out, p.id)
	}
	return out
}

// Call вызывает выходной пин. Ошибка возвращается только для отказов
// до исполнения (нет пина/прав/схемы/провайдера); результат провайдеров
// — в Result.
func (b *Bus) Call(ctx context.Context, c Call) (Result, error) {
	res := Result{CallID: NewCallID()}
	d, ok := b.reg.Lookup(c.Pin)
	if !ok {
		return failed(res, ErrNotFound, "пин не найден")
	}
	if d.Kind != KindOut {
		return failed(res, ErrBadRequest, "не выходной пин")
	}
	if c.V == 0 {
		c.V = d.V
	}
	res.V = c.V
	if c.V != d.V {
		return failed(res, ErrUnsupportedVersion, "версия не поддерживается")
	}
	if c.Caller.Kind == "" {
		return failed(res, ErrForbidden, "caller не определён")
	}
	if err := b.auth.Authorize(AuthRequest{
		Principal: c.Caller, Descriptor: d, Action: ActionCall,
		Project: c.Project, Session: c.Session,
	}); err != nil {
		// Отказ тоже попадает в аудит: попытки доступа к опасным пинам
		// должны быть видны, даже когда вызов не дошёл до провайдера.
		b.audit.Write(AuditRecord{
			Kind: "call", Pin: c.Pin, V: c.V,
			Caller: c.Caller.String(), Session: c.Session, Project: c.Project,
			OK: false, ErrorCode: ErrorCode(ErrForbidden), CallID: res.CallID,
		})
		return failed(res, ErrForbidden, err.Error())
	}
	payload, err := MarshalPayload(c.Payload)
	if err != nil {
		return failed(res, ErrBadRequest, "payload: "+err.Error())
	}
	c.Payload = payload
	if err := validateSchema(d.Schemas.Input, payload, d.Limits.MaxPayloadBytes); err != nil {
		return failed(res, err, err.Error())
	}

	providers := b.providersFor(c.Pin, c.Target)
	if len(providers) == 0 {
		return failed(res, ErrNoProvider, "нет провайдера")
	}

	idemKey := ""
	if c.IdempotencyKey != "" {
		idemKey = c.Caller.String() + "|" + c.Pin + "|" + fmt.Sprint(c.V) + "|" + c.IdempotencyKey
		hash := payloadHash(payload)
		if cached, state := b.idemLookup(idemKey, hash); state == idemHit {
			cached.Replayed = true
			return cached, nil
		} else if state == idemConflict {
			return failed(res, ErrConflict, "idempotency key с другим payload")
		}
	}

	if ctx == nil {
		ctx = context.Background()
	}
	timeout := c.TimeoutMS
	if timeout <= 0 {
		timeout = d.Limits.TimeoutMS
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(timeout)*time.Millisecond)
	defer cancel()

	start := b.now()
	for _, p := range providers {
		pr, err := p.fn(ctx, c)
		if err != nil {
			pr = ProviderResult{
				Provider:  p.id,
				OK:        false,
				Error:     err.Error(),
				ErrorCode: ErrorCode(err),
			}
		}
		if pr.Provider == "" {
			pr.Provider = p.id
		}
		pr.LatencyMS = b.now().Sub(start).Milliseconds()
		res.Results = append(res.Results, pr)
	}
	res.OK = true
	for _, pr := range res.Results {
		if !pr.OK {
			res.OK = false
			break
		}
	}
	if res.OK {
		res.Status = OpSucceeded
	} else {
		res.Status = OpFailed
		res.ErrorCode = "provider_failed"
		res.Error = "один или несколько провайдеров вернули ошибку"
	}
	if idemKey != "" {
		b.idemStore(idemKey, payloadHash(payload), res)
	}
	b.audit.Write(AuditRecord{
		Kind: "call", Pin: c.Pin, V: c.V, Caller: c.Caller.String(),
		Session: c.Session, Project: c.Project,
		OK: res.OK, LatencyMS: b.now().Sub(start).Milliseconds(),
		ErrorCode: res.ErrorCode, CallID: res.CallID,
	})
	return res, nil
}

func failed(res Result, err error, msg string) (Result, error) {
	res.OK = false
	res.Status = OpFailed
	res.ErrorCode = ErrorCode(err)
	res.Error = msg
	return res, err
}

func (b *Bus) providersFor(pinID, target string) []providerEntry {
	b.mu.RLock()
	defer b.mu.RUnlock()
	all := b.providers[pinID]
	if target == "" || target == "auto" {
		return append([]providerEntry(nil), all...)
	}
	out := make([]providerEntry, 0, 1)
	for _, p := range all {
		if p.id == target {
			out = append(out, p)
		}
	}
	return out
}

func payloadHash(payload any) string {
	raw, _ := json.Marshal(payload)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

type idemState int

const (
	idemMiss idemState = iota
	idemHit
	idemConflict
)

func (b *Bus) idemLookup(key, hash string) (Result, idemState) {
	b.idemMu.Lock()
	defer b.idemMu.Unlock()
	entry, ok := b.idem[key]
	if !ok {
		return Result{}, idemMiss
	}
	if b.now().After(entry.expires) {
		delete(b.idem, key)
		return Result{}, idemMiss
	}
	if entry.hash != hash {
		return Result{}, idemConflict
	}
	return entry.result, idemHit
}

func (b *Bus) idemStore(key, hash string, res Result) {
	b.idemMu.Lock()
	defer b.idemMu.Unlock()
	if len(b.idem) > 4096 {
		now := b.now()
		for k, e := range b.idem {
			if now.After(e.expires) {
				delete(b.idem, k)
			}
		}
	}
	b.idem[key] = idemEntry{hash: hash, result: res, expires: b.now().Add(b.idemTTL)}
}
