// usage_worker.go — воркер учёта токенов.
//
// Хуки (PostToolUse/Stop) только кладут задание в
// ~/.godpack-logs/usage/queue.jsonl; здесь единственный потребитель
// дочитывает транскрипт с сохранённого offset и пишет Record в дневной
// JSONL. Так нет гонок между параллельными хуками, а Stop-гонка
// закрывается отложенным сканом.
package main

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/MaximShalankin/godpack/internal/sessions"
	"github.com/MaximShalankin/godpack/internal/usage"
)

const (
	usageSeenLimit = 512
	usageScanEvery = 300 * time.Millisecond
)

type usageWorker struct {
	pending map[string]usage.QueueItem
}

type usageFileState struct {
	Path   string   `json:"path"`
	Offset int64    `json:"offset"`
	IDs    []string `json:"ids,omitempty"`
}

// startUsageWorker поднимает воркер в listener'е и чистит старые
// дневные файлы. Вызывается из startBackgroundWorkers.
func startUsageWorker() {
	if removed, err := usage.Cleanup(usage.Dir(), usage.RetentionDays, time.Now()); err != nil {
		logDebug("usage: cleanup: %v", err)
	} else if removed > 0 {
		logDebug("usage: cleaned up %d stale day files", removed)
	}

	//A: трекер дневных бюджетов (backfill дня до первых Add).
	startBudgetTracker()

	w := &usageWorker{pending: make(map[string]usage.QueueItem)}
	// После падения между rename и обработкой busy-файл мог остаться.
	for _, item := range usage.DrainFrom(usage.QueueBusyPath(), usage.QueueBusyPath()+".old") {
		w.add(item)
	}
	//: очереди usage container-сессий (per-session logs).
	for _, q := range containerUsageQueuePaths() {
		for _, item := range usage.DrainFrom(q+".busy", q+".busy.old") {
			w.add(item)
		}
	}
	go w.loop()
}

func (w *usageWorker) loop() {
	ticker := time.NewTicker(usageScanEvery)
	defer ticker.Stop()
	for {
		for _, item := range usage.Drain() {
			w.add(item)
		}
		//: добираем per-session очереди container-сессий.
		for _, q := range containerUsageQueuePaths() {
			for _, item := range usage.DrainFrom(q, q+".busy") {
				w.add(item)
			}
		}
		w.processDue(time.Now())
		<-ticker.C
	}
}

func (w *usageWorker) add(item usage.QueueItem) {
	if item.Transcript == "" {
		return
	}
	// Отложенный Stop (: транскрипт дописывается после хука) не
	// должен схлопнуться с немедленным PostToolUse — иначе финальный
	// API-вызов потеряется. Держим отложенные задачи отдельными ключами.
	key := item.Transcript
	if item.DueAt > 0 {
		key = fmt.Sprintf("%s#%d", item.Transcript, item.DueAt)
	}
	old, ok := w.pending[key]
	if !ok {
		w.pending[key] = item
		return
	}
	// Коалесинг одинаковых задач: несколько PostToolUse на один transcript —
	// одна; для отложенных — самый ранний due.
	if old.Session == "" {
		old.Session = item.Session
	}
	if old.CWD == "" {
		old.CWD = item.CWD
	}
	if item.DueAt > 0 && (old.DueAt == 0 || item.DueAt < old.DueAt) {
		old.DueAt = item.DueAt
	}
	w.pending[key] = old
}

func (w *usageWorker) processDue(now time.Time) {
	nowMs := now.UnixMilli()
	for path, item := range w.pending {
		if item.DueAt > nowMs {
			continue
		}
		w.processItem(item)
		delete(w.pending, path)
	}
}

func (w *usageWorker) processItem(item usage.QueueItem) {
	cfg := currentConfig()
	project, backend := usageTarget(cfg, item.Session, item.CWD, item.Transcript)

	st := loadUsageFileState(item.Transcript)
	f, err := os.Open(item.Transcript)
	if err != nil {
		logDebug("usage: open %s: %v", item.Transcript, err)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		logDebug("usage: stat %s: %v", item.Transcript, err)
		return
	}
	if info.Size() < st.Offset {
		// Файл пересоздан/усечён — читаем с начала, дедуп по msg_id.
		st.Offset = 0
		st.IDs = nil
	}
	if _, err := f.Seek(st.Offset, io.SeekStart); err != nil {
		logDebug("usage: seek %s: %v", item.Transcript, err)
		return
	}

	seen := make(map[string]bool, len(st.IDs)+16)
	for _, id := range st.IDs {
		seen[id] = true
	}
	reader := bufio.NewReaderSize(f, 256*1024)
	consumed := st.Offset
	appended := 0
	var appendedRecs []usage.Record
	for {
		line, err := reader.ReadBytes('\n')
		complete := len(line) > 0 && line[len(line)-1] == '\n'
		if !complete {
			break
		}
		parsed := usage.ParseTranscriptLine(line)
		rec, ok := usage.RecordFromParsed(parsed, project, backend, time.Now())
		if ok && !seen[rec.MsgID] {
			if err := usage.Append(rec); err != nil {
				logDebug("usage: append %s: %v", item.Transcript, err)
				break
			}
			seen[rec.MsgID] = true
			st.IDs = append(st.IDs, rec.MsgID)
			appendedRecs = append(appendedRecs, rec)
			appended++
		}
		consumed += int64(len(line))
		if err != nil {
			break
		}
	}
	if len(st.IDs) > usageSeenLimit {
		st.IDs = append([]string(nil), st.IDs[len(st.IDs)-usageSeenLimit:]...)
	}
	if consumed != st.Offset || appended > 0 {
		st.Offset = consumed
		w.saveState(item.Transcript, st)
	}
	if appended > 0 {
		logDebug("usage: %s %s/%s appended=%d offset=%d", filepath.Base(item.Transcript), project, backend, appended, consumed)
		//A: дневные бюджеты — проверка после дописывания записей.
		budgetAfterAppend(appendedRecs)
		//: cost guard для automation-child. Проверяем только
		// child-сессии (имя содержит "--") и только после реальной записи.
		if strings.Contains(item.Session, "--") {
			checkInstanceBudget(cfg, item.Session)
		}
	}
}

func (w *usageWorker) saveState(transcript string, st usageFileState) {
	path := usageStatePath(transcript)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		logDebug("usage: mkdir state: %v", err)
		return
	}
	st.Path = transcript
	data, err := json.Marshal(st)
	if err != nil {
		return
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		logDebug("usage: write state: %v", err)
		return
	}
	if err := os.Rename(tmp, path); err != nil {
		logDebug("usage: rename state: %v", err)
		return
	}
}

func loadUsageFileState(transcript string) usageFileState {
	var st usageFileState
	data, err := os.ReadFile(usageStatePath(transcript))
	if err != nil {
		return st
	}
	if json.Unmarshal(data, &st) != nil || st.Path != "" && st.Path != transcript {
		return usageFileState{}
	}
	return st
}

func usageStatePath(transcript string) string {
	sum := sha256.Sum256([]byte(transcript))
	return filepath.Join(usage.Dir(), "state", hex.EncodeToString(sum[:])+".json")
}

// usageTarget резолвит project/backend для записи. Сессия из хука —
// основной источник; иначе ищем по cwd, затем берём имя каталога и "?".
func usageTarget(cfg *Config, session, cwd, transcript string) (string, string) {
	project, backend := "", ""
	if cfg != nil {
		if session != "" {
			if info := sessions.Info(cfg, session); info != nil {
				project = session
				backend = info.Backend
			}
		}
		if project == "" && cwd != "" {
			if name, _, ok := sessions.FindByCwd(cfg, cwd); ok && name != "" {
				project = name
				if info := sessions.Info(cfg, name); info != nil {
					backend = info.Backend
				}
			}
		}
		if backend == "" {
			backend = cfg.DefaultBackend
		}
	}
	if project == "" {
		project = filepath.Base(cwd)
		if project == "." || project == string(filepath.Separator) || project == "" {
			project = filepath.Base(filepath.Dir(transcript))
		}
	}
	if project == "" || project == "." {
		project = "?"
	}
	if backend == "" {
		backend = "?"
	}
	return project, backend
}
