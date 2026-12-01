package pins

// journal.go — durable replay событий пинов: append-only
// JSONL с ротацией по размеру; /api/pins/events читает хвост журнала.
// Журнал — только для входных событий (Emit), вызовы выходов не пишутся.

import (
	"bufio"
	"encoding/json"
	"os"
	"sync"
)

// journalMaxBytes — порог ротации по умолчанию (8 МиБ).
const journalMaxBytes = 8 << 20

// Journal — append-only журнал событий с ротацией path → path.1.
type Journal struct {
	path     string
	maxBytes int64

	mu   sync.Mutex
	size int64
}

// NewJournal открывает/создаёт журнал. maxBytes <= 0 — дефолт.
func NewJournal(path string, maxBytes int64) (*Journal, error) {
	if maxBytes <= 0 {
		maxBytes = journalMaxBytes
	}
	j := &Journal{path: path, maxBytes: maxBytes}
	if fi, err := os.Stat(path); err == nil {
		j.size = fi.Size()
	}
	return j, nil
}

// Append пишет событие одной строкой. Ошибки не влияют на доставку.
func (j *Journal) Append(ev Event) {
	data, err := json.Marshal(ev)
	if err != nil {
		return
	}
	data = append(data, '\n')
	j.mu.Lock()
	defer j.mu.Unlock()
	f, err := os.OpenFile(j.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	n, _ := f.Write(data)
	_ = f.Close()
	j.size += int64(n)
	if j.size > j.maxBytes {
		j.rotateLocked()
	}
}

// rotateLocked — старый журнал становится path.1 (предыдущий .1 теряется:
// это ring, а не архив), текущий начинается заново.
func (j *Journal) rotateLocked() {
	_ = os.Rename(j.path, j.path+".1")
	j.size = 0
}

// Replay возвращает хвост журнала: события pin ("" — все), после sinceID
// (сам sinceID не входит), не более limit (дефолт/макс — 200/500).
func (j *Journal) Replay(pin, sinceID string, limit int) []Event {
	if limit <= 0 {
		limit = 200
	}
	if limit > 500 {
		limit = 500
	}
	j.mu.Lock()
	defer j.mu.Unlock()

	var events []Event
	for _, p := range []string{j.path + ".1", j.path} {
		f, err := os.Open(p)
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
		for sc.Scan() {
			var ev Event
			if json.Unmarshal(sc.Bytes(), &ev) != nil {
				continue
			}
			if pin != "" && ev.Pin != pin {
				continue
			}
			events = append(events, ev)
		}
		_ = f.Close()
	}
	if sinceID != "" {
		for i, ev := range events {
			if ev.ID == sinceID {
				events = events[i+1:]
				break
			}
		}
	}
	if len(events) > limit {
		events = events[len(events)-limit:]
	}
	return events
}
