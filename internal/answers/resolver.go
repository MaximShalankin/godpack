package answers

// resolver.go — единый resolver решений: все каналы
// (TG-колбэки, web POST, текстовые fallback'и) сходятся сюда.
//
// Два режима:
//
// - Resolve — ответ по объекту вопроса этого стора (kind=ask):
// first-answer-wins + stale-подтверждение в сторе, затем эффект
// handler'а (запись ответа в сессию);
// - ResolvePassthrough — legacy-кнопки без объекта (permission со
// своим permissions.PendingStore, gate/park/schedule с родными id):
// стор-семантику даёт сам handler, resolver — единая точка входа и
// аудит.
//
// Handler — эффект решения; ошибки handler'а = ошибки резолва (для ask
// стор откатывает статус, вопрос остаётся открытым).

// Handler применяет решение kind'а. Для ask-режима q — вопрос из стора;
// для passthrough q пустой (кроме Kind/ID).
type Handler func(a Answer, q Question) error

// Resolver — реестр handler'ов по kind.
type Resolver struct {
	store    *Store
	handlers map[Kind]Handler
}

// NewResolver — resolver на сторе store.
func NewResolver(store *Store) *Resolver {
	return &Resolver{store: store, handlers: map[Kind]Handler{}}
}

// Store — стор resolver'а.
func (r *Resolver) Store() *Store { return r.store }

// Register — handler для kind (перегистрация заменяет).
func (r *Resolver) Register(k Kind, h Handler) { r.handlers[k] = h }

// Resolve — ответ по объекту-вопросу стора (kind=ask).
//
// Возвращает Result: Applied=true, когда решение применено; ошибки —
// сентинельные (ErrNotFound/ErrClosed/ErrStale/ErrExpired) или ошибка
// handler'а.
func (r *Resolver) Resolve(a Answer) (Result, error) {
	if a.ObjectID == "" {
		return Result{}, ErrBadRequest
	}
	q, err := r.store.Get(a.ObjectID)
	if err != nil {
		return Result{}, err
	}
	h := r.handlers[q.Kind]
	if h == nil {
		return Result{}, ErrNoHandler
	}
	label := q.Ask().Label(a.Choice)
	// Источник в payload-агностичной форме: для ask эффект handler'а —
	// запись ответа (файл qN / out.session.answer).
	q2, err := r.store.Answer(a.ObjectID, a, func(cur Question) error {
		return h(a, cur)
	})
	if err != nil {
		return Result{Status: q2.Status, Question: q2, Label: label}, err
	}
	return Result{Applied: true, Status: q2.Status, Question: q2, Label: label}, nil
}

// ResolvePassthrough — решение legacy-кнопки без объекта в сторе
// (permission/gate/park/schedule): handler сам владеет семантикой
// (у permission — собственный first-answer-wins стор). Единая точка
// входа: канал не знает про kind-специфику.
func (r *Resolver) ResolvePassthrough(a Answer) (Result, error) {
	if a.ObjectID == "" {
		return Result{}, ErrBadRequest
	}
	h := r.handlers[a.Kind]
	if h == nil {
		return Result{}, ErrNoHandler
	}
	if err := h(a, Question{ID: a.ObjectID, Kind: a.Kind}); err != nil {
		return Result{}, err
	}
	return Result{Applied: true}, nil
}
