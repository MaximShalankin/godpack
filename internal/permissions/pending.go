package permissions

// pending.go — постоянный store ожидающих разрешений.
//
// Файл на запрос: <dir>/<sid>/<id>.json (0600), sid — безопасное имя
// сессии (eventlog.SID). Store переживает рестарт listener'а: карточка в
// Telegram/web остаётся рабочей, панель продолжает ждать диалог.
//
// Первый ответ побеждает: MarkAnswered берёт per-request lock-файл, так
// что гонка Telegram/web/pane не перезаписывает решение.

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

	"github.com/MaximShalankin/godpack/internal/eventlog"
)

// Статусы жизненного цикла карточки.
const (
	PendingPending   = "pending"
	PendingAnswered  = "answered"
	PendingExpired   = "expired"
	PendingCancelled = "cancelled"
)

var (
	// ErrPendingNotFound — запрос не найден (истёк/удалён).
	ErrPendingNotFound = errors.New("permissions: pending not found")
	// ErrPendingClosed — запрос уже закрыт (ответ или expire).
	ErrPendingClosed = errors.New("permissions: pending already closed")
	// ErrPendingStale — ответ по старому запросу требует подтверждения.
	ErrPendingStale = errors.New("permissions: pending is stale; confirm again")
	// ErrPendingExpired — панель/сессия исчезла, запрос закрыт.
	ErrPendingExpired = errors.New("permissions: pending expired")
)

// Pending — один запрос разрешения.
type Pending struct {
	ID         string     `json:"id"`
	Session    string     `json:"session"`
	Project    string     `json:"project,omitempty"`
	Cwd        string     `json:"cwd,omitempty"`
	Tool       string     `json:"tool"`
	Summary    string     `json:"summary,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	Status     string     `json:"status"`
	Decision   string     `json:"decision,omitempty"`    // allow|deny
	AnsweredBy string     `json:"answered_by,omitempty"` // telegram|web|pane
	AnsweredAt *time.Time `json:"answered_at,omitempty"`
	MessageID  int64      `json:"message_id,omitempty"`
	TopicID    int64      `json:"topic_id,omitempty"`
	// ConfirmAt — время первого ответа по stale-запросу; второй ответ в
	// течение StaleConfirmWindow применяет решение.
	ConfirmAt *time.Time `json:"confirm_at,omitempty"`
	// RemindedAt — время мягкого напоминания.
	RemindedAt *time.Time `json:"reminded_at,omitempty"`
}

// StaleAfter — возраст запроса, после которого ответ требует повторного
// подтверждения.
const StaleAfter = time.Hour

// StaleConfirmWindow — сколько действует подтверждение stale-ответа.
const StaleConfirmWindow = 5 * time.Minute

// PendingStore — каталог ожидающих запросов (~/.godpack/permissions/pending).
type PendingStore struct {
	Dir string
}

// NewPendingStore создаёт store в dir.
func NewPendingStore(dir string) *PendingStore {
	return &PendingStore{Dir: dir}
}

// Create фиксирует новый pending-запрос (status=pending).
func (s *PendingStore) Create(p Pending) (Pending, error) {
	if p.Session == "" || p.Tool == "" {
		return Pending{}, fmt.Errorf("permissions: session и tool обязательны")
	}
	if p.ID == "" {
		id, err := newPendingID()
		if err != nil {
			return Pending{}, err
		}
		p.ID = id
	}
	if p.Status == "" {
		p.Status = PendingPending
	}
	if p.CreatedAt.IsZero() {
		p.CreatedAt = time.Now().UTC()
	}
	if err := s.Update(p); err != nil {
		return Pending{}, err
	}
	return p, nil
}

// Get ищет запрос по id (перебор каталогов сессий — запросов единицы).
func (s *PendingStore) Get(id string) (Pending, error) {
	sessions, err := os.ReadDir(s.Dir)
	if err != nil {
		if os.IsNotExist(err) {
			return Pending{}, ErrPendingNotFound
		}
		return Pending{}, err
	}
	for _, dir := range sessions {
		if !dir.IsDir() {
			continue
		}
		p, err := s.load(filepath.Join(s.Dir, dir.Name(), id+".json"))
		if err == nil {
			return p, nil
		}
		if !os.IsNotExist(err) {
			continue
		}
	}
	return Pending{}, ErrPendingNotFound
}

// ListAll — все запросы (свежие первыми).
func (s *PendingStore) ListAll() ([]Pending, error) {
	sessions, err := os.ReadDir(s.Dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []Pending
	for _, dir := range sessions {
		if !dir.IsDir() {
			continue
		}
		files, err := os.ReadDir(filepath.Join(s.Dir, dir.Name()))
		if err != nil {
			continue
		}
		for _, f := range files {
			if f.IsDir() || filepath.Ext(f.Name()) != ".json" {
				continue
			}
			if p, err := s.load(filepath.Join(s.Dir, dir.Name(), f.Name())); err == nil {
				out = append(out, p)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out, nil
}

// ListSession — запросы одной сессии.
func (s *PendingStore) ListSession(session string) ([]Pending, error) {
	all, err := s.ListAll()
	if err != nil {
		return nil, err
	}
	var out []Pending
	for _, p := range all {
		if p.Session == session {
			out = append(out, p)
		}
	}
	return out, nil
}

// MarkAnswered применяет первый ответ; повторный — ErrPendingClosed.
// Для запроса старше StaleAfter первый ответ лишь включает ConfirmAt и
// возвращает ErrPendingStale; второй ответ в окне применяет решение.
func (s *PendingStore) MarkAnswered(id, decision, by string) (Pending, error) {
	if decision != "allow" && decision != "deny" {
		return Pending{}, fmt.Errorf("permissions: decision %q (ожидается allow|deny)", decision)
	}
	var out Pending
	err := s.withLock(id, func() error {
		p, err := s.Get(id)
		if err != nil {
			return err
		}
		if p.Status != PendingPending {
			out = p
			return ErrPendingClosed
		}
		now := time.Now().UTC()
		if now.Sub(p.CreatedAt) > StaleAfter {
			if p.ConfirmAt == nil || now.Sub(*p.ConfirmAt) > StaleConfirmWindow {
				p.ConfirmAt = &now
				if err := s.Update(p); err != nil {
					return err
				}
				out = p
				return ErrPendingStale
			}
		}
		p.Status = PendingAnswered
		p.Decision = decision
		p.AnsweredBy = by
		p.AnsweredAt = &now
		if err := s.Update(p); err != nil {
			return err
		}
		out = p
		return nil
	})
	return out, err
}

// MarkAnsweredByPane закрывает запрос как отвеченный прямо в панели;
// решение неизвестно (decision пуст), by=pane.
func (s *PendingStore) MarkAnsweredByPane(id string) (Pending, error) {
	var out Pending
	err := s.withLock(id, func() error {
		p, err := s.Get(id)
		if err != nil {
			return err
		}
		if p.Status != PendingPending {
			out = p
			return ErrPendingClosed
		}
		now := time.Now().UTC()
		p.Status = PendingAnswered
		p.AnsweredBy = "pane"
		p.AnsweredAt = &now
		if err := s.Update(p); err != nil {
			return err
		}
		out = p
		return nil
	})
	return out, err
}

// MarkReminded фиксирует отправку мягкого напоминания.
func (s *PendingStore) MarkReminded(id string) (Pending, error) {
	var out Pending
	err := s.withLock(id, func() error {
		p, err := s.Get(id)
		if err != nil {
			return err
		}
		if p.Status != PendingPending {
			out = p
			return ErrPendingClosed
		}
		now := time.Now().UTC()
		p.RemindedAt = &now
		if err := s.Update(p); err != nil {
			return err
		}
		out = p
		return nil
	})
	return out, err
}

// MarkExpired закрывает запрос без ответа.
func (s *PendingStore) MarkExpired(id string) (Pending, error) {
	var out Pending
	err := s.withLock(id, func() error {
		p, err := s.Get(id)
		if err != nil {
			return err
		}
		if p.Status != PendingPending {
			out = p
			return ErrPendingClosed
		}
		p.Status = PendingExpired
		if err := s.Update(p); err != nil {
			return err
		}
		out = p
		return nil
	})
	return out, err
}

// Update атомарно перезаписывает запрос.
func (s *PendingStore) Update(p Pending) error {
	if p.Session == "" || p.ID == "" {
		return fmt.Errorf("permissions: session и id обязательны")
	}
	dir := filepath.Join(s.Dir, eventlog.SID(p.Session))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	path := filepath.Join(dir, p.ID+".json")
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(raw, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func (s *PendingStore) load(path string) (Pending, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return Pending{}, err
	}
	var p Pending
	if err := json.Unmarshal(raw, &p); err != nil {
		return Pending{}, err
	}
	if p.ID == "" || p.Session == "" {
		return Pending{}, fmt.Errorf("permissions: битый pending %s", path)
	}
	return p, nil
}

// withLock — первый ответ побеждает: per-request lock-файл с ожиданием.
func (s *PendingStore) withLock(id string, fn func() error) error {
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
			return fmt.Errorf("permissions: не удалось взять lock %s", id)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func newPendingID() (string, error) {
	b := make([]byte, 6)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return "p_" + hex.EncodeToString(b), nil
}
