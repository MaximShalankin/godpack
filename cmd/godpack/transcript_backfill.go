package main

// Backfill последних ~200 событий из Claude-транскрипта.
//
// Журнал eventlog начинается с момента деплоя; чтобы первый экран сессии не
// был пустым, при первом открытии читаем хвост Claude JSONL и раскладываем
// user/assistant/tool_use в те же события. Backfill никогда не перекрывает
// живые события: берём только записи старше самого раннего живого события.
// Маркер в ~/.godpack-logs/backfill/<sid>.json не даёт повторять проход.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/MaximShalankin/godpack/internal/eventlog"
)

const (
	backfillDefaultLimit = 200
	backfillMarkerVer    = 2
)

// backfillMu сериализует backfill в процессе listener'а: две вкладки UI не
// должны одновременно наполнить журнал.
var backfillMu sync.Mutex

type backfillEntry struct {
	Type      string `json:"type"`
	Timestamp string `json:"timestamp"`
	Message   struct {
		Content []struct {
			Type  string         `json:"type"`
			Text  string         `json:"text"`
			Name  string         `json:"name"`
			Input map[string]any `json:"input"`
		} `json:"content"`
	} `json:"message"`
}

type backfillMarker struct {
	Version     int       `json:"version"`
	TS          time.Time `json:"ts"`
	Transcript  string    `json:"transcript,omitempty"` // v1: единственный обработанный
	Transcripts []string  `json:"transcripts,omitempty"`
	Events      int       `json:"events"`
	Complete    bool      `json:"complete,omitempty"`
}

func backfillMarkerPath(session string) (string, error) {
	return dataLogsJoin("backfill", eventlog.SID(session)+".json"), nil // Р3.2
}

func readBackfillMarker(session string) (backfillMarker, bool) {
	path, err := backfillMarkerPath(session)
	if err != nil {
		return backfillMarker{}, false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return backfillMarker{}, false
	}
	var m backfillMarker
	if err := json.Unmarshal(data, &m); err != nil {
		return backfillMarker{}, false
	}
	return m, true
}

func backfillDone(session string) bool {
	m, ok := readBackfillMarker(session)
	if !ok {
		return false
	}
	// v1-маркер (один транскрипт) не считается полным: проект-wide backfill
	// должен добрать более старые транскрипты.
	return m.Version >= 2 && m.Complete
}

func writeBackfillMarker(session string, transcripts []string, events int) error {
	path, err := backfillMarkerPath(session)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	data, err := json.Marshal(backfillMarker{
		Version:     backfillMarkerVer,
		TS:          time.Now(),
		Transcripts: transcripts,
		Events:      events,
		Complete:    true,
	})
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0600)
}

// backfillSession — ленивый backfill для UI: проходит по всем транскриптам
// проекта (новые → старые) и наполняет журнал событиями старше live-cutoff.
// Маркер v2 считается полным после первого прохода: транскрипты, созданные
// после /new, уже покрываются live-событиями.
func backfillSession(session string, info *SessionInfo) error {
	if session == "" || info == nil || info.Path == "" || backfillDone(session) {
		return nil
	}
	return backfillSessionFromProject(session, info.Path, backfillDefaultLimit)
}

func backfillSessionFromProject(session, projectPath string, limit int) error {
	if session == "" {
		return nil
	}
	backfillMu.Lock()
	defer backfillMu.Unlock()
	if backfillDone(session) {
		return nil
	}
	limit = clampBackfillLimit(limit)
	//: container-сессия — транскрипт в per-session HOME.
	transcripts := listProjectTranscriptsFor(session, projectPath)
	if len(transcripts) == 0 {
		return writeBackfillMarker(session, nil, 0)
	}

	l, err := eventlog.Default()
	if err != nil {
		return err
	}
	existing, err := l.Query(eventlog.Filter{Session: session, Limit: eventlog.MaxLimit})
	if err != nil {
		return err
	}
	cutoff := backfillCutoff(existing.Events)

	processed := map[string]bool{}
	if m, ok := readBackfillMarker(session); ok {
		if m.Transcript != "" {
			processed[m.Transcript] = true // v1
		}
		for _, t := range m.Transcripts {
			processed[t] = true
		}
	}
	seen := map[string]bool{}
	for _, ev := range existing.Events {
		if isBackfillEvent(ev) {
			seen[backfillKey(ev)] = true
		}
	}

	now := time.Now()
	var events []eventlog.Event
	for _, tr := range transcripts {
		if processed[tr] {
			continue
		}
		evs, err := parseBackfillEvents(tr, limit, cutoff, now)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return err
		}
		events = append(events, evs...)
	}
	if len(seen) > 0 {
		kept := events[:0]
		for _, ev := range events {
			if !seen[backfillKey(ev)] {
				kept = append(kept, ev)
			}
		}
		events = kept
	}
	sort.SliceStable(events, func(i, j int) bool { return events[i].TS.Before(events[j].TS) })
	if len(events) > limit {
		events = events[len(events)-limit:]
	}
	markFinalBackfill(events, cutoff)
	for _, ev := range events {
		appendSessionEvent(session, ev)
	}
	return writeBackfillMarker(session, transcripts, len(events))
}

func clampBackfillLimit(limit int) int {
	if limit <= 0 {
		return backfillDefaultLimit
	}
	if limit > eventlog.MaxLimit {
		return eventlog.MaxLimit
	}
	return limit
}

func backfillCutoff(events []eventlog.Event) time.Time {
	if len(events) == 0 {
		return time.Time{}
	}
	return events[0].TS
}

func backfillKey(ev eventlog.Event) string {
	return string(ev.Type) + "|" + ev.TS.UTC().Format(time.RFC3339Nano) + "|" + ev.Text
}

func markFinalBackfill(events []eventlog.Event, cutoff time.Time) {
	// «Последний результат» — только если живых событий не было (иначе
	// live-ответ свежее и решает sidecar).
	if cutoff.IsZero() {
		for i := len(events) - 1; i >= 0; i-- {
			if events[i].Type == eventlog.TypeAssistantMessage {
				events[i].Meta["final"] = true
				break
			}
		}
	}
}

// backfillSessionFromTranscript — ядро для одного транскрипта (тесты,
// точечный backfill).
func backfillSessionFromTranscript(session, transcriptPath string, limit int) error {
	if session == "" {
		return nil
	}
	backfillMu.Lock()
	defer backfillMu.Unlock()
	if backfillDone(session) {
		return nil
	}
	limit = clampBackfillLimit(limit)
	if transcriptPath == "" {
		return writeBackfillMarker(session, nil, 0)
	}
	l, err := eventlog.Default()
	if err != nil {
		return err
	}
	existing, err := l.Query(eventlog.Filter{Session: session, Limit: eventlog.MaxLimit})
	if err != nil {
		return err
	}
	cutoff := backfillCutoff(existing.Events)
	events, err := parseBackfillEvents(transcriptPath, limit, cutoff, time.Now())
	if err != nil {
		if os.IsNotExist(err) {
			return writeBackfillMarker(session, []string{transcriptPath}, 0)
		}
		return err
	}
	markFinalBackfill(events, cutoff)
	for _, ev := range events {
		appendSessionEvent(session, ev)
	}
	return writeBackfillMarker(session, []string{transcriptPath}, len(events))
}

// parseBackfillEvents читает хвост транскрипта и конвертирует записи в
// события журнала. cutoff отсекает всё, что уже покрыто live-логом.
func parseBackfillEvents(transcriptPath string, limit int, cutoff, now time.Time) ([]eventlog.Event, error) {
	// Tool-heavy хвост может занимать тысячи строк без единого текста —
	// берём с запасом и всё равно ограничиваем число событий limit.
	lines, err := readLastNLines(transcriptPath, limit*20)
	if err != nil {
		return nil, err
	}
	entries := make([]backfillEntry, 0, len(lines))
	for i := len(lines) - 1; i >= 0; i-- { // readLastNLines отдаёт newest-first
		var e backfillEntry
		if json.Unmarshal([]byte(lines[i]), &e) == nil {
			entries = append(entries, e)
		}
	}

	events := make([]eventlog.Event, 0, limit)
	for i, e := range entries {
		ts := parseTranscriptTime(e.Timestamp)
		if ts.IsZero() {
			offset := time.Duration(len(entries)-i) * time.Second
			if cutoff.IsZero() {
				ts = now.Add(-offset)
			} else {
				ts = cutoff.Add(-offset)
			}
		}
		if !cutoff.IsZero() && !ts.Before(cutoff) {
			continue // newer than the first live event — live log owns it
		}
		switch e.Type {
		case "user":
			var parts []string
			for _, b := range e.Message.Content {
				if b.Type == "text" && b.Text != "" && !isSyntheticUserText(b.Text) {
					parts = append(parts, b.Text)
				}
			}
			if text := strings.TrimSpace(strings.Join(parts, "\n")); text != "" {
				events = append(events, eventlog.Event{
					Source: eventlog.SourceBackfill,
					Type:   eventlog.TypeUserMessage,
					Role:   eventlog.RoleUser,
					Text:   text,
					TS:     ts,
					Meta:   map[string]any{"backfill": true},
				})
			}
		case "assistant":
			for _, b := range e.Message.Content {
				switch b.Type {
				case "text":
					if strings.TrimSpace(b.Text) == "" {
						continue
					}
					events = append(events, eventlog.Event{
						Source: eventlog.SourceBackfill,
						Type:   eventlog.TypeAssistantMessage,
						Role:   eventlog.RoleAssistant,
						Text:   b.Text,
						TS:     ts,
						Meta:   map[string]any{"backfill": true, "final": false},
					})
				case "tool_use":
					if b.Name == "" {
						continue
					}
					meta := map[string]any{"backfill": true, "tool": b.Name}
					if input := toolInputSummary(b.Input); input != "" {
						meta["input"] = input
					}
					events = append(events, eventlog.Event{
						Source: eventlog.SourceBackfill,
						Type:   eventlog.TypeToolFinished,
						Role:   eventlog.RoleSystem,
						Text:   b.Name,
						TS:     ts,
						Meta:   meta,
					})
				}
			}
		}
	}

	if len(events) > limit {
		events = events[len(events)-limit:]
	}
	return events, nil
}

func isSyntheticUserText(text string) bool {
	t := strings.TrimSpace(text)
	for _, prefix := range []string{
		"<local-command", "<command-name>", "<system-reminder>",
		"<bash-", "<ide_",
	} {
		if strings.HasPrefix(t, prefix) {
			return true
		}
	}
	return false
}

func isBackfillEvent(ev eventlog.Event) bool {
	if ev.Meta == nil {
		return false
	}
	v, ok := ev.Meta["backfill"].(bool)
	return ok && v
}
