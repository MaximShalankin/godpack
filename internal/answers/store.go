package answers

// store.go — стор вопросов канала решений.
//
// Один объект-вопрос на кнопку: <dir>/<id>.json (0600), id — opaque
// 14 байт hex (a_<12 hex>), БЕЗ имени сессии. Стор переживает рестарт
// listener'а: карточка, отправленная до рестарта, отвечает и после.
//
// Семантика first-answer-wins перенесена с permissions.PendingStore
//: per-question lock-файл, повторный ответ — ErrClosed;
// запрос старше StaleAfter требует повторного подтверждения в окне
// StaleConfirmWindow (ErrStale → ConfirmAt → применение).
//
// Стор хранит объекты kind=ask (вопросы AskUserQuestion); permission
// живёт в собственном permissions.PendingStore (эталон, не дублируем),
// gate/park/schedule — legacy-кнопки без объекта (passthrough).

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"
)

// Статусы жизненного цикла вопроса (совпадают с permissions —
// веб/инспектор читают одинаково).
const (
	StatusPending   = "pending"
	StatusAnswered  = "answered"
	StatusExpired   = "expired"
	StatusCancelled = "cancelled"
)

// StaleAfter / StaleConfirmWindow — те же константы, что у
// permissions: час + 5 минут.
const (
	StaleAfter         = time.Hour
	StaleConfirmWindow = 5 * time.Minute
)

// AskPayload — kind=ask: всё, что нужно адаптеру для рендера карточки
// и handler'у для записи ответа.
type AskPayload struct {
	Index        int      `json:"index"`        // индекс вопроса в диалоге
	Total        int      `json:"total"`        // всего вопросов
	MultiSelect  bool     `json:"multi_select"` // чекбоксы + Submit
	Header       string   `json:"header,omitempty"`
	Question     string   `json:"question,omitempty"`
	Labels       []string `json:"labels,omitempty"`       // подписи опций
	Descriptions []string `json:"descriptions,omitempty"` // описания опций
	// Selected — отмеченные опции MultiSelect (toggle пишет сюда;
	// заменяет telegram.MultiSelectState).
	Selected []int `json:"selected,omitempty"`
}

// Label — подпись выбора (опция по индексу), "" если вне диапазона.
func (p AskPayload) Label(choice string) string {
	var idx int
	if _, err := fmt.Sscanf(choice, "%d", &idx); err != nil {
		return ""
	}
	if idx < 0 || idx >= len(p.Labels) {
		return ""
	}
	return p.Labels[idx]
}

// Question — один объект-вопрос канала решений.
type Question struct {
	ID         string     `json:"id"`
	Kind       Kind       `json:"kind"`
	Session    string     `json:"session"`
	Cwd        string     `json:"cwd,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	Status     string     `json:"status"`
	Choice     string     `json:"choice,omitempty"`
	AnsweredBy string     `json:"answered_by,omitempty"` // transport ответа
	Actor      string     `json:"actor,omitempty"`
	AnsweredAt *time.Time `json:"answered_at,omitempty"`
	// MessageRef — карточка вопроса в канале (tg:<chat>:<msg>):
	// текстовый fallback и cross-channel close ищут по нему.
	MessageRef string `json:"message_ref,omitempty"`
	// ConfirmAt — время первого ответа по stale-запросу.
	ConfirmAt *time.Time `json:"confirm_at,omitempty"`
	// Payload — kind-специфика (AskPayload для ask).
	Payload json.RawMessage `json:"payload,omitempty"`
}

// Ask — раскодированный AskPayload (пустой для чужих kind).
func (q Question) Ask() AskPayload {
	var p AskPayload
	if q.Kind == KindAsk && len(q.Payload) > 0 {
		_ = json.Unmarshal(q.Payload, &p)
	}
	return p
}

// Stale — запрос старше StaleAfter (ответ требует подтверждения).
func (q Question) Stale() bool {
	return time.Since(q.CreatedAt) > StaleAfter
}

// Store — каталог вопросов (<godpack-home>/answers).
type Store struct {
	Dir string
}

// NewStore — стор в dir.
func NewStore(dir string) *Store { return &Store{Dir: dir} }

// CreateAsk фиксирует новый ask-вопрос (status=pending, fresh id).
func (s *Store) CreateAsk(session, cwd string, p AskPayload) (Question, error) {
	if session == "" {
		return Question{}, fmt.Errorf("answers: session обязательна")
	}
	id, err := newID()
	if err != nil {
		return Question{}, err
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return Question{}, err
	}
	q := Question{
		ID: id, Kind: KindAsk, Session: session, Cwd: cwd,
		CreatedAt: time.Now().UTC(), Status: StatusPending, Payload: raw,
	}
	if err := s.save(q); err != nil {
		return Question{}, err
	}
	return q, nil
}

// Get — вопрос по id.
func (s *Store) Get(id string) (Question, error) {
	if id == "" {
		return Question{}, ErrBadRequest
	}
	raw, err := os.ReadFile(s.path(id))
	if err != nil {
		if os.IsNotExist(err) {
			return Question{}, ErrNotFound
		}
		return Question{}, err
	}
	var q Question
	if err := json.Unmarshal(raw, &q); err != nil {
		return Question{}, err
	}
	if q.ID == "" || q.Session == "" {
		return Question{}, fmt.Errorf("answers: битый вопрос %s", id)
	}
	return q, nil
}

// SetMessageRef — адресует карточку вопроса (после отправки в канале).
func (s *Store) SetMessageRef(id, ref string) (Question, error) {
	var out Question
	err := s.withLock(id, func() error {
		q, err := s.Get(id)
		if err != nil {
			return err
		}
		q.MessageRef = ref
		if err := s.save(q); err != nil {
			return err
		}
		out = q
		return nil
	})
	return out, err
}

// FindByMessageRef — открытый вопрос по ссылке на карточку
// (текстовый fallback каналов без кнопок).
func (s *Store) FindByMessageRef(ref string) (Question, bool) {
	if ref == "" {
		return Question{}, false
	}
	for _, q := range s.list() {
		if q.MessageRef == ref && q.Status == StatusPending {
			return q, true
		}
	}
	return Question{}, false
}

// OpenAskByIndex — открытый ask-вопрос сессии по индексу (web-ответы
// адресуются сессией+индексом, а не id карточки).
func (s *Store) OpenAskByIndex(session string, index int) (Question, bool) {
	for _, q := range s.list() {
		if q.Kind != KindAsk || q.Session != session || q.Status != StatusPending {
			continue
		}
		if q.Ask().Index == index {
			return q, true
		}
	}
	return Question{}, false
}

// ToggleOption — переключить опцию MultiSelect (state в Payload.Selected,
// заменяет telegram.MultiSelectState). choice "-1" (Submit) не трогает.
func (s *Store) ToggleOption(id string, optIdx int) (Question, error) {
	var out Question
	err := s.withLock(id, func() error {
		q, err := s.Get(id)
		if err != nil {
			return err
		}
		if q.Status != StatusPending {
			out = q
			return ErrClosed
		}
		p := q.Ask()
		p.Selected = toggleInt(p.Selected, optIdx)
		raw, err := json.Marshal(p)
		if err != nil {
			return err
		}
		q.Payload = raw
		if err := s.save(q); err != nil {
			return err
		}
		out = q
		return nil
	})
	return out, err
}

// Answer — применить ответ с first-answer-wins и stale-подтверждением.
// fn вызывается ТОЛЬКО когда решение применяется (status → answered):
// эффекты записи ответа (файлы qN, клавиши в панель) делает handler
// внутри fn; если fn вернул ошибку, статус откатывается в pending.
func (s *Store) Answer(id string, a Answer, fn func(q Question) error) (Question, error) {
	var out Question
	err := s.withLock(id, func() error {
		q, err := s.Get(id)
		if err != nil {
			return err
		}
		if q.Status != StatusPending {
			out = q
			return ErrClosed
		}
		now := time.Now().UTC()
		if q.Stale() {
			if q.ConfirmAt == nil || now.Sub(*q.ConfirmAt) > StaleConfirmWindow {
				q.ConfirmAt = &now
				if err := s.save(q); err != nil {
					return err
				}
				out = q
				return ErrStale
			}
		}
		prev := q
		q.Status = StatusAnswered
		q.Choice = a.Choice
		q.AnsweredBy = a.Transport
		q.Actor = a.Actor
		q.AnsweredAt = &now
		if err := s.save(q); err != nil {
			return err
		}
		if fn != nil {
			if err := fn(q); err != nil {
				// эффект не применился — вопрос остаётся открытым,
				// повторный ответ возможен.
				_ = s.save(prev)
				out = prev
				return err
			}
		}
		out = q
		return nil
	})
	return out, err
}

// Close — закрыть вопрос без ответа (cancelled/expired); повторное
// закрытие — no-op, ответ на закрытый — ErrClosed.
func (s *Store) Close(id, status string) (Question, error) {
	if status != StatusExpired && status != StatusCancelled {
		return Question{}, fmt.Errorf("answers: close-статус %q", status)
	}
	var out Question
	err := s.withLock(id, func() error {
		q, err := s.Get(id)
		if err != nil {
			return err
		}
		if q.Status != StatusPending {
			out = q
			return nil
		}
		q.Status = status
		if err := s.save(q); err != nil {
			return err
		}
		out = q
		return nil
	})
	return out, err
}

// CloseSession — закрыть все открытые вопросы сессии (AskUser-диалог
// завершён: done-marker/discard).
func (s *Store) CloseSession(session, status string) int {
	closed := 0
	for _, q := range s.list() {
		if q.Session != session || q.Status != StatusPending {
			continue
		}
		if _, err := s.Close(q.ID, status); err == nil {
			closed++
		}
	}
	return closed
}

// list — все вопросы (свежие первыми); пустой каталог — не ошибка.
func (s *Store) list() []Question {
	files, err := os.ReadDir(s.Dir)
	if err != nil {
		return nil
	}
	var out []Question
	for _, f := range files {
		if f.IsDir() || filepath.Ext(f.Name()) != ".json" {
			continue
		}
		if q, err := s.Get(trimExt(f.Name())); err == nil {
			out = append(out, q)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out
}

func (s *Store) path(id string) string { return filepath.Join(s.Dir, id+".json") }

func (s *Store) save(q Question) error {
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(q, "", "  ")
	if err != nil {
		return err
	}
	p := s.path(q.ID)
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, append(raw, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

// withLock — first-answer-wins: per-question lock-файл (паттерн
// permissions.PendingStore).
func (s *Store) withLock(id string, fn func() error) error {
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return err
	}
	lock := filepath.Join(s.Dir, "."+id+".lock")
	deadline := time.Now().Add(2 * time.Second)
	for {
		f, err := os.OpenFile(lock, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			_ = f.Close()
			defer os.Remove(lock)
			return fn()
		}
		if !os.IsExist(err) {
			return err
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("answers: не удалось взять lock %s", id)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func toggleInt(selected []int, idx int) []int {
	for i, v := range selected {
		if v == idx {
			return append(selected[:i], selected[i+1:]...)
		}
	}
	out := append(append([]int{}, selected...), idx)
	sort.Ints(out)
	return out
}

func trimExt(name string) string { return name[:len(name)-len(".json")] }

func newID() (string, error) {
	b := make([]byte, 7) // 14 hex-символов
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return "a_" + hex.EncodeToString(b), nil
}

// IsNotFound — ErrNotFound или os-ошибка «нет файла».
func IsNotFound(err error) bool {
	return errors.Is(err, ErrNotFound) || os.IsNotExist(err)
}
