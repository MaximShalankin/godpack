package interp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"github.com/MaximShalankin/godpack/internal/paths"
)

const (
	// LogRetentionDays — файлы статистики старше удаляются при старте listener'а
	//.
	LogRetentionDays = 90
	// PayloadMaxLen — усечение входа модели в записи.
	PayloadMaxLen = 120
	// PromptID — версия промпта, менять при каждой смене промпта.
	PromptID = "v5-agent-2026-08-21"
)

// StatRecord is one accumulated interpretation event.
// Written as one JSON line to ~/.godpack-logs/interp/YYYY-MM-DD.jsonl —
// the long-term store for analytics (quality comparisons, latency
// distributions).
type StatRecord struct {
	TS         time.Time `json:"ts"`
	Session    string    `json:"session"`
	Type       string    `json:"type"`
	Model      string    `json:"model"`
	PromptID   string    `json:"prompt_id"`
	InterpMs   int64     `json:"interp_ms"`
	QueueMs    int64     `json:"queue_ms"`
	DelayMs    int64     `json:"delay_ms"`
	NoteLen    int       `json:"note_len"`
	Dropped    bool      `json:"dropped"`
	DropReason string    `json:"drop_reason,omitempty"`
	Note       string    `json:"note,omitempty"`
	Payload    string    `json:"payload,omitempty"`
}

// LogDir returns the stats directory (~/.godpack-logs/interp).
// Home survives reboots, unlike /tmp where the debug log lives.
func LogDir() string {
	return paths.LogsJoin("interp")
}

// AppendStatTo appends one record to dir/YYYY-MM-DD.jsonl (creates dir).
func AppendStatTo(dir string, rec StatRecord, now time.Time) error {
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	data, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(dir, now.Format("2006-01-02")+".jsonl"),
		os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(append(data, '\n'))
	return err
}

// CleanupLogs removes stats files older than retentionDays (by file
// name, not mtime). Returns how many files were removed.
func CleanupLogs(dir string, retentionDays int, now time.Time) int {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	cutoff := now.AddDate(0, 0, -retentionDays).Format("2006-01-02")
	removed := 0
	for _, e := range entries {
		name := e.Name()
		if len(name) < 11 || name[10:] != ".jsonl" {
			continue
		}
		if name[:10] < cutoff {
			if os.Remove(filepath.Join(dir, name)) == nil {
				removed++
			}
		}
	}
	return removed
}
