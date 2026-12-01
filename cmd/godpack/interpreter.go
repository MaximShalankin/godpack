// LLM hook-interpretation: short human-readable note about what
// Claude Code is doing right now, prepended to non-final Telegram messages.
//
// Контракт (очередь, статистика, JSONL-аналитика, конфиг-дефолты, клиент
// ollama) живёт в internal/interp. Здесь — воркер и
// keep-alive listener'а, отправка сообщений и запись 💭-события в event log:
// им нужны currentConfig/sendMessage/appendSessionEvent.
//
// Architecture (research: +-results):
// - Hook processes NEVER wait for the model (Claude Code waits for hooks):
// they append a JSON line to the queue file and return.
// - The listener (godpack listen) runs a single worker goroutine that drains
// the queue, interprets each payload via ollama /api/chat with "think": false
// (mandatory for qwen3-family — otherwise the model loops in thinking), and
// sends the message with the "💭 note" prepended.
// - Drop-policy: if the model does not answer within max_wait_ms (or ollama is
// down/busy), the message is sent WITHOUT the note. The message flow is
// never blocked.
// - Throughput: one worker is enough — 233 msg/min measured vs 35 msg/min peak
// traffic (Phase 3).
package main

import (
	"fmt"
	"github.com/MaximShalankin/godpack/internal/paths"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/MaximShalankin/godpack/internal/pins"

	"github.com/MaximShalankin/godpack/internal/eventlog"
)

const (
	interpKeepAliveEvery = 5 * time.Minute // пинг прогрева модели (см. interpKeepAliveLoop)
	interpStatsEvery     = 5 * time.Minute // периодичность сводки статистики
	interpStatsItemEvery = 50              // ...или каждые N обработанных элементов
)

// validateInterpreterConfig warns about config combinations that are known to
// break (warn-only, same pattern as/). Тексты — в
// internal/interp, здесь только печать (формат [config] WARNING сохранён).
func validateInterpreterConfig(cfg *Config) {
	for _, w := range interpreterWarnings(cfg) {
		fmt.Printf("[config] WARNING: %s\n", w)
	}
}

// rotateLogFile renames path to path.1 when it exceeds maxSize bytes.
// Generic helper (: ~/.godpack.log grows ~1GB/year without rotation).
func rotateLogFile(path string, maxSize int64) bool {
	info, err := os.Stat(path)
	if err != nil || info.Size() <= maxSize {
		return false
	}
	return os.Rename(path, path+".1") == nil
}

// rotateGodpackLog keeps the listener stdout log bounded (50 MB → .1).
func rotateGodpackLog() {
	rotateLogFile(dataFile(".godpack.log"), 50<<20) // Р3.2
}

// startInterpWorker clears the stale queue and starts the worker goroutine.
// Called from listen() (the only always-running process; flock guarantees
// there is only one listener).
func startInterpWorker() {
	os.Remove(interpQueuePath)
	os.Remove(interpQueueBusy)

	//: retention статистики + ротация listener-лога
	if removed := cleanupInterpLogs(interpLogDir(), interpLogRetentionDays, time.Now()); removed > 0 {
		logDebug("interp: cleaned up %d stale stats files", removed)
	}
	rotateGodpackLog()

	// Worker запускается всегда: /interp on|off из web/Telegram должен
	// применяться без рестарта listener'а. При disabled он просто не берёт
	// элементы из очереди.
	go interpWorkerLoop()
	go interpKeepAliveLoop()
}

// interpKeepAliveLoop keeps the model warm: a tiny request every few minutes
// re-arms ollama's keep_alive. Without it the model unloads after idle and the
// next interpretation pays a ~1.3–2.4 s cold load, which exceeds max_wait_ms —
// worse, the aborted request cancels the load, so the model never warms up at
// all (verified live 2026-08-19). The ping result is discarded.
func interpKeepAliveLoop() {
	interpWarmupOnce(currentConfig()) // сразу после старта listener'а — прогреть модель
	ticker := time.NewTicker(interpKeepAliveEvery)
	defer ticker.Stop()
	for range ticker.C {
		interpWarmupOnce(currentConfig())
	}
}

// interpWarmupOnce warms the model with a tiny request; the result is
// discarded. Used by the keep-alive loop and right after /interp on (the
// toggle may happen after a long idle, when the model was unloaded).
// No-op while the interpreter is disabled.
func interpWarmupOnce(cfg *Config) {
	if cfg == nil || !cfg.Interpreter.Enabled {
		return
	}
	if _, err := interpretHook(cfg, "keepalive", 15*time.Second); err != nil {
		logDebug("interp: warmup ping failed: %v", err)
	}
}

func interpWorkerLoop() {
	st := &interpStats{}
	lastStats := time.Now()
	for {
		cfg := currentConfig()
		for _, item := range drainInterpQueue() {
			if cfg == nil || !cfg.Interpreter.Enabled {
				continue
			}
			processInterpItem(cfg, item, st)
			// Периодическая сводка: каждые N элементов или каждые 5 минут —
			// для оценки средней/пиковой задержки потока.
			if st.Items%interpStatsItemEvery == 0 || time.Since(lastStats) >= interpStatsEvery {
				logDebug("interp: stats %s", st.Snapshot())
				lastStats = time.Now()
			}
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func processInterpItem(cfg *Config, item interpItem, st *interpStats) {
	t0 := time.Now()
	queueMs := t0.UnixMilli() - item.TS*1000
	if queueMs > interpStaleAfter*1000 {
		logDebug("interp: stale item dropped session=%s age_ms=%d", item.Session, queueMs)
		return
	}
	ic := effectiveInterpreterConfig(cfg)
	note := ""
	dropped := false
	var interpErr error
	interpT0 := time.Now()
	if interpTriggerEnabled(cfg, interpTriggerForItem(item.Type)) {
		note, interpErr = interpretHook(cfg, item.Prompt, time.Duration(ic.MaxWaitMs)*time.Millisecond)
		// Повтор только при БЫСТРОЙ ошибке (< 300 мс: connection refused, EOF).
		// При медленном таймауте модель работает — брошенный запрос продолжает
		// генерироваться в ollama, и повтор встал бы за ним в очередь, давая
		// гарантированный второй таймаут (анализ 2026-08-21: interp_ms=2003).
		if interpErr != nil && time.Since(interpT0) < 300*time.Millisecond {
			note, interpErr = interpretHook(cfg, item.Prompt, time.Duration(ic.MaxWaitMs)*time.Millisecond)
			if interpErr == nil {
				logDebug("interp: fast-fail retry succeeded session=%s", item.Session)
			}
		}
	}
	interpMs := time.Since(interpT0).Milliseconds()
	if interpErr != nil {
		dropped = true
		logDebug("interp: note dropped session=%s: %v", item.Session, interpErr)
	}
	message := item.Message
	trimmed := strings.TrimSpace(note)
	if !dropped && trimmed != "" {
		message = prependInterpNote(item.Message, trimmed)
		// U2: 💭-заметка видна в web-таймлайне, даже если Telegram
		// выключен/недоступен. Связь с конкретным tool — по времени/trigger.
		appendSessionEvent(item.Session, eventlog.Event{
			Source: eventlog.SourceSystem,
			Type:   eventlog.TypeAssistantNote,
			Role:   eventlog.RoleAssistant,
			Text:   "💭 " + trimmed,
			Meta:   map[string]any{"kind": "interp", "trigger": item.Type},
		})
	}

	emitPin(pins.Event{Pin: "in.interp.note", Session: item.Session, Source: "interp",
		Payload: map[string]any{
			"trigger": item.Type,
			"text":    pinText(trimmed, 200),
			"dropped": dropped,
		}})

	var msgID int64
	var sendErr error
	switch item.Type {
	case "pretool":
		msgID, sendErr = sendInterpPretool(cfg, item, message, trimmed)
	case "assistant_text":
		sendErr = sendNotify(cfg, item.ChatID, item.ThreadID, message)
	}

	delayMs := time.Since(t0).Milliseconds() + queueMs
	st.Add(delayMs, dropped, trimmed != "")
	logDebug("interp: done type=%s session=%s msgID=%d delay_ms=%d queue_ms=%d interp_ms=%d note_len=%d dropped=%v send_err=%v",
		item.Type, item.Session, msgID, delayMs, queueMs, interpMs, len([]rune(trimmed)), dropped, sendErr)

	// Накопление статистики для аналитики: JSONL-файл дня.
	rec := interpStatRecord{
		TS: time.Now(), Session: item.Session, Type: item.Type,
		Model: effectiveInterpreterConfig(cfg).Model, PromptID: interpPromptID,
		InterpMs: interpMs, QueueMs: queueMs, DelayMs: delayMs,
		NoteLen: len([]rune(trimmed)), Dropped: dropped,
		Note: trimmed, Payload: truncateString(item.Prompt, interpPayloadMaxLen),
	}
	if dropped && interpErr != nil {
		rec.DropReason = truncateString(interpErr.Error(), 200)
	}
	if err := appendInterpStatTo(interpLogDir(), rec, rec.TS); err != nil {
		logDebug("interp: stat append failed: %v", err)
	}
}

// sendInterpPretool sends the 🔧 message (with note, if any) and maintains the
// same bookkeeping the hook used to do: cacheFile (dup check), msgIDFile (for
// PostToolUse edit), note-cache (so PostToolUse edit re-prepends the note).
// Returns the sent msgID (0 if duplicate or failed).
func sendInterpPretool(cfg *Config, item interpItem, message, note string) (int64, error) {
	// D3: cache/msgID живут в per-session run-dir, а не в
	// os.TempDir — контейнерный хук читает тот же смонтированный каталог.
	cacheFile := paths.RunFileFor(item.Session, "godpack-cache-"+item.Session)
	msgIDFile := paths.RunFileFor(item.Session, "godpack-msgid-"+item.Session)

	// Аудит beta r2 (CWE-59): cache/msgID живут в container-writable
	// gp-home — чтение/запись только regular-файлов (симлинк на
	// host-файл дал бы утечку содержимого в TG или его порчу).
	if fi, err := os.Lstat(cacheFile); err == nil && fi.Mode()&os.ModeSymlink != 0 {
		logDebug("interp: %s — symlink, пропуск (CWE-59)", cacheFile)
		return 0, nil
	}
	if fi, err := os.Lstat(msgIDFile); err == nil && fi.Mode()&os.ModeSymlink != 0 {
		logDebug("interp: %s — symlink, пропуск (CWE-59)", msgIDFile)
		return 0, nil
	}
	// Dup check — worker processes items sequentially, so this is race-free.
	if lastSent, err := os.ReadFile(cacheFile); err == nil {
		if strings.TrimSpace(string(lastSent)) == strings.TrimSpace(item.Message) {
			logDebug("interp: pretool duplicate, skipping session=%s", item.Session)
			return 0, nil
		}
	}

	msgID, err := sendMessageGetID(cfg, item.ChatID, item.ThreadID, message)
	if err != nil || msgID <= 0 {
		return 0, err
	}
	os.WriteFile(cacheFile, []byte(item.Message), 0600)
	os.WriteFile(msgIDFile, []byte(strconv.FormatInt(msgID, 10)), 0600)
	if note != "" {
		os.WriteFile(interpNoteFile(item.Session, msgID), []byte(note), 0600)
	}
	return msgID, nil
}
