// Package tgoutbox — персистентная очередь исходящих Telegram-сообщений
// (фаза 1). Хуки/CLI кладут сообщение в очередь и сразу
// возвращаются; listener-воркер отправляет его с retry, не блокируя
// процесс-постановщик.
//
// Файлы: <dir>/queue/<id>.json — ожидающие; <dir>/failed/ — исчерпавшие
// попытки; <dir>/done/<sha256> — маркеры dedup. Enqueue атомарен
// (tmp + rename), поэтому рестарт/краш не теряет записи.
package tgoutbox

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/MaximShalankin/godpack/internal/paths"
)

// maxAttempts — сколько тиков воркера пытаться отправить запись, прежде
// чем убрать её в failed/ (иначе «плохая» запись блокирует очередь).
const maxAttempts = 5

// Entry — одно исходящее сообщение.
type Entry struct {
	ID        string    `json:"id"`
	ChatID    int64     `json:"chat_id"`
	ThreadID  int64     `json:"thread_id,omitempty"`
	Text      string    `json:"text"`
	DedupKey  string    `json:"dedup_key,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	Attempts  int       `json:"attempts,omitempty"`
	LastError string    `json:"last_error,omitempty"`
}

// Store — очередь в каталоге Dir.
type Store struct {
	Dir string
}

// DefaultDir — ~/.godpack-outbox (уважает GODPACK_HOME через paths).
// До `godpack migrate` читаем незавершённую legacy-очередь, чтобы не
// потерять уже поставленные сообщения.
func DefaultDir() string {
	dir := filepath.Join(paths.Home(), ".godpack-outbox")
	if _, err := os.Stat(dir); os.IsNotExist(err) {
		legacy := filepath.Join(paths.Home(), ".tgtmux-outbox")
		if _, lerr := os.Stat(legacy); lerr == nil {
			return legacy
		}
	}
	return dir
}

var idCounter uint64

func newID(t time.Time) string {
	n := atomic.AddUint64(&idCounter, 1)
	return fmt.Sprintf("%019d-%06d-%06d", t.UnixNano(), os.Getpid()%1000000, n%1000000)
}

func (s Store) queueDir() string  { return filepath.Join(s.Dir, "queue") }
func (s Store) failedDir() string { return filepath.Join(s.Dir, "failed") }
func (s Store) doneDir() string   { return filepath.Join(s.Dir, "done") }

func (s Store) queuePath(id string) string {
	return filepath.Join(s.queueDir(), id+".json")
}

// Enqueue атомарно кладёт сообщение в очередь.
func (s Store) Enqueue(e Entry) (string, error) {
	if strings.TrimSpace(e.Text) == "" {
		return "", fmt.Errorf("tgoutbox: empty text")
	}
	if e.CreatedAt.IsZero() {
		e.CreatedAt = time.Now()
	}
	if e.ID == "" {
		e.ID = newID(e.CreatedAt)
	}
	if err := os.MkdirAll(s.queueDir(), 0o700); err != nil {
		return "", err
	}
	if err := writeJSONAtomic(s.queuePath(e.ID), e); err != nil {
		return "", err
	}
	return e.ID, nil
}

// List возвращает ожидающие записи в порядке постановки.
func (s Store) List() ([]Entry, error) {
	dirs, err := os.ReadDir(s.queueDir())
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []Entry
	for _, de := range dirs {
		name := de.Name()
		if de.IsDir() || strings.HasPrefix(name, ".") || !strings.HasSuffix(name, ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(s.queueDir(), name))
		if err != nil {
			continue
		}
		var e Entry
		if json.Unmarshal(data, &e) != nil {
			continue
		}
		if e.ID == "" {
			e.ID = strings.TrimSuffix(name, ".json")
		}
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// Failed возвращает записи, исчерпавшие попытки отправки (failed/), вместе
// с LastError — пользовательский статус «что не ушло и почему»
// (; раньше это было видно только в debug-логе).
func (s Store) Failed() ([]Entry, error) {
	dirs, err := os.ReadDir(s.failedDir())
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []Entry
	for _, de := range dirs {
		name := de.Name()
		if de.IsDir() || strings.HasPrefix(name, ".") || !strings.HasSuffix(name, ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(s.failedDir(), name))
		if err != nil {
			continue
		}
		var e Entry
		if json.Unmarshal(data, &e) != nil {
			continue
		}
		if e.ID == "" {
			e.ID = strings.TrimSuffix(name, ".json")
		}
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// Remove удаляет запись из очереди.
func (s Store) Remove(id string) error {
	return os.Remove(s.queuePath(id))
}

// Update перезаписывает запись (attempts/last_error) атомарно.
func (s Store) Update(e Entry) error {
	if err := os.MkdirAll(s.queueDir(), 0o700); err != nil {
		return err
	}
	return writeJSONAtomic(s.queuePath(e.ID), e)
}

// MoveToFailed убирает запись из очереди в failed/.
func (s Store) MoveToFailed(e Entry) error {
	if err := os.MkdirAll(s.failedDir(), 0o700); err != nil {
		return err
	}
	if err := writeJSONAtomic(filepath.Join(s.failedDir(), e.ID+".json"), e); err != nil {
		return err
	}
	return os.Remove(s.queuePath(e.ID))
}

func (s Store) donePath(key string) string {
	sum := sha256.Sum256([]byte(key))
	return filepath.Join(s.doneDir(), hex.EncodeToString(sum[:])+".done")
}

// HasDone — сообщение с таким DedupKey уже доставлено.
func (s Store) HasDone(key string) bool {
	if key == "" {
		return false
	}
	_, err := os.Stat(s.donePath(key))
	return err == nil
}

// MarkDone ставит маркер dedup.
func (s Store) MarkDone(key string) error {
	if key == "" {
		return nil
	}
	if err := os.MkdirAll(s.doneDir(), 0o700); err != nil {
		return err
	}
	return os.WriteFile(s.donePath(key), []byte(time.Now().UTC().Format(time.RFC3339Nano)), 0o600)
}

// RunOnce обрабатывает текущую очередь: отправляет записи по порядку,
// останавливается на первой ошибке (чтобы не обгонять сообщения того же
// чата), после maxAttempts переносит «плохую» запись в failed/.
// Возвращает число обработанных записей.
func (s Store) RunOnce(send func(Entry) error) (int, error) {
	entries, err := s.List()
	if err != nil {
		return 0, err
	}
	processed := 0
	for _, e := range entries {
		if e.DedupKey != "" && s.HasDone(e.DedupKey) {
			_ = s.Remove(e.ID)
			processed++
			continue
		}
		if err := send(e); err != nil {
			e.Attempts++
			e.LastError = err.Error()
			if e.Attempts >= maxAttempts {
				_ = s.MoveToFailed(e)
			} else {
				_ = s.Update(e)
			}
			processed++
			break
		}
		_ = s.Remove(e.ID)
		if e.DedupKey != "" {
			_ = s.MarkDone(e.DedupKey)
		}
		processed++
	}
	return processed, nil
}

func writeJSONAtomic(path string, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		os.Remove(tmpName)
		return err
	}
	return nil
}
