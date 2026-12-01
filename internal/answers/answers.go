package answers

// answers.go — единый контракт решений (эпик multi-chat
//). Ответ = {kind, object_id, choice, actor, transport,
// message_ref}; kind ∈ permission|ask|gate|park|schedule.
//
// Входящие адаптеры каналов (TG callback data, web POST, MM — текстовый
// fallback) парсят своё представление в Answer и сходятся в один
// Resolver. object_id — opaque (без имени сессии): для permission это id
// pending-объекта internal/permissions, для ask — id Question этого
// пакета.
//
// Формат ответа заморожен родительским тикетом; изменения — только
// аддитивно.

import "errors"

// Kind — класс вопроса/кнопки.
type Kind string

const (
	KindPermission Kind = "permission"
	KindAsk        Kind = "ask"
	KindGate       Kind = "gate"
	KindPark       Kind = "park"
	KindSchedule   Kind = "schedule"
)

// ParseKind — Kind из строки ("", false — неизвестный kind).
func ParseKind(s string) (Kind, bool) {
	switch Kind(s) {
	case KindPermission, KindAsk, KindGate, KindPark, KindSchedule:
		return Kind(s), true
	}
	return "", false
}

// Answer — единый ответ на вопрос/кнопку из любого канала.
type Answer struct {
	Kind Kind `json:"kind"`
	// ObjectID — opaque id объекта вопроса (pending-разрешения,
	// Question этого пакета; для legacy-кнопок — их родной id).
	ObjectID string `json:"object_id"`
	// Choice — выбор: allow|deny|skip для permission, индекс опции /
	// "-1" (submit) / "skip" / произвольный текст для ask,
	// pass|fail для gate и т.д.
	Choice string `json:"choice,omitempty"`
	// Actor — субъект ответа (principal: owner/…), заполняет адаптер.
	Actor string `json:"actor,omitempty"`
	// Transport — канал ответа: telegram|web|pane|mattermost|…
	Transport string `json:"transport"`
	// MessageRef — ссылка на карточку в канале (tg:<chat>:<msg>),
	// нужна для cross-channel close.
	MessageRef string `json:"message_ref,omitempty"`
}

// Сентинельные ошибки резолва (зеркалируют permissions.ErrPending*,
// обобщая с permission на все kind).
var (
	// ErrNotFound — объект вопроса не найден.
	ErrNotFound = errors.New("answers: question not found")
	// ErrClosed — уже отвечено (first-answer-wins).
	ErrClosed = errors.New("answers: question already closed")
	// ErrStale — старый запрос: первый ответ включает подтверждение,
	// повтор в окне StaleConfirmWindow применяет решение.
	ErrStale = errors.New("answers: stale; confirm again")
	// ErrExpired — сессия/панель исчезли, запрос закрыт.
	ErrExpired = errors.New("answers: question expired")
	// ErrNoHandler — kind не зарегистрирован в resolver.
	ErrNoHandler = errors.New("answers: no handler for kind")
	// ErrBadRequest — malformed answer (нет ObjectID, пустой choice).
	ErrBadRequest = errors.New("answers: bad request")
)

// Result — итог резолва для адаптера: что применить в канале.
type Result struct {
	// Applied — решение применено (первый ответ победил).
	Applied bool
	// Status — статус объекта после резолва (pending/answered/…).
	Status string
	// Question — объект после резолва (для подписи карточки).
	Question Question
	// Label — человекочитаемый выбор (label опции), если известен.
	Label string
}
