package sessions

// Метрики сессии для web UI: действия, токены, текущая
// активность. Считаются из Claude-транскрипта инкрементально и кэшируются:
// у части сессий транскрипты по 100+ МБ, читать их на каждый poll нельзя.

import (
	"bufio"
	"io"
	"os"
	"sort"
	"strings"
	"sync"

	"github.com/MaximShalankin/godpack/internal/harness/claudecode"
	"time"

	tconfig "github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/eventlog"
	usagepkg "github.com/MaximShalankin/godpack/internal/usage"
)

type Metrics struct {
	Ready            bool      `json:"ready"`
	Actions          int64     `json:"actions"`
	TokensIn         int64     `json:"tokens_in"` // input + cache_create + cache_read
	TokensOut        int64     `json:"tokens_out"`
	CacheRead        int64     `json:"cache_read,omitempty"`
	CacheCreate      int64     `json:"cache_create,omitempty"`
	TodayActions     int64     `json:"today_actions"`
	TodayIn          int64     `json:"today_tokens_in"`
	TodayOut         int64     `json:"today_tokens_out"`
	TodayCacheRead   int64     `json:"today_cache_read,omitempty"`
	TodayCacheCreate int64     `json:"today_cache_create,omitempty"`
	UpdatedAt        time.Time `json:"updated_at,omitempty"`
	Error            string    `json:"error,omitempty"`
}

type metricsDay struct {
	Actions     int64
	TokensIn    int64
	TokensOut   int64
	CacheRead   int64
	CacheCreate int64
}

type metricsEntry struct {
	mu         sync.Mutex
	computing  bool
	ready      bool
	lastErr    string
	transcript string
	fileSize   int64
	fileMod    time.Time
	offset     int64
	lastUsage  string

	actions     int64
	tokensIn    int64
	tokensOut   int64
	cacheRead   int64
	cacheCreate int64
	days        map[string]*metricsDay
	updatedAt   time.Time
}

var sessionMetricsStore sync.Map // session -> *metricsEntry

func newMetricsEntry() *metricsEntry {
	return &metricsEntry{days: map[string]*metricsDay{}}
}

// GetMetrics возвращает мгновенный снапшот. warm=true разрешает
// запустить фоновый пересчёт (для активных/выбранных сессий).
func GetMetrics(session string, info *tconfig.SessionInfo, warm bool) Metrics {
	if session == "" || info == nil || info.Path == "" {
		return Metrics{Ready: true}
	}
	v, _ := sessionMetricsStore.LoadOrStore(session, newMetricsEntry())
	e := v.(*metricsEntry)
	if warm {
		e.warm(session, info.Path)
	}
	return e.snapshot()
}

func (e *metricsEntry) warm(session, projectPath string) {
	e.mu.Lock()
	if e.computing {
		e.mu.Unlock()
		return
	}
	e.computing = true
	e.mu.Unlock()
	go func() {
		defer func() {
			e.mu.Lock()
			e.computing = false
			e.mu.Unlock()
		}()
		e.refresh(session, projectPath)
	}()
}

func (e *metricsEntry) snapshot() Metrics {
	e.mu.Lock()
	defer e.mu.Unlock()
	m := Metrics{
		Ready:       e.ready,
		Actions:     e.actions,
		TokensIn:    e.tokensIn,
		TokensOut:   e.tokensOut,
		CacheRead:   e.cacheRead,
		CacheCreate: e.cacheCreate,
		UpdatedAt:   e.updatedAt,
		Error:       e.lastErr,
	}
	if d := e.days[dayKey(time.Now())]; d != nil {
		m.TodayActions = d.Actions
		m.TodayIn = d.TokensIn
		m.TodayOut = d.TokensOut
		m.TodayCacheRead = d.CacheRead
		m.TodayCacheCreate = d.CacheCreate
	}
	return m
}

func (e *metricsEntry) refresh(session, projectPath string) {
	transcripts := ListProjectTranscriptsFor(session, projectPath)
	if len(transcripts) == 0 {
		e.mu.Lock()
		e.ready = true
		e.updatedAt = time.Now()
		e.mu.Unlock()
		return
	}
	path := transcripts[0]
	fi, err := os.Stat(path)
	if err != nil {
		e.mu.Lock()
		e.lastErr = err.Error()
		e.ready = true
		e.updatedAt = time.Now()
		e.mu.Unlock()
		return
	}

	e.mu.Lock()
	reset := e.transcript != path || fi.Size() < e.offset
	if e.transcript == "" {
		reset = true
	}
	if reset {
		e.transcript = path
		e.offset = 0
		e.lastUsage = ""
		e.actions = 0
		e.tokensIn = 0
		e.tokensOut = 0
		e.cacheRead = 0
		e.cacheCreate = 0
		e.days = map[string]*metricsDay{}
	}
	offset := e.offset
	lastUsage := e.lastUsage
	fileSize := e.fileSize
	fileMod := e.fileMod
	e.mu.Unlock()

	if fileSize == fi.Size() && fileMod.Equal(fi.ModTime()) {
		e.mu.Lock()
		e.ready = true
		e.updatedAt = time.Now()
		e.mu.Unlock()
		return
	}

	f, err := os.Open(path)
	if err != nil {
		e.mu.Lock()
		e.lastErr = err.Error()
		e.ready = true
		e.updatedAt = time.Now()
		e.mu.Unlock()
		return
	}
	defer f.Close()
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		e.mu.Lock()
		e.lastErr = err.Error()
		e.ready = true
		e.updatedAt = time.Now()
		e.mu.Unlock()
		return
	}

	reader := bufio.NewReaderSize(f, 256*1024)
	var delta Metrics
	dayDelta := map[string]*metricsDay{}
	consumed := offset
	parseErr := ""
	for {
		line, err := reader.ReadBytes('\n')
		complete := len(line) > 0 && line[len(line)-1] == '\n'
		if complete {
			parsed := usagepkg.ParseTranscriptLine(line)
			usageID, actions, usage, ts := parsed.MsgID, parsed.Actions, parsed.Usage, parsed.Timestamp
			if ts.IsZero() {
				ts = time.Now()
			}
			key := dayKey(ts)
			if actions > 0 {
				delta.Actions += actions
				dayMetrics(dayDelta, key).Actions += actions
			}
			if usage != nil && usageID != "" && usageID != lastUsage {
				in := usage.InputTokens + usage.CacheCreationInputTokens + usage.CacheReadInputTokens
				delta.TokensIn += in
				delta.TokensOut += usage.OutputTokens
				delta.CacheRead += usage.CacheReadInputTokens
				delta.CacheCreate += usage.CacheCreationInputTokens
				d := dayMetrics(dayDelta, key)
				d.TokensIn += in
				d.TokensOut += usage.OutputTokens
				d.CacheRead += usage.CacheReadInputTokens
				d.CacheCreate += usage.CacheCreationInputTokens
				lastUsage = usageID
			}
			consumed += int64(len(line))
		}
		if err != nil {
			if err != io.EOF {
				parseErr = err.Error()
			}
			break
		}
	}

	e.mu.Lock()
	e.offset = consumed
	e.fileSize = fi.Size()
	e.fileMod = fi.ModTime()
	e.lastUsage = lastUsage
	e.actions += delta.Actions
	e.tokensIn += delta.TokensIn
	e.tokensOut += delta.TokensOut
	e.cacheRead += delta.CacheRead
	e.cacheCreate += delta.CacheCreate
	for k, d := range dayDelta {
		cur := e.days[k]
		if cur == nil {
			cur = &metricsDay{}
			e.days[k] = cur
		}
		cur.Actions += d.Actions
		cur.TokensIn += d.TokensIn
		cur.TokensOut += d.TokensOut
		cur.CacheRead += d.CacheRead
		cur.CacheCreate += d.CacheCreate
	}
	e.pruneDaysLocked(time.Now())
	e.ready = true
	e.lastErr = parseErr
	e.updatedAt = time.Now()
	e.mu.Unlock()
}

func (e *metricsEntry) pruneDaysLocked(now time.Time) {
	cutoff := now.AddDate(0, 0, -14).Format("2006-01-02")
	for k := range e.days {
		if k < cutoff {
			delete(e.days, k)
		}
	}
}

func dayMetrics(m map[string]*metricsDay, key string) *metricsDay {
	d := m[key]
	if d == nil {
		d = &metricsDay{}
		m[key] = d
	}
	return d
}

func dayKey(t time.Time) string {
	return t.Local().Format("2006-01-02")
}

// CurrentActivityFromEvents выбирает tool, который выполняется сейчас
// (tool_started без последующего tool_finished). backfill-события не имеют
// started и не мешают.
func CurrentActivityFromEvents(events []eventlog.Event) string {
	if len(events) == 0 {
		return ""
	}
	ordered := append([]eventlog.Event(nil), events...)
	sort.SliceStable(ordered, func(i, j int) bool {
		if ordered[i].TS.Equal(ordered[j].TS) {
			return ordered[i].Seq < ordered[j].Seq
		}
		return ordered[i].TS.Before(ordered[j].TS)
	})
	open := ""
	for _, ev := range ordered {
		switch ev.Type {
		case eventlog.TypeToolStarted:
			open = activityLabel(ev)
		case eventlog.TypeToolFinished:
			open = ""
		}
	}
	return open
}

func activityLabel(ev eventlog.Event) string {
	tool := ""
	if v, ok := ev.Meta["tool"].(string); ok {
		tool = v
	}
	if tool == "" {
		tool = ev.Text
	}
	input := ""
	if v, ok := ev.Meta["input"].(string); ok {
		input = v
	}
	input = strings.Join(strings.Fields(input), " ")
	if r := []rune(input); len(r) > 48 {
		input = string(r[:48]) + "…"
	}
	if input == "" {
		return tool
	}
	return tool + " " + input
}

// transcriptDirFor — папка Claude-транскриптов проекта (для тестов/отладки).
func transcriptDirFor(projectPath string) string {
	return claudecode.TranscriptDir(projectPath)
}
