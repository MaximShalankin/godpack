// Package sessionview — rich-строка сессии для web UI и пина
// in.sessions.snapshot.
//
// Один билдер на два потребителя: GET /api/sessions и снапшот флота в
// шине пинов. Панели аддонов читают данные только через пины, поэтому
// форма строки должна совпадать: поле, добавленное здесь, автоматически
// появляется и в HTTP API, и в payload снапшота.
package sessionview

// sessionview.go — вынесено из internal/webui (webSession + previewFor,
//): city/маскот не должны ходить в /api/sessions поллингом,
// когда есть state-пин.

import (
	"os"
	"strings"
	"sync"
	"time"

	tconfig "github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/eventlog"
	"github.com/MaximShalankin/godpack/internal/sessions"
	"github.com/MaximShalankin/godpack/internal/statusfeed"
	"github.com/MaximShalankin/godpack/internal/textutil"
)

// View — rich-строка сессии в форме /api/sessions (/097).
type View struct {
	Session     string           `json:"session"`
	SID         string           `json:"sid"`
	Name        string           `json:"name"`
	State       statusfeed.State `json:"state"`
	StateSince  time.Time        `json:"state_since"`
	LastEventAt *time.Time       `json:"last_event_at,omitempty"`
	Backend     string           `json:"backend"`
	// Harness — агент-CLI сессии ("" = claudecode, "opencode", "generic");
	// нужен web UI для иконок harness.
	Harness string `json:"harness,omitempty"`
	Peak    bool   `json:"peak"`
	TopicID int64  `json:"topic_id"`
	// Path — только для каркаса UI (/api/sessions); в пин снапшота не
	// отдаётся, поэтому omitempty.
	Path            string           `json:"path,omitempty"`
	TmuxAlive       bool             `json:"tmux_alive"`
	LastResult      string           `json:"last_result,omitempty"`
	LastResultAt    *time.Time       `json:"last_result_at,omitempty"`
	LastSeq         int64            `json:"last_seq"`
	CurrentActivity string           `json:"current_activity,omitempty"`
	Metrics         sessions.Metrics `json:"metrics"`
}

// LastAssistant — sidecar последнего assistant-ответа (eventlog_glue.go,
// main): text + ts для preview списка сессий. nil → preview только из
// event log (CLI/тесты).
var LastAssistant func(session string) (text string, ts time.Time, ok bool)

// Preview — кэшированный последний результат/активность сессии.
type Preview struct {
	Text     string
	At       time.Time
	Activity string
	LastSeq  int64
}

type previewEntry struct {
	mtime    time.Time
	size     int64
	text     string
	activity string
	lastSeq  int64
	lastAt   time.Time
}

func (e previewEntry) preview() Preview {
	return Preview{Text: e.text, At: e.lastAt, Activity: e.activity, LastSeq: e.lastSeq}
}

// Cache — кэш preview по mtime+size: список из ~90 сессий не должен
// читать 90 логов на каждый запрос/тик.
type Cache struct {
	mu      sync.Mutex
	entries map[string]previewEntry
}

// NewCache — пустой кэш preview.
func NewCache() *Cache {
	return &Cache{entries: map[string]previewEntry{}}
}

// For возвращает последний результат/активность сессии.
func (c *Cache) For(session string) Preview {
	l, err := eventlog.Default()
	if err != nil {
		return Preview{}
	}
	path := l.SessionPath(session)
	fi, statErr := os.Stat(path)
	if statErr != nil {
		path += ".1"
		fi, statErr = os.Stat(path)
	}

	c.mu.Lock()
	cached, ok := c.entries[session]
	c.mu.Unlock()
	if statErr != nil {
		// Лога нет (ещё не было/вычищен retention) — не показываем старый
		// preview из памяти.
		c.mu.Lock()
		delete(c.entries, session)
		c.mu.Unlock()
		return Preview{}
	}
	lastSeq, hasSeq := l.LastSeq(session)
	if ok && cached.mtime.Equal(fi.ModTime()) && cached.size == fi.Size() &&
		(!hasSeq || cached.lastSeq == lastSeq) {
		return cached.preview()
	}

	pc := previewEntry{
		mtime:   fi.ModTime(),
		size:    fi.Size(),
		lastSeq: lastSeq,
	}
	// Хвост событий нужен и для preview (если sidecar ещё нет), и для
	// current_activity. Кэш по mtime+size делает чтение дешёвым.
	lw := *l
	lw.TailBytes = 256 << 10
	res, rerr := lw.Query(eventlog.Filter{Session: session, Limit: 80})
	if rerr == nil {
		if !hasSeq {
			pc.lastSeq = res.LastSeq
		}
		pc.activity = sessions.CurrentActivityFromEvents(res.Events)
	}

	// Живой последний ответ пишется sidecar'ом при append; это TS-correct
	// даже после backfill, который дописывает старые события с большим seq.
	if text, ts, ok := lastAssistant(session); ok {
		pc.text = textutil.TextPreview(text, 220)
		pc.lastAt = ts
	} else if rerr == nil {
		// Выбираем assistant с максимальным TS, а не последним seq:
		// backfill старее live, но записан позже.
		var best *eventlog.Event
		for i := range res.Events {
			ev := &res.Events[i]
			if ev.Type != eventlog.TypeAssistantMessage && ev.Type != eventlog.TypeAssistantNote {
				continue
			}
			if best == nil || ev.TS.After(best.TS) {
				best = ev
			}
		}
		if best == nil {
			for i := range res.Events {
				ev := &res.Events[i]
				if best == nil || ev.TS.After(best.TS) {
					best = ev
				}
			}
		}
		if best != nil {
			prefix := ""
			if best.Type == eventlog.TypeToolStarted || best.Type == eventlog.TypeToolFinished {
				prefix = "🔧 "
			}
			pc.text = prefix + textutil.TextPreview(best.Text, 220)
			pc.lastAt = best.TS
		}
	}
	c.mu.Lock()
	c.entries[session] = pc
	c.mu.Unlock()
	return pc.preview()
}

func lastAssistant(session string) (string, time.Time, bool) {
	if LastAssistant == nil {
		return "", time.Time{}, false
	}
	return LastAssistant(session)
}

// DisplayName — короткое имя для UI. В реестре встречаются ключи вида
// "home/user/projects/billing" без ведущего слэша; показываем последний
// сегмент, полный ключ остаётся в session/path.
func DisplayName(name string) string {
	if i := strings.LastIndex(name, "/"); i >= 0 && i+1 < len(name) {
		return name[i+1:]
	}
	return name
}

// WarmState — состояния, для которых разрешён фоновый пересчёт метрик.
func WarmState(st statusfeed.State) bool {
	switch st {
	case statusfeed.StateWorking, statusfeed.StateQuestion,
		statusfeed.StateError, statusfeed.StateDraft:
		return true
	}
	return false
}

// Build собирает rich-строку сессии из конфига, снапшота фиды и preview.
// has=false — сессии нет в снапшоте (state=unknown), поля состояния не
// заполняются.
func Build(cfg *tconfig.Config, name string, info *tconfig.SessionInfo, ss statusfeed.SessionStatus,
	has bool, now time.Time, warmMetrics bool, pc Preview) View {
	ws := View{
		Session:         name,
		SID:             eventlog.SID(name),
		Name:            DisplayName(name),
		State:           statusfeed.StateUnknown,
		StateSince:      now,
		Backend:         cfg.DefaultBackend,
		LastResult:      pc.Text,
		LastSeq:         pc.LastSeq,
		CurrentActivity: pc.Activity,
		Metrics:         sessions.GetMetrics(name, info, warmMetrics),
	}
	if info != nil {
		ws.TopicID = info.TopicID
		ws.Path = info.Path
		ws.Harness = info.Harness
		if info.Backend != "" {
			ws.Backend = info.Backend
		}
	}
	if !pc.At.IsZero() {
		t := pc.At
		ws.LastResultAt = &t
	}
	if has {
		ws.State = ss.State
		ws.StateSince = ss.StateSince
		if ss.Backend != "" {
			ws.Backend = ss.Backend
		}
		ws.Peak = ss.Peak
		ws.TmuxAlive = ss.Signals.TmuxAlive
		ws.LastEventAt = ss.LastEventAt
	}
	if ws.LastEventAt == nil && ws.LastResultAt != nil {
		ws.LastEventAt = ws.LastResultAt
	}
	// Подпись бэкенда — до уровня модели (решение владельца 2026-11-30):
	// "qwen" → "qwen/qwen3.8-max". Только отображение; адреса в конфиге
	// не меняются.
	ws.Backend = tconfig.DisplayBackend(cfg, ws.Backend)
	switch ws.State {
	case statusfeed.StateQuestion:
		ws.CurrentActivity = "ждёт ответа"
	case statusfeed.StateError:
		ws.CurrentActivity = "ошибка"
	case statusfeed.StateWorking:
		if ws.CurrentActivity == "" {
			ws.CurrentActivity = "думает…"
		}
	case statusfeed.StateDraft:
		if ws.CurrentActivity == "" {
			ws.CurrentActivity = "черновик"
		}
	case statusfeed.StateIdle, statusfeed.StateDone, statusfeed.StateUnknown:
		ws.CurrentActivity = ""
	}
	return ws
}
