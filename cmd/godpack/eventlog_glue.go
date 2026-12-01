package main

// Glue между хуками/listener'ом и пакетом eventlog.
//
// Здесь только две вещи: запись события (никогда не роняет хук) и маркер
// источника user-сообщения. Telegram и web UI вызывают markPendingUserSource
// перед sendToTmux; hook-prompt читает маркер и понимает, откуда пришёл
// prompt. Без маркера источник — "tmux" (набрано прямо в панели).

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/MaximShalankin/godpack/internal/eventlog"
)

const pendingUserSourceTTL = 2 * time.Minute

type pendingUserMarker struct {
	Hash   string          `json:"hash"`
	Source eventlog.Source `json:"source"`
	TS     time.Time       `json:"ts"`
}

// startEventLogMaintenance — раз в сутки чистит журналы неактивных сессий
// (retention 30 дней по умолчанию). Ошибки не фатальны.
func startEventLogMaintenance(cfg *Config) {
	go func() {
		defer func() { recover() }()
		l, err := eventlog.Default()
		if err != nil {
			return
		}
		if cfg != nil && cfg.UI.EventRetentionDays > 0 {
			l.Retention = time.Duration(cfg.UI.EventRetentionDays) * 24 * time.Hour
		}
		if err := l.Cleanup(time.Now()); err != nil {
			logDebug("eventlog: cleanup: %v", err)
		}
		cleanupPendingUserMarkers(time.Now(), pendingUserSourceTTL)
		cleanupLastAssistantCache(time.Now(), l.Retention)
		ticker := time.NewTicker(24 * time.Hour)
		defer ticker.Stop()
		for range ticker.C {
			if err := l.Cleanup(time.Now()); err != nil {
				logDebug("eventlog: cleanup: %v", err)
			}
			cleanupPendingUserMarkers(time.Now(), pendingUserSourceTTL)
			cleanupLastAssistantCache(time.Now(), l.Retention)
		}
	}()
}

// cleanupPendingUserMarkers удаляет маркеры, которые так и не были
// востребованы (hook не сработал/сессия умерла). TTL здесь заведомо больше
// рабочего окна prompt-хука.
func cleanupPendingUserMarkers(now time.Time, ttl time.Duration) {
	dirs := append([]string{dataLogsJoin("pending-user")}, containerPendingUserDirs()...)
	for _, dir := range dirs {
		cleanupPendingUserDir(dir, now, ttl)
	}
}

// containerPendingUserDirs — pending-user container-сессий (P2.1).
func containerPendingUserDirs() []string {
	roots := containerSessionLogsRoots()
	out := make([]string, 0, len(roots))
	for _, root := range roots {
		out = append(out, filepath.Join(root, "pending-user"))
	}
	return out
}

func cleanupPendingUserDir(dir string, now time.Time, ttl time.Duration) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		path := filepath.Join(dir, e.Name())
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var m pendingUserMarker
		if json.Unmarshal(data, &m) != nil || m.TS.IsZero() || now.Sub(m.TS) > ttl {
			os.Remove(path)
		}
	}
}

func appendSessionEvent(session string, ev eventlog.Event) {
	if session == "" {
		return
	}
	// Listener пишет через пин out.event.append; hook-процессы и тесты —
	// напрямую (шина в них не поднята).
	if pinsBusActive && pinsBus != nil {
		pinsAppendEvent(session, ev)
		return
	}
	if _, err := appendSessionEventImpl(session, ev); err != nil {
		logDebug("eventlog: append %s: %v", session, err)
	}
}

// appendSessionEventImpl — реализация записи (провайдер out.event.append).
func appendSessionEventImpl(session string, ev eventlog.Event) (eventlog.Event, error) {
	l, err := eventlog.Default()
	if err != nil {
		return eventlog.Event{}, err
	}
	saved, err := l.Append(session, ev)
	if err != nil {
		return eventlog.Event{}, err
	}
	// Живой последний ответ — sidecar для списка. Backfill не должен
	// перетирать более свежий live-результат (old ts, high seq).
	if saved.Type == eventlog.TypeAssistantMessage || saved.Type == eventlog.TypeAssistantNote {
		if !isBackfillEvent(saved) {
			updateLastAssistant(session, saved)
		}
	}
	return saved, nil
}

type lastAssistantCache struct {
	TS    time.Time `json:"ts"`
	Text  string    `json:"text"`
	Seq   int64     `json:"seq"`
	Final bool      `json:"final,omitempty"`
}

// sessionLogsRoot — корень логов сессии: container-сессия живёт в своём
// gp-home (P2.1), host-сессия — в глобальном ~/.godpack-logs.
func sessionLogsRoot(session string) string {
	if eventlog.SessionDirResolver != nil {
		if events := eventlog.SessionDirResolver(session); events != "" {
			return filepath.Dir(events)
		}
	}
	return dataLogsJoin()
}

func lastAssistantPath(session string) (string, error) {
	return filepath.Join(sessionLogsRoot(session), "last", eventlog.SID(session)+".json"), nil
}

func updateLastAssistant(session string, ev eventlog.Event) {
	if ev.Text == "" {
		return
	}
	path, err := lastAssistantPath(session)
	if err != nil {
		return
	}
	final, _ := ev.Meta["final"].(bool)
	if old, ok := readLastAssistant(session); ok {
		if ev.TS.Before(old.TS) {
			return
		}
		// «Последний результат» — финальный ответ; промежуточная заметка
		// нового хода не должна затирать уже показанный финал.
		if !final && old.Final {
			return
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		logDebug("eventlog: mkdir last: %v", err)
		return
	}
	data, err := json.Marshal(lastAssistantCache{
		TS:    ev.TS,
		Text:  ev.Text,
		Seq:   ev.Seq,
		Final: final,
	})
	if err != nil {
		return
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		logDebug("eventlog: write last: %v", err)
	}
}

func readLastAssistant(session string) (lastAssistantCache, bool) {
	path, err := lastAssistantPath(session)
	if err != nil {
		return lastAssistantCache{}, false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return lastAssistantCache{}, false
	}
	var c lastAssistantCache
	if json.Unmarshal(data, &c) != nil || c.Text == "" {
		return lastAssistantCache{}, false
	}
	return c, true
}

func cleanupLastAssistantCache(now time.Time, retention time.Duration) {
	if retention < 0 {
		return
	}
	dirs := append([]string{dataLogsJoin("last")}, containerLastDirs()...)
	for _, dir := range dirs {
		cleanupLastAssistantDir(dir, now, retention)
	}
}

// containerLastDirs — last-сайдкары container-сессий (P2.1).
func containerLastDirs() []string {
	roots := containerSessionLogsRoots()
	out := make([]string, 0, len(roots))
	for _, root := range roots {
		out = append(out, filepath.Join(root, "last"))
	}
	return out
}

func cleanupLastAssistantDir(dir string, now time.Time, retention time.Duration) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	cutoff := now.Add(-retention)
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		path := filepath.Join(dir, e.Name())
		info, err := os.Stat(path)
		if err == nil && info.ModTime().Before(cutoff) {
			os.Remove(path)
		}
	}
}

// appendSessionEventUnique пропускает событие, если в хвосте журнала уже есть
// событие с тем же fp. Защита от повторного Stop/backfill для одного и того же
// assistant-сообщения.
func appendSessionEventUnique(session string, ev eventlog.Event) {
	if session == "" {
		return
	}
	if ev.FP != "" {
		if l, err := eventlog.Default(); err == nil {
			// Дубли Stop/PostToolUse всегда рядом по seq; не читаем весь
			// 2-МиБ хвост на каждый tool-хук.
			lw := *l
			lw.TailBytes = 128 << 10
			if res, err := lw.Query(eventlog.Filter{Session: session, Limit: 50}); err == nil {
				for _, old := range res.Events {
					if old.FP != "" && old.FP == ev.FP {
						return
					}
				}
			}
		}
	}
	appendSessionEvent(session, ev)
}

// pendingUserPath — маркер источника prompt'а в логах СВОЕЙ сессии
// (container-сессия — per-session gp-home, хук в контейнере читает тот же
// файл; P2.1).
func pendingUserPath(session string) (string, error) {
	return filepath.Join(sessionLogsRoot(session), "pending-user", eventlog.SID(session)+".json"), nil
}

func textSourceHash(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

// markPendingUserSource помечает, что ближайший prompt этой сессии отправлен
// указанным каналом. Ошибка не критична: prompt просто получит source=tmux.
func markPendingUserSource(session, text string, source eventlog.Source) error {
	if session == "" || text == "" || !validUserSource(source) {
		return nil
	}
	path, err := pendingUserPath(session)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	data, err := json.Marshal(pendingUserMarker{
		Hash:   textSourceHash(text),
		Source: source,
		TS:     time.Now(),
	})
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0600)
}

// consumePendingUserSource возвращает source, если маркер совпал с текстом,
// и удаляет его. Stale/чужие маркеры удаляются, чтобы не приписать source
// следующему сообщению.
func consumePendingUserSource(session, text string) eventlog.Source {
	path, err := pendingUserPath(session)
	if err != nil {
		return ""
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	var m pendingUserMarker
	if err := json.Unmarshal(data, &m); err != nil {
		os.Remove(path)
		return ""
	}
	if !m.TS.IsZero() && time.Since(m.TS) > pendingUserSourceTTL {
		os.Remove(path)
		return ""
	}
	if !validUserSource(m.Source) {
		os.Remove(path)
		return ""
	}
	// Чужой текст не забирает маркер: при быстрой отправке двух сообщений
	// hook первого не должен уничтожить маркер второго. Свой hash заберёт
	// соответствующий prompt.
	if m.Hash != textSourceHash(text) {
		return ""
	}
	os.Remove(path)
	return m.Source
}

func clearPendingUserSource(session string) {
	if path, err := pendingUserPath(session); err == nil {
		os.Remove(path)
	}
}

func validUserSource(source eventlog.Source) bool {
	switch source {
	case eventlog.SourceTelegram, eventlog.SourceUI, eventlog.SourceTmux:
		return true
	}
	return false
}

// TextPreview/ToolInputSummary и Record*Event переехали в internal/hooks
// (волна hooks); main пользуется ими через hooks_shim.go.
