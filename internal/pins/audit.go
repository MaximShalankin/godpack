package pins

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// AuditRecord — одна строка журнала вызовов. Тексты и
// raw сюда не пишем: только метаданные.
type AuditRecord struct {
	TS        time.Time `json:"ts"`
	Kind      string    `json:"kind"` // emit|call
	Pin       string    `json:"pin"`
	V         int       `json:"v"`
	Caller    string    `json:"caller,omitempty"`
	Session   string    `json:"session,omitempty"`
	Project   string    `json:"project,omitempty"`
	OK        bool      `json:"ok"`
	LatencyMS int64     `json:"latency_ms,omitempty"`
	ErrorCode string    `json:"error_code,omitempty"`
	EventID   string    `json:"event_id,omitempty"`
	CallID    string    `json:"call_id,omitempty"`
}

const auditMaxBytes = 20 << 20 // 20 MiB, как у event log

// Audit — append-only JSONL с ротацией в .1.
// nil-приёмник допустим: аудит выключен (тесты).
type Audit struct {
	mu   sync.Mutex
	path string
	now  func() time.Time
}

// NewAudit создаёт писатель. Ошибка — только если каталог не создать;
// файл создаётся при первой записи (0600).
func NewAudit(path string) (*Audit, error) {
	if path == "" {
		return nil, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	return &Audit{path: path, now: time.Now}, nil
}

// Write дописывает запись; ошибки не роняют шину.
func (a *Audit) Write(rec AuditRecord) {
	if a == nil || a.path == "" {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if rec.TS.IsZero() {
		rec.TS = a.now()
	}
	line, err := json.Marshal(rec)
	if err != nil {
		return
	}
	line = append(line, '\n')
	a.rotateIfNeeded(int64(len(line)))
	f, err := os.OpenFile(a.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	_, _ = f.Write(line)
	_ = f.Close()
}

func (a *Audit) rotateIfNeeded(add int64) {
	st, err := os.Stat(a.path)
	if err != nil || st.Size()+add <= auditMaxBytes {
		return
	}
	_ = os.Remove(a.path + ".1")
	_ = os.Rename(a.path, a.path+".1")
}
