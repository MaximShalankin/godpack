package transport

// dispatcher.go — единый policy-гейт входящих.
// Перенесён из TG-адаптера (handleUpdate) без изменения
// семантики: self-filter → резолв принципала (config.ResolvePrincipal —
// переиспользуется, не дублируется) → вердикты.
//
// Dispatcher решает; эффекты (аудит, polite-ответ, ответ на колбэк,
// пин, доставка) исполняет адаптер транспорта по Decision — так в
// пакете нет telegram-импортов и транспортных побочных эффектов.
// Route/delivery (actionRegistry, sessions.ByAddress, deliverUserText)
// — за швом в main: dispatcher только пропускает (Decision.Deliver).

import "github.com/MaximShalankin/godpack/internal/config"

// Resolver — шов на config.ResolvePrincipal (в main передаётся метод
// текущего снапшота конфига).
type Resolver func(transportName, channel, user, chatType string) config.Verdict

// Dispatcher — один на все транспорты. OperatorAllowed — шов на разбор
// slash-команды + read-only allowlist (живёт в main рядом с реестром
// команд); nil → оператору не разрешено ничего.
type Dispatcher struct {
	OperatorAllowed func(text string) bool
}

// Decision — вердикт гейта и указание адаптеру, какие эффекты применить.
// Поля независимы: адаптер применяет их в каноническом порядке
// (аудит → ответ на колбэк → polite-ответ → route).
type Decision struct {
	Verdict config.Verdict
	// Self — собственный/сервисный источник: молча, без аудита и ответа.
	Self bool
	// AuditDeny — записать deny-аудит (без текста входящего).
	AuditDeny bool
	// AuditObserve — записать аудит наблюдателя.
	AuditObserve bool
	// Polite — один throttled polite-ответ отказанному.
	Polite bool
	// Deliver — передать в route (реестр команд + доставка в сессию).
	Deliver bool
}

// Dispatch — гейт одного входящего. Семантика бит-в-бит с:
// - self → молча;
// - deny → аудит; polite только при deny-polite (в т.ч. колбэки);
// - observer → аудит, больше ничего;
// - operator → только read-only текстовые команды из allowlist;
// вложения/не-команды → аудит + polite (колбэк оператора — аудит,
// без polite: кнопки гасятся без объяснений);
// - owner (и operator с разрешённой командой) → Deliver.
func (d *Dispatcher) Dispatch(m Message, resolve Resolver) Decision {
	if m.Self {
		return Decision{Self: true}
	}
	v := resolve(m.Transport, m.Ref.Channel, m.From, m.ChatType)
	switch v.Principal.Role {
	case config.RoleDeny:
		dec := Decision{Verdict: v, AuditDeny: true}
		if v.DenyKind == config.DenyPolite {
			dec.Polite = true
		}
		return dec
	case config.RoleObserver:
		return Decision{Verdict: v, AuditObserve: true}
	case config.RoleOperator:
		if m.Kind != KindText || !d.allowed(m.Text) {
			// Колбэк оператора: кнопки — только owner, ответ без polite.
			return Decision{Verdict: v, AuditDeny: true, Polite: m.Kind != KindCallback}
		}
	}
	return Decision{Verdict: v, Deliver: true}
}

// allowed — шов OperatorAllowed с дефолтом «запрещено».
func (d *Dispatcher) allowed(text string) bool {
	if d.OperatorAllowed == nil {
		return false
	}
	return d.OperatorAllowed(text)
}
