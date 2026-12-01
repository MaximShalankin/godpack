package interp

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"
)

// Enqueue appends an interpretation request to the queue file.
// Called from hook processes — must never block on the model.
func Enqueue(session string, chatID, threadID int64, typ, prompt, message string) error {
	return EnqueueTo(QueuePath, Item{
		TS:       time.Now().Unix(),
		Type:     typ,
		Session:  session,
		ChatID:   chatID,
		ThreadID: threadID,
		Prompt:   prompt,
		Message:  message,
	})
}

// EnqueueTo appends an item to the given queue file (one JSON line).
func EnqueueTo(path string, item Item) error {
	data, err := json.Marshal(item)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(append(data, '\n'))
	return err
}

// Drain atomically takes the queue file (rename) so hook appends never race
// with processing. New appends go to a fresh file, next cycle.
func Drain() []Item {
	return DrainFrom(QueuePath, QueueBusyPath)
}

// DrainFrom takes the queue at path for processing.
func DrainFrom(path, busyPath string) []Item {
	if err := os.Rename(path, busyPath); err != nil {
		return nil // no queue file yet
	}
	defer os.Remove(busyPath)
	data, err := os.ReadFile(busyPath)
	if err != nil {
		return nil
	}
	var items []Item
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var item Item
		if err := json.Unmarshal([]byte(line), &item); err == nil {
			items = append(items, item)
		}
	}
	return items
}

// Stats accumulates per-item delays for periodic summaries.
// delay_ms = время от enqueue (hook) до отправки сообщения воркером:
// именно на столько интерпретация задерживает сообщение относительно
// старого поведения (прямая отправка из hook'а).
type Stats struct {
	Items      int
	Notes      int
	Drops      int
	SumMs      int64
	MaxDelayMs int64
	ring       []int64 // последние задержки для процентилей
	ringIdx    int
}

const statsRing = 512

// Add records one processed item.
func (s *Stats) Add(delayMs int64, dropped, hasNote bool) {
	s.Items++
	s.SumMs += delayMs
	if delayMs > s.MaxDelayMs {
		s.MaxDelayMs = delayMs
	}
	if dropped {
		s.Drops++
	}
	if hasNote {
		s.Notes++
	}
	if len(s.ring) < statsRing {
		s.ring = append(s.ring, delayMs)
	} else {
		s.ring[s.ringIdx%statsRing] = delayMs
	}
	s.ringIdx++
}

// Snapshot returns a one-line summary: count, avg/p50/p90/max delay,
// notes vs drops. Percentiles are computed over the last statsRing items.
func (s *Stats) Snapshot() string {
	if s.Items == 0 {
		return "no items yet"
	}
	vals := append([]int64(nil), s.ring...)
	sort.Slice(vals, func(i, j int) bool { return vals[i] < vals[j] })
	p50 := vals[(len(vals)-1)/2]
	p90 := vals[(len(vals)-1)*9/10]
	avg := s.SumMs / int64(s.Items)
	return fmt.Sprintf("items=%d avg_delay=%dms p50=%dms p90=%dms max=%dms notes=%d drops=%d",
		s.Items, avg, p50, p90, s.MaxDelayMs, s.Notes, s.Drops)
}
