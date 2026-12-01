package eventlog

// subscribe.go — контракт чтения-подписки поверх журнала.
//
// Query — единая каноническая точка чтения с фильтрами (сессия/типы/
// источники/курсор); ReadTail/ReadAfter/ReadBefore остаются сырыми
// обёртками. Subscribe — polling-курсор для непрерывных потребителей
// (web-tail сегодня, аддоны завтра): у аддонов тот же канал,
// что и у ядра.
//
// Семантика курсора: seq монотонный per-session; фильтры Types/Sources
// применяются ВНУТРИ прочитанного окна, а курсор (LastSeq) всегда
// двигается по СЫРОМУ потоку — отфильтрованные события не теряются
// (их заберёт потребитель с другим фильтром или без).

import "errors"

// Filter — фильтр запроса/подписки.
type Filter struct {
	Session string // обязательно
	// Types — пусто = все типы.
	Types []Type
	// Sources — пусто = все источники.
	Sources []Source
	// AfterSeq — курсор: события строго после seq; <=0 — хвост журнала.
	AfterSeq int64
	// BeforeSeq — события строго до seq (подгрузка истории назад);
	// взаимоисключающе с AfterSeq.
	BeforeSeq int64
	// Limit — <=0 → дефолт.
	Limit int
}

// match — предикат фильтра по типу/источнику (пустые списки = всё).
func (f Filter) match(ev Event) bool {
	if len(f.Types) > 0 {
		ok := false
		for _, t := range f.Types {
			if ev.Type == t {
				ok = true
				break
			}
		}
		if !ok {
			return false
		}
	}
	if len(f.Sources) > 0 {
		ok := false
		for _, s := range f.Sources {
			if ev.Source == s {
				ok = true
				break
			}
		}
		if !ok {
			return false
		}
	}
	return true
}

// filterEvents — применить match, не трогая LastSeq (он сырой).
func (f Filter) filterEvents(events []Event) []Event {
	if len(f.Types) == 0 && len(f.Sources) == 0 {
		return events
	}
	out := make([]Event, 0, len(events))
	for _, ev := range events {
		if f.match(ev) {
			out = append(out, ev)
		}
	}
	return out
}

// Query — каноническое чтение с фильтрами. LastSeq/Gap/More относятся к
// СЫРОМУ потоку (безопасны как курсор), Events — отфильтрованы.
// AfterSeq и BeforeSeq взаимоисключающи.
func (l *Log) Query(f Filter) (ReadResult, error) {
	var res ReadResult
	var err error
	switch {
	case f.AfterSeq > 0 && f.BeforeSeq > 0:
		return res, errors.New("eventlog: AfterSeq и BeforeSeq взаимоисключающи")
	case f.BeforeSeq > 0:
		res, err = l.ReadBefore(f.Session, f.BeforeSeq, f.Limit)
	default:
		// AfterSeq <= 0 — хвост (семантика ReadAfter).
		res, err = l.ReadAfter(f.Session, f.AfterSeq, f.Limit)
	}
	if err != nil {
		return res, err
	}
	res.Events = f.filterEvents(res.Events)
	return res, nil
}

// Subscription — polling-подписка: Poll отдаёт новые события после курсора
// и двигает курсор по сырому потоку. Не потокобезопасна — один Poll за раз.
type Subscription struct {
	l      *Log
	f      Filter
	cursor int64
}

// Subscribe открывает подписку. Начальный курсор — f.AfterSeq (0 = «с
// текущего конца»: первый Poll вернёт хвост и запомнит конец).
func (l *Log) Subscribe(f Filter) *Subscription {
	return &Subscription{l: l, f: f, cursor: f.AfterSeq}
}

// Cursor — текущая позиция подписки (сырой seq).
func (s *Subscription) Cursor() int64 { return s.cursor }

// Poll читает новые события после курсора (отфильтрованные) и двигает
// курсор. Пустой результат — просто «нет новых».
func (s *Subscription) Poll() (ReadResult, error) {
	f := s.f
	f.AfterSeq = s.cursor
	f.BeforeSeq = 0
	res, err := s.l.Query(f)
	if err != nil {
		return res, err
	}
	// Курсор — по сырому потоку: LastSeq из Query уже сырой.
	if res.LastSeq > s.cursor {
		s.cursor = res.LastSeq
	}
	return res, nil
}
