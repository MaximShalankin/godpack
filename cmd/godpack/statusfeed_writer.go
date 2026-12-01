package main

// Status feed writer (F3): фоновый воркер listener'а, раз в 5 с
// собирает сигналы всех сессий реестра, классифицирует состояние (чистая
// функция classifyFeedState — таблица 7.2 из docs/status-feed-v1.md) и
// атомарно публикует ~/.godpack-status.json. Читатели — консоль (F5) и
// пиксельный город (F7) через statusfeed-валидатор (F4).
//
// Правила контракта, которые этот код обязан выполнять:
// - полнота: снимок = ВСЕ сессии реестра, включая done (вытеснение done —
// 24 ч после перехода);
// - пустой снимок при непустом реестре НЕ публикуется (рестарт/баг не
// должен стирать последний валидный кадр у читателей);
// - сверка полноты «снимок ⊇ реестр» — автоматом, расхождение = алерт
// в собственный топик проекта (один раз на смену расхождения, без спама);
// - state_since меняется только при смене state (in-memory; рестарт
// listener'а виден читателям по writer.listener_started_at);
// - unknown — первоклассное состояние: битые сигналы → unknown,
// не догадка.

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/pins"
	"github.com/MaximShalankin/godpack/internal/sessions"
	"github.com/MaximShalankin/godpack/internal/sessionview"

	"github.com/MaximShalankin/godpack/internal/statusfeed"
)

// busyFreshThreshold — порог «busy fresh» для state=working: маркер моложе
// 3 минут. НЕ путать с busyMarkerTTL (2 ч): TTL маркера — защита от
// вечного busy при краше, а «работает прямо сейчас» — свежая активность.
const busyFreshThreshold = 180 * time.Second

// apiErrorFreshThreshold — свежесть маркера ошибки API (таблица 7.2).
const apiErrorFreshThreshold = 15 * time.Minute

// doneEvictAfter — вытеснение done-сессий из снимка (правило полноты).
const doneEvictAfter = 24 * time.Hour

func statusFeedPath() string {
	return dataFile(".godpack-status.json") // Р3.2
}

// classifyFeedState — чистая функция signals → state (таблица 7.2).
// unknown здесь не вычисляется: он ставится при нечитаемых сигналах
// (см. collectFeedSignals), а не из комбинации значений.
func classifyFeedState(s statusfeed.Signals) statusfeed.State {
	if s.Pending {
		return statusfeed.StateQuestion
	}
	if s.APIError {
		return statusfeed.StateError
	}
	if !s.TmuxAlive {
		return statusfeed.StateDone
	}
	if s.BusyAgeS >= 0 && time.Duration(s.BusyAgeS)*time.Second < busyFreshThreshold {
		return statusfeed.StateWorking
	}
	if s.Draft {
		return statusfeed.StateDraft
	}
	return statusfeed.StateIdle
}

// collectFeedSignals читает сигналы одной сессии. ok=false — часть сигналов
// не читается (битый маркер и т.п.): состояние обязано стать unknown.
// lastEventAt — max mtime маркеров сессии; nil, если событий не видели.
func collectFeedSignals(name string, now time.Time) (statusfeed.Signals, *time.Time, bool) {
	tmux := sessionName(name) // tmux-сессия = "claude-" + ключ реестра
	sig := statusfeed.Signals{TmuxAlive: tmuxSessionExists(tmux), BusyAgeS: -1}
	ok := true
	var lastEvent *time.Time
	bump := func(t time.Time) {
		if lastEvent == nil || t.After(*lastEvent) {
			tt := t
			lastEvent = &tt
		}
	}

	// busy: возраст по содержимому (unixtime), не по mtime — содержимое
	// пишет хук, это и есть время события. Битый маркер → ok=false (unknown),
	// а не «очень старый».
	if data, err := os.ReadFile(busyMarkerPath(name)); err == nil {
		ts, perr := strconv.ParseInt(strings.TrimSpace(string(data)), 10, 64)
		if perr != nil {
			ok = false
		} else {
			t := time.Unix(ts, 0)
			sig.BusyAgeS = int(now.Sub(t).Seconds())
			bump(t)
		}
	}

	if st, err := os.Stat(getPendingFilePath(name)); err == nil {
		sig.Pending = true
		bump(st.ModTime())
	}

	if t, exists := readAPIErrorMarker(name); exists {
		if now.Sub(t) < apiErrorFreshThreshold {
			sig.APIError = true
		}
		bump(t)
	}

	// draft — только для живых pane; capture-pane мёртвой сессии бессмыслен.
	if sig.TmuxAlive && paneHasDraft(tmux) {
		sig.Draft = true
	}

	return sig, lastEvent, ok
}

// feedStateRecord — память writer'а о прошлом тике (стабильный state_since).
type feedStateRecord struct {
	state statusfeed.State
	since time.Time
}

// feedMetricsStamp — дедуп in.session.metrics: эмитим только изменения.
type feedMetricsStamp struct {
	actions int64
	in      int64
	out     int64
	cache   int64
	today   int64
}

// feedWriter собирает и публикует снимки. Не goroutine-safe сам по себе —
// тикер вызывает tick последовательно.
type feedWriter struct {
	path            string
	startedAt       time.Time
	lastStates      map[string]feedStateRecord
	lastEmitted     map[string]statusfeed.State //: дедуп in.session.state
	lastMetrics     map[string]feedMetricsStamp //: дедуп in.session.metrics
	views           *sessionview.Cache          //: rich-строки для in.sessions.snapshot
	lastMismatchKey string                      // дедуп алерта полноты
	lastAgg         string                      // дедуп heartbeat-лога (агрегаты состояний)
	now             func() time.Time
	// alert — отправка алерта о расхождении полноты; в тестах подменяется.
	alert func(text string)
	// F8 recording. newFeedWriter выключает запись по умолчанию, чтобы
	// unit-тесты не писали в HOME; startStatusFeedWriter включает её.
	recordingEnabled  bool
	recordDir         string // override для тестов; пусто = cfg.Feed.Dir/HOME
	recordCleanupDate string
	recordErrKey      string
	lastRecord        time.Time // F8: ограничение частоты записи (interval_s)
}

func newFeedWriter(path string) *feedWriter {
	return &feedWriter{
		path:        path,
		startedAt:   time.Now(),
		lastStates:  map[string]feedStateRecord{},
		lastEmitted: map[string]statusfeed.State{},
		lastMetrics: map[string]feedMetricsStamp{},
		views:       sessionview.NewCache(),
		now:         time.Now,
	}
}

// feedRecordingEnabled: record отсутствует в конфиге = включено;
// явный record:false выключает. Так работает F8 по умолчанию после деплоя.
func feedRecordingEnabled(cfg *Config) bool {
	return cfg == nil || cfg.Feed.Record == nil || *cfg.Feed.Record
}

func feedRecordDir(cfg *Config) string {
	if cfg != nil && cfg.Feed.Dir != "" {
		return expandPath(cfg.Feed.Dir)
	}
	return dataLogsJoin("feed") // Р3.2
}

func feedRecordRetention(cfg *Config) time.Duration {
	// 3 дня; размер зависит от interval_s и числа сессий. Для плана Б
	// нужен последний прогон, не архив.
	days := 3
	if cfg != nil && cfg.Feed.RetentionDays > 0 {
		days = cfg.Feed.RetentionDays
	}
	return time.Duration(days) * 24 * time.Hour
}

// feedRecordInterval — минимальный интервал между кадрами записи. Дефолт
// 15 с: при 90 сессиях это ~140 МБ/день вместо ~420 МБ при каждом тике.
// interval_s: 5 — писать каждый тик writer'а (максимальная детализация).
func feedRecordInterval(cfg *Config) time.Duration {
	seconds := 15
	if cfg != nil && cfg.Feed.IntervalS > 0 {
		seconds = cfg.Feed.IntervalS
	}
	return time.Duration(seconds) * time.Second
}

// recordSnapshot дописывает кадр в дневной JSONL (F8). Ошибки записи не
// влияют на публикацию фиды и логируются один раз на смену ошибки.
func (w *feedWriter) recordSnapshot(snap *statusfeed.Snapshot, cfg *Config) {
	if !w.recordingEnabled || snap == nil || !feedRecordingEnabled(cfg) {
		return
	}
	dir := w.recordDir
	if dir == "" {
		dir = feedRecordDir(cfg)
	}
	if dir == "" {
		return
	}
	now := w.now()
	if !w.lastRecord.IsZero() && now.Sub(w.lastRecord) < feedRecordInterval(cfg) {
		return
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		w.recordError("mkdir", err)
		return
	}
	day := now.Format("2006-01-02")
	if w.recordCleanupDate != day {
		w.recordCleanupDate = day
		w.cleanupRecordings(dir, now, feedRecordRetention(cfg))
	}
	path := filepath.Join(dir, day+".jsonl")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		w.recordError("open", err)
		return
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		w.recordError("stat", err)
		return
	}
	if fi.Size() == 0 {
		hdr := statusfeed.RecordingHeader{
			Format:    statusfeed.RecordingFormat,
			Version:   statusfeed.RecordingVersion,
			StartedAt: now,
		}
		b, err := json.Marshal(hdr)
		if err != nil {
			w.recordError("marshal header", err)
			return
		}
		if _, err := f.Write(append(b, '\n')); err != nil {
			w.recordError("write header", err)
			return
		}
	}
	line := statusfeed.RecordingLine{TS: now, Snapshot: snap}
	b, err := json.Marshal(line)
	if err != nil {
		w.recordError("marshal", err)
		return
	}
	if _, err := f.Write(append(b, '\n')); err != nil {
		w.recordError("write", err)
		return
	}
	w.recordErrKey = ""
	w.lastRecord = now
}

// cleanupRecordings удаляет дневные файлы старше retention. Ошибки
// удаления не фатальны: запись продолжает работать.
func (w *feedWriter) cleanupRecordings(dir string, now time.Time, retention time.Duration) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		w.recordError("readdir", err)
		return
	}
	cutoff := now.Add(-retention)
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".jsonl") {
			continue
		}
		day := strings.TrimSuffix(e.Name(), ".jsonl")
		t, err := time.ParseInLocation("2006-01-02", day, now.Location())
		if err != nil || !t.Before(cutoff) {
			continue
		}
		if err := os.Remove(filepath.Join(dir, e.Name())); err != nil {
			w.recordError("remove", err)
		}
	}
}

func (w *feedWriter) recordError(op string, err error) {
	key := op + ": " + err.Error()
	if key == w.recordErrKey {
		return
	}
	w.recordErrKey = key
	fmt.Printf("[statusfeed] record %s: %v\n", op, err)
}

// buildSnapshot собирает снимок из конфига. Возвращает снимок и список
// session_id реестра, не попавших в снимок (вытесненные done не считаются —
// они учтены правилом полноты).
func (w *feedWriter) buildSnapshot(cfg *Config) (*statusfeed.Snapshot, []string) {
	now := w.now()
	snap := &statusfeed.Snapshot{
		SchemaVersion: statusfeed.SchemaVersion,
		GeneratedAt:   now,
		Writer: statusfeed.WriterInfo{
			PID:               os.Getpid(),
			ListenerStartedAt: w.startedAt,
		},
	}
	var missing []string

	// Сортировка ключей — стабильный порядок строк у всех читателей.
	names := make([]string, 0, len(cfg.Sessions))
	for name := range cfg.Sessions {
		names = append(names, name)
	}
	sort.Strings(names)

	for _, name := range names {
		info := cfg.Sessions[name]
		sig, lastEvent, ok := collectFeedSignals(name, now)

		state := statusfeed.StateUnknown
		if ok {
			state = classifyFeedState(sig)
		}

		// Стабильный state_since + вытеснение done через 24 ч.
		rec, seen := w.lastStates[name]
		if !seen || rec.state != state {
			rec = feedStateRecord{state: state, since: now}
		}
		w.lastStates[name] = rec
		if state == statusfeed.StateDone && now.Sub(rec.since) > doneEvictAfter {
			continue // вытеснена; в missing не попадает — правило контракта
		}

		backend := cfg.DefaultBackend
		if info != nil && info.Backend != "" {
			backend = info.Backend
		}
		// Подпись до уровня модели (решение владельца 2026-11-30).
		backend = config.DisplayBackend(cfg, backend)
		peak := strings.HasPrefix(getPeakStatus(cfg, name, now), "пик")

		topicID := int64(0)
		if info != nil {
			topicID = info.TopicID
		}
		snap.Sessions = append(snap.Sessions, statusfeed.SessionStatus{
			SessionID:   name,
			TopicID:     topicID,
			State:       state,
			StateSince:  rec.since,
			LastEventAt: lastEvent,
			Backend:     backend,
			Peak:        peak,
			Summary:     "", // 💭-лента — отдельная доработка (мягкое пожелание F5)
			Signals:     sig,
		})
	}

	// Полнота: каждая сессия реестра — в снимке или легально вытеснена.
	present := make(map[string]bool, len(snap.Sessions))
	for _, s := range snap.Sessions {
		present[s.SessionID] = true
	}
	for _, name := range names {
		if present[name] {
			continue
		}
		rec := w.lastStates[name]
		if rec.state == statusfeed.StateDone && now.Sub(rec.since) > doneEvictAfter {
			continue // легальное вытеснение
		}
		missing = append(missing, name)
	}
	return snap, missing
}

// emitPins публикует снапшот флота и изменения состояния сессий в пины
// (/Ф3). В тестах/CLI emitPin — no-op (pinsBusActive=false),
// поэтому rich-строки там не собираются.
func (w *feedWriter) emitPins(cfg *Config, snap *statusfeed.Snapshot) {
	if !pinsBusActive || pinsBus == nil {
		return
	}
	if w.lastEmitted == nil {
		w.lastEmitted = map[string]statusfeed.State{}
	}
	for _, s := range snap.Sessions {
		prev, seen := w.lastEmitted[s.SessionID]
		if !seen || prev != s.State {
			emitPin(pins.Event{Pin: "in.session.state", Session: s.SessionID, Source: "statusfeed",
				Payload: map[string]any{
					"state":              string(s.State),
					"since":              s.StateSince.UTC().Format(time.RFC3339),
					"origin":             "native",
					"observation_method": "poll",
				}})
			w.lastEmitted[s.SessionID] = s.State
		}
	}
	// in.session.metrics — событие на изменение метрик; без внешних
	// подписчиков метрики не греем (§10.2: сборка по подписчикам).
	if pinsBus.SubscriberCount("in.session.metrics") > 0 {
		for _, s := range snap.Sessions {
			v := sessionview.Build(cfg, s.SessionID, cfg.Sessions[s.SessionID], s,
				true, snap.GeneratedAt, sessionview.WarmState(s.State), w.views.For(s.SessionID))
			m := v.Metrics
			if !m.Ready {
				continue
			}
			stamp := feedMetricsStamp{actions: m.Actions, in: m.TokensIn, out: m.TokensOut,
				cache: m.CacheRead, today: m.TodayActions}
			if prev, ok := w.lastMetrics[s.SessionID]; ok && prev == stamp {
				continue
			}
			emitPin(pins.Event{Pin: "in.session.metrics", Session: s.SessionID, Source: "statusfeed",
				Payload: map[string]any{
					"ready":            true,
					"actions":          m.Actions,
					"tokens_in":        m.TokensIn,
					"tokens_out":       m.TokensOut,
					"cache_read":       m.CacheRead,
					"today_actions":    m.TodayActions,
					"today_tokens_in":  m.TodayIn,
					"today_tokens_out": m.TodayOut,
					"at":               snap.GeneratedAt.UTC().Format(time.RFC3339),
				}})
			w.lastMetrics[s.SessionID] = stamp
		}
	}
	// Снапшот — UI-projection: rich-строки собираем только при внешних
	// подписчиках (иначе stat по ~100 логам и warm метрик впустую).
	// Инфраструктурная подписка WireRuntime не в счёт (§10.2).
	rich := pinsBus.SubscriberCount("in.sessions.snapshot") > 0
	emitPin(pins.Event{Pin: "in.sessions.snapshot", Source: "statusfeed",
		Payload: w.snapshotPinPayload(cfg, snap, rich)})
}

// snapshotPinPayload — payload in.sessions.snapshot. rich=true — строки
// формы /api/sessions (internal/sessionview): метрики, current_activity,
// last_result; rich=false — лёгкий индекс (session/topic_id/state/since/
// backend/peak), чтобы state-пин оставался дешёвым без слушателей.
// Путь сессии в пин не отдаётся в обоих режимах (§10.2).
func (w *feedWriter) snapshotPinPayload(cfg *Config, snap *statusfeed.Snapshot, rich bool) map[string]any {
	now := snap.GeneratedAt
	rows := make([]any, 0, len(snap.Sessions))
	for _, s := range snap.Sessions {
		if !rich {
			rows = append(rows, lightSnapshotRow(s))
			continue
		}
		v := sessionview.Build(cfg, s.SessionID, cfg.Sessions[s.SessionID], s,
			true, now, sessionview.WarmState(s.State), w.views.For(s.SessionID))
		v.Path = "" // путь нужен только каркасу UI (/api/sessions)
		rows = append(rows, v)
	}
	// Градация: в пин едет плоский список адресов, включая
	// "backend/alias" — консьюмеры пина видят те же адреса, что /backend.
	backends := config.BackendModelFlatten(cfg)
	return map[string]any{
		"sessions":        rows,
		"at":              now.UTC().Format(time.RFC3339),
		"now":             now.UTC().Format(time.RFC3339),
		"backends":        backends,
		"default_backend": cfg.DefaultBackend,
	}
}

// lightSnapshotRow — минимальная строка снапшота без чтения event log/
// транскриптов: индекс состояния флота.
func lightSnapshotRow(s statusfeed.SessionStatus) map[string]any {
	return map[string]any{
		"session":  s.SessionID,
		"topic_id": s.TopicID,
		"state":    string(s.State),
		"since":    s.StateSince.UTC().Format(time.RFC3339),
		"backend":  s.Backend,
		"peak":     s.Peak,
	}
}

// publish атомарно записывает снимок (tmp + rename). Пустой снимок при
// непустом реестре не публикуется — читатели держат прошлый кадр.
func (w *feedWriter) publish(snap *statusfeed.Snapshot, registrySize int) error {
	if len(snap.Sessions) == 0 && registrySize > 0 {
		return fmt.Errorf("пустой снимок при непустом реестре (%d) — не публикуем", registrySize)
	}
	data, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return err
	}
	tmp := w.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0644); err != nil {
		return err
	}
	return os.Rename(tmp, w.path)
}

// tick — один цикл writer'а.
func (w *feedWriter) tick(cfg *Config) {
	snap, missing := w.buildSnapshot(cfg)
	if err := w.publish(snap, len(cfg.Sessions)); err != nil {
		fmt.Printf("[statusfeed] publish: %v\n", err)
		return
	}
	w.emitPins(cfg, snap)
	w.recordSnapshot(snap, cfg)
	// Алерт полноты — один раз на смену состава расхождения.
	key := strings.Join(missing, ",")
	if key != w.lastMismatchKey {
		w.lastMismatchKey = key
		if len(missing) > 0 {
			fmt.Printf("[statusfeed] incomplete snapshot, missing: %s\n", key)
			if w.alert != nil {
				w.alert(fmt.Sprintf("⚠️ statusfeed: снимок не полон, вне снимка: %s",
					strings.Join(missing, ", ")))
			}
		}
	}
	// Heartbeat в лог — только при смене агрегатов (тик 5 с молчит;
	// флуд ~/.godpack.log недопустим).
	agg := aggregateStates(snap)
	if agg != w.lastAgg {
		w.lastAgg = agg
		fmt.Printf("[statusfeed] %d sessions: %s\n", len(snap.Sessions), agg)
	}
}

// aggregateStates — компактная сводка состояний для heartbeat-лога,
// порядок по приоритету внимания.
func aggregateStates(snap *statusfeed.Snapshot) string {
	counts := map[statusfeed.State]int{}
	for _, s := range snap.Sessions {
		counts[s.State]++
	}
	order := []statusfeed.State{
		statusfeed.StateQuestion, statusfeed.StateError, statusfeed.StateDraft,
		statusfeed.StateUnknown, statusfeed.StateWorking, statusfeed.StateIdle,
		statusfeed.StateDone,
	}
	parts := make([]string, 0, len(counts))
	for _, st := range order {
		if n := counts[st]; n > 0 {
			parts = append(parts, fmt.Sprintf("%s=%d", st, n))
		}
	}
	return strings.Join(parts, " ")
}

// feedShouldPublish: фида — локальный источник состояний для консоли/города/
// web UI, поэтому Telegram enabled на неё не влияет (S1).
func feedShouldPublish(cfg *Config) bool {
	return cfg != nil && len(cfg.Sessions) > 0
}

// startStatusFeedWriter — фоновый воркер (F3). Non-blocking.
func startStatusFeedWriter() {
	path := statusFeedPath()
	if path == "" {
		return
	}
	go func() {
		defer func() { recover() }() // паника не должна ронять listener

		w := newFeedWriter(path)
		w.recordingEnabled = true // F8: live-listener пишет запись фиды
		// Алерт — в собственный топик проекта (godpack; legacy-ключ tgtmux
		// поддерживается для существующих установок).
		w.alert = func(text string) {
			if c := currentConfig(); c != nil && c.GroupID != 0 {
				self, ok := c.Sessions["godpack"]
				if !ok {
					self, ok = c.Sessions["tgtmux"]
				}
				if ok && self != nil {
					//: адрес — через ChannelRef (для TG
					// зеркалит {GroupID, TopicID}).
					if ref, rok := sessions.RefFor(c, self, "telegram"); rok {
						chatID, _ := strconv.ParseInt(ref.Channel, 10, 64)
						threadID, _ := strconv.ParseInt(ref.Thread, 10, 64)
						if chatID == 0 {
							chatID = c.GroupID
						}
						if threadID != 0 {
							sendNotify(c, chatID, threadID, text)
						}
					}
				}
			}
		}

		// Р3.1б: снапшот из store на каждом тике (stat вместо disk-read;
		// лог-шум loadConfig исчез, троттлинг 2 мин больше не нужен).
		cfg := currentConfig()
		fmt.Printf("[statusfeed] writer started: %s (tick 5s)\n", path)
		time.Sleep(5 * time.Second)

		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for range ticker.C {
			cfg = currentConfig()
			startOCBridges(cfg) // 8б: reconcile мостов каждые 5с
			if !feedShouldPublish(cfg) {
				continue
			}
			w.tick(cfg)
		}
	}()
}
