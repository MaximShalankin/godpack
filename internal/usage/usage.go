// Package usage — учёт токенов по API-вызовам.
//
// Источник — Claude-транскрипт: одна assistant-запись с usage = один
// API-вызов, но Claude Code пишет text и tool_use отдельными строками с
// одним message.id, поэтому дедуп по msg_id обязателен.
//
// Данные пишутся в ~/.godpack-logs/usage/YYYY-MM-DD.jsonl (
// pattern); отчёт агрегирует project × backend. Пакет не импортирует
// config/main: маппинг сессии в project/backend делает вызывающая
// сторона.
package usage

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/MaximShalankin/godpack/internal/paths"
)

const (
	// RetentionDays — сколько хранить дневные файлы.
	RetentionDays = 180
	// SyntheticModel — служебные записи Claude Code без реального usage.
	SyntheticModel = "<synthetic>"
)

// Usage — поля usage из assistant-записи транскрипта.
type Usage struct {
	InputTokens              int64 `json:"input_tokens"`
	CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
	CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
	OutputTokens             int64 `json:"output_tokens"`
	OutputTokensDetails      struct {
		ThinkingTokens int64 `json:"thinking_tokens"`
	} `json:"output_tokens_details"`
}

// Thinking возвращает thinking_tokens (может отсутствовать — 0).
func (u *Usage) Thinking() int64 {
	if u == nil {
		return 0
	}
	return u.OutputTokensDetails.ThinkingTokens
}

// Total возвращает все входные токены включая кэш.
func (u *Usage) Total() int64 {
	if u == nil {
		return 0
	}
	return u.InputTokens + u.CacheCreationInputTokens + u.CacheReadInputTokens
}

// Zero сообщает, что usage пустой (synthetic/служебная запись).
func (u *Usage) Zero() bool {
	return u == nil || (u.InputTokens == 0 && u.CacheCreationInputTokens == 0 &&
		u.CacheReadInputTokens == 0 && u.OutputTokens == 0)
}

// SchemaVersion — текущая версия схемы записи. Писатели
// проставляют её автоматически; версии растут только аддитивно, читатели
// пропускают неизвестные поля.
const SchemaVersion = 1

// Record — одна строка дневного JSONL, один API-вызов.
type Record struct {
	// V — версия схемы; 0 в файле = legacy-запись до
	// версионирования, валидна. Пишется AppendTo/AppendManyTo.
	V          int       `json:"v,omitempty"`
	TS         time.Time `json:"ts"`
	Project    string    `json:"project"`
	Backend    string    `json:"backend"`
	Model      string    `json:"model"`
	MsgID      string    `json:"msg_id"`
	In         int64     `json:"in"`
	CacheRead  int64     `json:"cache_read"`
	CacheWrite int64     `json:"cache_write"`
	Out        int64     `json:"out"`
	Think      int64     `json:"think,omitempty"`
	Sidechain  bool      `json:"sidechain,omitempty"`
	CWD        string    `json:"cwd,omitempty"`
}

// Total возвращает сумму input+cache+output — для сортировки отчёта.
func (r Record) Total() int64 {
	return r.In + r.CacheRead + r.CacheWrite + r.Out
}

// ParsedLine — разобранная assistant-строка транскрипта.
type ParsedLine struct {
	MsgID     string
	Model     string
	Timestamp time.Time
	CWD       string
	Sidechain bool
	Usage     *Usage
	Actions   int64
}

// ParseTranscriptLine разбирает одну строку Claude-транскрипта.
// Не-assistant и битые строки возвращают нулевой ParsedLine.
func ParseTranscriptLine(line []byte) ParsedLine {
	var m struct {
		Type        string `json:"type"`
		Timestamp   string `json:"timestamp"`
		CWD         string `json:"cwd"`
		IsSidechain bool   `json:"isSidechain"`
		Message     struct {
			ID      string `json:"id"`
			Model   string `json:"model"`
			Usage   *Usage `json:"usage"`
			Content []struct {
				Type string `json:"type"`
			} `json:"content"`
		} `json:"message"`
	}
	if json.Unmarshal(line, &m) != nil || m.Type != "assistant" {
		return ParsedLine{}
	}
	var actions int64
	for _, b := range m.Message.Content {
		if b.Type == "tool_use" {
			actions++
		}
	}
	return ParsedLine{
		MsgID:     m.Message.ID,
		Model:     m.Message.Model,
		Timestamp: ParseTranscriptTime(m.Timestamp),
		CWD:       m.CWD,
		Sidechain: m.IsSidechain,
		Usage:     m.Message.Usage,
		Actions:   actions,
	}
}

// ParseTranscriptTime парсит timestamp транскрипта (несколько layout'ов);
// пустое/невалидное — zero time.
func ParseTranscriptTime(s string) time.Time {
	if s == "" {
		return time.Time{}
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02T15:04:05.000Z"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t
		}
	}
	return time.Time{}
}

// RecordFromParsed превращает строку в Record. ok=false для synthetic,
// строк без msg_id и записей с нулевым usage.
func RecordFromParsed(p ParsedLine, project, backend string, now time.Time) (Record, bool) {
	if p.Usage.Zero() || p.MsgID == "" || p.Model == SyntheticModel {
		return Record{}, false
	}
	ts := p.Timestamp
	if ts.IsZero() {
		ts = now
	}
	return Record{
		TS:         ts,
		Project:    project,
		Backend:    backend,
		Model:      p.Model,
		MsgID:      p.MsgID,
		In:         p.Usage.InputTokens,
		CacheRead:  p.Usage.CacheReadInputTokens,
		CacheWrite: p.Usage.CacheCreationInputTokens,
		Out:        p.Usage.OutputTokens,
		Think:      p.Usage.Thinking(),
		Sidechain:  p.Sidechain,
		CWD:        p.CWD,
	}, true
}

// Dir возвращает каталог дневных файлов (~/.godpack-logs/usage).
func Dir() string {
	return paths.LogsJoin("usage")
}

// Append добавляет запись в Dir()/YYYY-MM-DD.jsonl.
func Append(rec Record) error {
	return AppendTo(Dir(), rec)
}

// AppendTo добавляет запись в dir/YYYY-MM-DD.jsonl (создаёт каталог).
func AppendTo(dir string, rec Record) error {
	if rec.TS.IsZero() {
		rec.TS = time.Now()
	}
	if rec.V == 0 {
		rec.V = SchemaVersion
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	data, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(dir, rec.TS.Local().Format("2006-01-02")+".jsonl"),
		os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(append(data, '\n'))
	return err
}

// Aggregate — сумма по project × backend за окно.
type Aggregate struct {
	Project    string `json:"project"`
	Backend    string `json:"backend"`
	Calls      int64  `json:"calls"`
	In         int64  `json:"in"`
	CacheRead  int64  `json:"cache_read"`
	CacheWrite int64  `json:"cache_write"`
	Out        int64  `json:"out"`
	Think      int64  `json:"think"`
}

// Total возвращает input+cache+output.
func (a Aggregate) Total() int64 {
	return a.In + a.CacheRead + a.CacheWrite + a.Out
}

// WindowSince возвращает начало окна today|7d|30d по локальным суткам.
func WindowSince(window string, now time.Time) (time.Time, error) {
	now = now.Local()
	midnight := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	switch window {
	case "", "today":
		return midnight, nil
	case "7d":
		return midnight.AddDate(0, 0, -6), nil
	case "30d":
		return midnight.AddDate(0, 0, -29), nil
	case "all":
		return time.Time{}, nil
	default:
		return time.Time{}, fmt.Errorf("unknown window %q (today|7d|30d|all)", window)
	}
}

// AggregateBetween читает дневные файлы с since по now и суммирует
// project × backend. Дубли msg_id (повторный проход/бэкфилл) считаются
// один раз; malformed-строки пропускаются.
func AggregateBetween(dir string, since, now time.Time) ([]Aggregate, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	now = now.Local()
	sinceDay := ""
	if !since.IsZero() {
		sinceDay = since.Local().Format("2006-01-02")
	}
	nowDay := now.Format("2006-01-02")

	var files []string
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".jsonl") {
			continue
		}
		day := strings.TrimSuffix(e.Name(), ".jsonl")
		if _, err := time.Parse("2006-01-02", day); err != nil {
			continue
		}
		if sinceDay != "" && day < sinceDay {
			continue
		}
		if day > nowDay {
			continue
		}
		files = append(files, filepath.Join(dir, e.Name()))
	}
	sort.Strings(files)

	seen := make(map[string]bool)
	groups := make(map[string]*Aggregate)
	for _, path := range files {
		if err := scanRecords(path, func(rec Record) {
			if rec.MsgID != "" {
				if seen[rec.MsgID] {
					return
				}
				seen[rec.MsgID] = true
			}
			if !since.IsZero() && rec.TS.Before(since) {
				return
			}
			key := rec.Project + "\x00" + rec.Backend
			a := groups[key]
			if a == nil {
				a = &Aggregate{Project: rec.Project, Backend: rec.Backend}
				groups[key] = a
			}
			a.Calls++
			a.In += rec.In
			a.CacheRead += rec.CacheRead
			a.CacheWrite += rec.CacheWrite
			a.Out += rec.Out
			a.Think += rec.Think
		}); err != nil {
			return nil, err
		}
	}
	out := make([]Aggregate, 0, len(groups))
	for _, a := range groups {
		out = append(out, *a)
	}
	sort.Slice(out, func(i, j int) bool {
		if a, b := out[i].Total(), out[j].Total(); a != b {
			return a > b
		}
		if out[i].Project != out[j].Project {
			return out[i].Project < out[j].Project
		}
		return out[i].Backend < out[j].Backend
	})
	return out, nil
}

func scanRecords(path string, fn func(Record)) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 {
			continue
		}
		var rec Record
		if json.Unmarshal(line, &rec) != nil {
			continue
		}
		fn(rec)
	}
	return sc.Err()
}

// Cleanup удаляет дневные файлы старше retentionDays; возвращает число
// удалённых. Отсутствие каталога — не ошибка.
func Cleanup(dir string, retentionDays int, now time.Time) (int, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}
	cutoff := now.Local().AddDate(0, 0, -retentionDays).Format("2006-01-02")
	removed := 0
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".jsonl") {
			continue
		}
		day := strings.TrimSuffix(e.Name(), ".jsonl")
		if _, err := time.Parse("2006-01-02", day); err != nil || day >= cutoff {
			continue
		}
		if err := os.Remove(filepath.Join(dir, e.Name())); err == nil {
			removed++
		}
	}
	return removed, nil
}
