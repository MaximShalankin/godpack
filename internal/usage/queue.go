package usage

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// QueueItem — задание воркеру: дочитать транскрипт после хода агента.
// Пишется hook-процессом, читается единственным воркером listener'а
// (; паттерн internal/interp).
type QueueItem struct {
	TS         int64  `json:"ts"`
	Session    string `json:"session,omitempty"`
	CWD        string `json:"cwd,omitempty"`
	Transcript string `json:"transcript"`
	Event      string `json:"event,omitempty"`
	DueAt      int64  `json:"due_at,omitempty"` // unix ms; Stop — отложенный скан
}

// QueuePath — файл очереди (~/.godpack-logs/usage/queue.jsonl).
func QueuePath() string {
	return filepath.Join(Dir(), "queue.jsonl")
}

// QueueBusyPath — файл, в который очередь переименовывается при drain.
func QueueBusyPath() string {
	return filepath.Join(Dir(), "queue.busy")
}

// Enqueue добавляет задание в очередь (append, 0600).
func Enqueue(item QueueItem) error {
	if item.TS == 0 {
		item.TS = time.Now().Unix()
	}
	return EnqueueTo(QueuePath(), item)
}

// EnqueueTo добавляет задание в указанный файл (для тестов).
func EnqueueTo(path string, item QueueItem) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.Marshal(item)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(append(data, '\n'))
	return err
}

// Drain атомарно забирает очередь (rename), чтобы append из хуков не
// гонялся с обработкой. Следующие append'ы создадут новый файл.
func Drain() []QueueItem {
	return DrainFrom(QueuePath(), QueueBusyPath())
}

// DrainFrom забирает очередь по указанному пути (для тестов).
func DrainFrom(path, busyPath string) []QueueItem {
	if err := os.Rename(path, busyPath); err != nil {
		return nil
	}
	defer os.Remove(busyPath)
	data, err := os.ReadFile(busyPath)
	if err != nil {
		return nil
	}
	var items []QueueItem
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var item QueueItem
		if json.Unmarshal([]byte(line), &item) == nil && item.Transcript != "" {
			items = append(items, item)
		}
	}
	return items
}
