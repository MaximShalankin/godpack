package hooks

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/MaximShalankin/godpack/internal/automation"
	"github.com/MaximShalankin/godpack/internal/canon"
	tconfig "github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/eventlog"
	"github.com/MaximShalankin/godpack/internal/features"
	"github.com/MaximShalankin/godpack/internal/harness/claudecode"
	"github.com/MaximShalankin/godpack/internal/inbox"
	"github.com/MaximShalankin/godpack/internal/instances"
	"github.com/MaximShalankin/godpack/internal/interp"
	"github.com/MaximShalankin/godpack/internal/paths"
	"github.com/MaximShalankin/godpack/internal/sessions"
	"github.com/MaximShalankin/godpack/internal/telegram"
	"github.com/MaximShalankin/godpack/internal/vault"
)

// Spec + Table — единая точка правды «событие Claude → CLI-команда
// godpack → хендлер» (Р4.1): из неё строится и инсталляция хуков в
// settings.json (godpackHookSpecs в cmd_install.go), и CLI-диспетчер
// (cmd_table.go). Добавить событие = одна строка здесь.
type Spec struct {
	Event   string // имя события Claude (ключ в settings.json hooks)
	CLI     string // подкоманда godpack, прописываемая в settings.json
	Handler func() error
}

var Table = []Spec{
	{"Stop", "hook", HandleHook},
	{"Notification", "hook-notification", HandleNotificationHook},
	{"PermissionRequest", "hook-permission", HandlePermissionHook},
	{"PostToolUse", "hook-output", HandleOutputHook},
	{"PreToolUse", "hook-output", HandleOutputHook},
	{"UserPromptSubmit", "hook-prompt", HandlePromptHook},
	{"SessionStart", "hook-sessionstart", HandleSessionStartHook},
}

// LogPromptMirror пишет audit-строку в ~/.godpack.log из процесса хука.
// Текст prompt не логируем — только источник, сессию и длину. Listener
// пишет в тот же файл через launchd stdout; O_APPEND делает однострочные
// записи достаточно атомарными.
func LogPromptMirror(source eventlog.Source, session string, chatID, topicID int64, textLen int, err error) {
	home, errHome := os.UserHomeDir()
	if errHome != nil {
		return
	}
	f, errOpen := os.OpenFile(filepath.Join(home, ".godpack.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if errOpen != nil {
		return
	}
	defer f.Close()
	status := "ok"
	errText := ""
	if err != nil {
		status = "error"
		errText = fmt.Sprintf(" error=%q", TextPreview(err.Error(), 200))
	}
	fmt.Fprintf(f, "[prompt-mirror] source=%s session=%q chat=%d topic=%d text_len=%d status=%s%s\n",
		source, session, chatID, topicID, textLen, status, errText)
}

// askUserDoneMarkerPath returns the path to the done-marker file for AskUserQuestion completion.
// Written by hook-output (PostToolUse), read + deleted by hook-permission wait loop.
// See /.
func askUserDoneMarkerPath(sessionName string) string {
	//: per-session каталог координации (в контейнере —
	// gp-home, смонтированный тем же путём; host — ~/.godpack-run).
	return paths.RunFileFor(sessionName, "godpack-askuser-done-"+sessionName)
}

// writeAskUserDoneMarker creates the done-marker file, signaling that AskUserQuestion completed.
func writeAskUserDoneMarker(sessionName string) error {
	if err := paths.EnsureRunDir(sessionName); err != nil {
		return err
	}
	return os.WriteFile(askUserDoneMarkerPath(sessionName), []byte(strconv.FormatInt(time.Now().Unix(), 10)), 0600)
}

// AskUserDoneMarkerExists reports whether the done-marker is currently present.
func AskUserDoneMarkerExists(sessionName string) bool {
	_, err := os.Stat(askUserDoneMarkerPath(sessionName))
	return err == nil
}

// GetBackendPrefix returns a formatted prefix for Telegram messages containing the LLM backend name and its current mode emoji (e.g., "[qwen 🔴] ") if available. 🔴 — inside a peak window, 🟢 — normal mode.
func GetBackendPrefix(cfg *tconfig.Config, shortName string, now time.Time) string {
	if cfg == nil {
		return ""
	}
	name := cfg.DefaultBackend
	if info, ok := cfg.Sessions[shortName]; ok && info != nil && info.Backend != "" {
		name = info.Backend
	}
	if name == "" || !tconfig.BackendKnown(cfg, name) {
		return ""
	}
	return "[" + name + " " + backendPeakEmoji(cfg, name, now) + "] "
}

// buildAnswerHeader builds the first line of a Telegram answer message:
// "✅ [glm 🟢] godpack", plus a peak status suffix when the effective backend
// has peak windows configured, e.g.
// "✅ [glm 🔴] godpack (пик, 1ч 55м до конца)". Single shared helper for both
// answer callsites (see) so the format cannot drift.
func buildAnswerHeader(cfg *tconfig.Config, sessionName string, now time.Time) string {
	return buildAnswerHeaderWith(cfg, sessionName, now, "✅")
}

// buildAnswerHeaderWith is buildAnswerHeader with a configurable lead emoji.
// ✅ — финальные ответы (Stop), 💡 — промежуточные assistant text (:
// раньше обе шапки были ✅ и сообщения невозможно было отличить).
func buildAnswerHeaderWith(cfg *tconfig.Config, sessionName string, now time.Time, emoji string) string {
	header := emoji + " " + GetBackendPrefix(cfg, sessionName, now) + sessionName
	if status := getPeakStatus(cfg, sessionName, now); status != "" {
		header += " (" + status + ")"
	}
	return header
}

// getMapKeys returns keys of a map[string]interface{}
func getMapKeys(m map[string]interface{}) []string {
	var keys []string
	for k := range m {
		keys = append(keys, k)
	}
	return keys
}

// TranscriptEntry / TranscriptMessage / ContentBlock — в types.go.

// ReadLastNLines reads the last N lines from a file efficiently
// Returns lines in reverse order (last line first) for convenience
func ReadLastNLines(filePath string, n int) ([]string, error) {
	file, err := os.Open(filePath)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	// First, check file size - if small, read all
	stat, err := file.Stat()
	if err != nil {
		return nil, err
	}
	size := stat.Size()

	// For files smaller than 1MB, just read all lines
	if size < 1024*1024 {
		scanner := bufio.NewScanner(file)
		buf := make([]byte, 0, 64*1024)
		scanner.Buffer(buf, 10*1024*1024)

		var allLines []string
		for scanner.Scan() {
			allLines = append(allLines, scanner.Text())
		}
		// Return last n lines in reverse
		start := 0
		if len(allLines) > n {
			start = len(allLines) - n
		}
		result := allLines[start:]
		// Reverse for convenience
		for i, j := 0, len(result)-1; i < j; i, j = i+1, j-1 {
			result[i], result[j] = result[j], result[i]
		}
		return result, nil
	}

	// For large files, read backwards from end
	// Seek to end and read in chunks
	const chunkSize = 64 * 1024 // 64KB chunks
	var lines []string
	var offset = size
	var partialLine string

	for offset > 0 && len(lines) < n {
		readSize := int64(chunkSize)
		if offset < readSize {
			readSize = offset
		}
		offset -= readSize

		buf := make([]byte, readSize)
		if _, err := file.ReadAt(buf, offset); err != nil {
			return nil, err
		}

		// Split by newline and process in reverse
		chunkStr := string(buf)
		if partialLine != "" {
			chunkStr += partialLine
			partialLine = ""
		}

		// Find all newlines in this chunk
		var chunkLines []string
		for i := len(chunkStr) - 1; i >= 0; i-- {
			if chunkStr[i] == '\n' {
				if i+1 < len(chunkStr) {
					line := chunkStr[i+1:]
					if line != "" {
						chunkLines = append(chunkLines, line)
					}
				}
				chunkStr = chunkStr[:i]
			}
		}

		// Add any partial line at the beginning
		if chunkStr != "" {
			partialLine = chunkStr
		}

		// Add lines from this chunk (they're already reversed)
		lines = append(lines, chunkLines...)
	}

	// Handle the final partial line at the start of file
	if partialLine != "" {
		lines = append(lines, partialLine)
	}

	// Trim to n lines
	if len(lines) > n {
		lines = lines[:n]
	}

	return lines, nil
}

// readLastEntries reads and parses the last N transcript entries
func readLastEntries(transcriptPath string, n int) ([]TranscriptEntry, error) {
	lines, err := ReadLastNLines(transcriptPath, n*2) // Read extra to account for non-matching entries
	if err != nil {
		return nil, err
	}

	var entries []TranscriptEntry
	// Process in reverse (last line first) until we have enough
	for i := len(lines) - 1; i >= 0; i-- {
		var entry TranscriptEntry
		if err := json.Unmarshal([]byte(lines[i]), &entry); err == nil {
			entries = append(entries, entry)
			if len(entries) >= n {
				break
			}
		}
	}
	return entries, nil
}

// FindTranscriptPath — поиск транскрипта по cwd: Claude-специфика (layout
// ~/.claude/projects) живёт в internal/harness/claudecode;
// здесь — точка входа для хуков и шим main (actions/errorwatch).
func FindTranscriptPath(cwd string) string {
	return claudecode.FindTranscriptPath(cwd)
}

// sendTelegramOutFiles scans workDir/telegram_out/ for new files and sends them
// to the Telegram topic. Images (PNG/JPEG) go as photos, MP4/MOV as inline
// videos, everything else as documents. Successfully sent files
// are renamed to .sent to prevent re-sending.
func sendTelegramOutFiles(config *tconfig.Config, workDir string, groupID int64, topicID int64) {
	if workDir == "" {
		return
	}
	outDir := filepath.Join(workDir, "telegram_out")
	entries, err := os.ReadDir(outDir)
	if err != nil {
		return // Directory doesn't exist or can't be read — silently skip
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		// Аудит beta r2 (CWE-59): симлинк в telegram_out указывал бы
		// host-чтение (media-провайдер) на произвольный файл хоста —
		// пропускаем. Основная граница — validateHostMediaPath на host.
		if entry.Type()&os.ModeSymlink != 0 {
			logDebug("telegram-out: %s — symlink, пропуск (CWE-59)", entry.Name())
			continue
		}
		name := entry.Name()
		// .sent — отправлено; .sent-fail — перманентная ошибка отправки
		// (: без маркера перманентный фейл пересылался каждым хуком
		// годами — шторм 429 у Telegram).
		if strings.HasSuffix(name, ".sent") || strings.HasSuffix(name, ".sent-fail") {
			continue
		}
		filePath := filepath.Join(outDir, name)
		//: файл с тем же содержимым уже отправляли (<name>.sent
		// существует и совпадает) — повторно не шлём, только помечаем.
		// Класс ошибки: агент копирует тот же файл в telegram_out/ повторно
		// (ретраи, пакетные прогоны) — раньше каждая копия улетала в Telegram
		// (2026-10-31: дубли cells_now.jpg, 06_…, 09_…, 10_…).
		if unchangedSinceSent(filePath) {
			logDebug("telegram-out: %s unchanged since last send, skipping", name)
			if err := os.Rename(filePath, filePath+".sent"); err != nil {
				logDebug("telegram-out: failed to rename %s to .sent: %v", name, err)
			}
			continue
		}
		kind := telegramOutKind(filePath)
		logDebug("telegram-out: sending file: %s", name)
		fileErr := NotifyMedia(config, groupID, topicID, kind, filePath, "")
		if fileErr != nil && kind == "photo" && isPhotoInvalidDimensions(fileErr) {
			//: канвас-скриншот, прошедший пред-проверку габаритов
			// мимо (лимиты меняются), — один повтор как document.
			logDebug("telegram-out: %s: %v — повтор как document", name, fileErr)
			fileErr = NotifyMedia(config, groupID, topicID, "document", filePath, "")
		}
		if fileErr != nil {
			switch {
			case isRateLimitError(fileErr):
				// 429 добивает лимит на всех — остаток пачки не трогаем до
				// следующего хука (иначе волна 429 по каждому файлу).
				logDebug("telegram-out: %s: rate-limit, скан остановлен: %v", name, fileErr)
				return
			case isPermanentMediaError(fileErr):
				logDebug("telegram-out: %s: перманентная ошибка, маркер .sent-fail: %v", name, fileErr)
				if err := os.Rename(filePath, filePath+".sent-fail"); err != nil {
					logDebug("telegram-out: failed to rename %s to .sent-fail: %v", name, err)
				}
			default:
				logDebug("telegram-out: failed to send %s: %v", name, fileErr)
			}
			continue
		}
		if err := os.Rename(filePath, filePath+".sent"); err != nil {
			logDebug("telegram-out: failed to rename %s to .sent: %v", name, err)
		}
	}
}

// Классификация ошибок отправки. Текстовый контракт Telegram
// Bot API через цепочку pins/bus — по токенам, не по точной строке.

// isRateLimitError — 429 (retry-бюджет транспорта уже исчерпан на входе).
func isRateLimitError(err error) bool {
	return strings.Contains(err.Error(), "Too Many Requests")
}

// isPhotoInvalidDimensions — Telegram отклонил photo по габаритам.
func isPhotoInvalidDimensions(err error) bool {
	return strings.Contains(err.Error(), "PHOTO_INVALID_DIMENSIONS")
}

// isPermanentMediaError — перманентные ошибки МЕДИА (повтор не поможет):
// повторять при них бессмысленно, файл снимается с очереди маркером.
// Сознательно НЕ ловим общий "Bad Request" (chat not found и т.п. — это
// сломанная конфигурация чата, файлы должны дождаться починки).
func isPermanentMediaError(err error) bool {
	s := err.Error()
	for _, token := range []string{
		"PHOTO_INVALID_DIMENSIONS", "IMAGE_PROCESS_FAILED",
		"wrong file identifier", "Wrong file", "invalid file",
		"FILE_TOO_BIG", "file is too big",
		"MEDIA_EMPTY", "media_empty",
	} {
		if strings.Contains(s, token) {
			return true
		}
	}
	return false
}

// telegramOutKind классифицирует файл telegram_out/: photo (ватсап-совместимые
// PNG/JPEG в габаритных лимитах Bot API —), video (MP4/MOV — инлайн
// через sendVideo) или document (всё остальное).
func telegramOutKind(filePath string) string {
	switch {
	case telegram.IsValidImage(filePath) == nil && telegram.PhotoWithinLimits(filePath):
		return "photo"
	case telegram.IsValidVideo(filePath) == nil:
		return "video"
	default:
		return "document"
	}
}

// unchangedSinceSent — true, если рядом есть <path>.sent с тем же
// содержимым (байт-в-байт): повторная отправка такого файла бессмысленна
// . Ошибки чтения → false (шлём, как раньше).
func unchangedSinceSent(filePath string) bool {
	sentData, err := os.ReadFile(filePath + ".sent")
	if err != nil {
		return false
	}
	curData, err := os.ReadFile(filePath)
	if err != nil {
		return false
	}
	return bytes.Equal(curData, sentData)
}

func HandleHook() error {
	config, err := loadConfig()
	if err != nil {
		logDebug("hook: no config")
		return nil
	}

	// Read hook data from stdin
	var hookData HookData
	decoder := json.NewDecoder(os.Stdin)
	if err := decoder.Decode(&hookData); err != nil {
		logDebug("hook: decode error: %v", err)
		return nil
	}

	logDebug("hook: cwd=%s transcript=%s session=%s", hookData.Cwd, hookData.TranscriptPath, hookData.SessionID)

	// Resolve session: tmux-pane identity first, cwd fallback.
	sessionName, topicID, found := resolveSession(config, hookData.Cwd)
	//: Stop-скан с задержкой — транскрипт может дописаться
	// после хука; учёт не зависит от Telegram-настроек.
	usageTranscript := hookData.TranscriptPath
	if usageTranscript == "" {
		usageTranscript = FindTranscriptPath(hookData.Cwd)
	}
	enqueueUsageCheck(sessionName, hookData.Cwd, usageTranscript, "Stop", 1500*time.Millisecond)
	if !found || sessionName == "" {
		logDebug("hook: no session found for cwd=%s", hookData.Cwd)
		return nil
	}
	// C: точный transcript_path сессии — /last и другие читатели
	// не должны угадывать транскрипт по cwd (общий каталог у двух сессий).
	if err := WriteTranscriptPointer(sessionName, hookData.TranscriptPath); err != nil {
		logDebug("hook: transcript pointer: %v", err)
	}
	//: turn_end идёт в пины независимо от Telegram-настроек.
	emitAgentEvent(config, &hookData, sessionName, "turn_end", nil)
	if config.GroupID == 0 {
		return nil
	}

	//: Claude finished responding — clear the busy marker for the
	// automation engine. Must happen BEFORE every early return below
	// (no-transcript, no-text, fingerprint-dup), and is local (no network), so
	// it is reliable even when Telegram is unreachable.
	automation.ClearBusy(sessionName)

	logDebug("hook: session=%s topic=%d", sessionName, topicID)

	// Check if we've already sent a stop message for this transcript
	// Use a marker file with the transcript modification time
	stopMarkerFile := filepath.Join("/tmp", "godpack-stop-"+sessionName)
	transcriptPath := hookData.TranscriptPath
	if transcriptPath == "" {
		transcriptPath = FindTranscriptPath(hookData.Cwd)
	}
	// Also verify the transcript file exists - hookData.TranscriptPath may be stale
	if transcriptPath != "" {
		if _, err := os.Stat(transcriptPath); os.IsNotExist(err) {
			fmt.Fprintf(os.Stderr, "hook-stop: transcript file does not exist, trying FindTranscriptPath\n")
			transcriptPath = FindTranscriptPath(hookData.Cwd)
		}
	}

	// Read last message from transcript
	// Use retry mechanism because transcript may still be writing (tool_use -> thinking -> text)
	markerData, _ := os.ReadFile(stopMarkerFile)
	markerFP := string(markerData)

	lastMessage, messageFingerprint, assistantIdx, matchedMarker, sawStale := waitFreshFinalMessage(transcriptPath, markerFP)
	if lastMessage == "" {
		if matchedMarker {
			logDebug("hook-stop: already sent this message (fingerprint still matches after retries), skipping")
		}
		if sawStale {
			logDebug("hook-stop: only stale (pre-last-user) text seen after retries — NOT sending the penultimate message")
		}
		return nil
	}

	//: финальный ответ пишем в event log независимо от Telegram.
	// Unique по fp защищает от повторного Stop для того же сообщения.
	appendSessionEventUnique(sessionName, eventlog.Event{
		Source: eventlog.SourceHook,
		Type:   eventlog.TypeAssistantMessage,
		Role:   eventlog.RoleAssistant,
		Text:   lastMessage,
		FP:     messageFingerprint,
		Meta:   map[string]any{"final": true, "assistant_idx": assistantIdx},
	})
	if !config.Enabled {
		return nil
	}

	// Clear the cache so future PostToolUse hooks don't think this message was sent
	os.Remove(toolCacheFile(sessionName))
	os.Remove(toolMsgIDFile(sessionName))

	// Always send the Stop message (final result)
	logDebug("hook-stop: SENDING message session=%s lastMessage_len=%d", sessionName, len(lastMessage))
	logDebug("hook-stop: config.GroupID=%d topicID=%d", config.GroupID, topicID)
	messageText := fmt.Sprintf("%s\n\n%s", buildAnswerHeader(config, sessionName, time.Now()), lastMessage)
	logDebug("hook-stop: message_text_len=%d first_100chars=%q", len(messageText), TruncateString(messageText, 100))
	//: финальный ответ уходит через персистентную очередь
	// listener'а — hook не ждёт Telegram и не спит в retry_after.
	sendErr := NotifyAsync(config, config.GroupID, topicID, messageText, messageFingerprint)
	logDebug("hook-stop: telegram.SendMessageAsync result: %v", sendErr)
	//: зеркало финального ответа в MM-канал сессии.
	NotifySessionMM(config, sessionName, messageText)

	// Update the stop marker with message fingerprint for deduplication
	if sendErr == nil {
		os.WriteFile(stopMarkerFile, []byte(messageFingerprint), 0600)
		logDebug("hook-stop: updated stop marker with fingerprint: %s", messageFingerprint)
	}

	// Scan telegram_out/ and send any files to the Telegram topic (fallback — PostToolUse is the primary sender)
	sendTelegramOutFiles(config, hookData.Cwd, config.GroupID, topicID)

	return sendErr
}

// stopHookRetries / stopHookRetryDelay — бюджет ожидания свежего финала
// (переменные, чтобы тесты не жгли секунды).
var stopHookRetries = 10
var stopHookRetryDelay = 500 * time.Millisecond

// waitFreshFinalMessage читает последний assistant-текст транскрипта с
// ретраями: пропускает незавершённые записи (tool_use/thinking), текст,
// совпадающий с уже отправленным stop-маркером, И текст, который СТАРШЕ
// последнего user-сообщения. Два наблюдения 2026-10-31: (один
// проект — Stop пришёл до записи нового текста, хук увидел вчерашний idx=21
// = маркеру и молча вышел; финал дошёл только через /last) иb
// (другой проект — хук прочитал транскрипт во время его перезаписи и отправил ПРЕДпоследнее
// сообщение; ts-гейт («ответ не может быть старше вопроса») ловит оба
// сценария даже при рваном снапшоте файла).
// Возвращает (text, fingerprint, assistantIdx, matchedMarker, sawStale);
// text == "" — свежего финала нет; matchedMarker — видели только уже
// отправленный текст (дубль Stop); sawStale — видели текст старше последнего
// user-сообщения (не отправляем: неверное сообщение хуже отсутствующего).
func waitFreshFinalMessage(transcriptPath, markerFP string) (string, string, int, bool, bool) {
	if transcriptPath == "" {
		fmt.Fprintf(os.Stderr, "hook-stop: could not find transcript\n")
		return "", "", 0, false, false
	}
	fmt.Fprintf(os.Stderr, "hook-stop: reading transcript from %s\n", transcriptPath)
	matchedMarker := false
	sawStale := false
	for retry := 0; retry < stopHookRetries; retry++ {
		if retry > 0 {
			fmt.Fprintf(os.Stderr, "hook-stop: retry %d/%d, waiting %s for text message...\n", retry, stopHookRetries, stopHookRetryDelay)
			time.Sleep(stopHookRetryDelay)
		}

		// Check if the last assistant entry is incomplete (tool_use or thinking)
		if hasPendingToolUse(transcriptPath) {
			fmt.Fprintf(os.Stderr, "hook-stop: pending tool_use detected, waiting...\n")
			continue
		}
		if hasPendingThinking(transcriptPath) {
			fmt.Fprintf(os.Stderr, "hook-stop: pending thinking detected, waiting...\n")
			continue
		}

		msg, msgTS, userTS := transcriptTiming(transcriptPath, true)
		if msg == "" {
			continue
		}
		//b: текст старше последнего user-сообщения — транскрипт
		// отстаёт или прочитан рваным (перезапись). Ждём свежий.
		if !userTS.IsZero() && !msgTS.IsZero() && msgTS.Before(userTS) {
			sawStale = true
			fmt.Fprintf(os.Stderr, "hook-stop: last assistant text is stale (msg ts %s < last user ts %s), waiting (retry %d/%d)\n",
				msgTS.Format(time.RFC3339), userTS.Format(time.RFC3339), retry, stopHookRetries)
			continue
		}
		// Fingerprint = индекс assistant-сообщения + хэш.
		hash := sha256.Sum256([]byte(msg))
		idx := getAssistantMessageCount(transcriptPath)
		fp := fmt.Sprintf("%d:%x", idx, hash[:16])
		if markerFP != "" && fp == markerFP {
			matchedMarker = true
			fmt.Fprintf(os.Stderr, "hook-stop: fingerprint matches stop marker (idx=%d) — transcript may lag behind Stop, waiting (retry %d/%d)\n", idx, retry, stopHookRetries)
			continue
		}
		fmt.Fprintf(os.Stderr, "hook-stop: got text message len=%d on retry %d\n", len(msg), retry)
		return msg, fp, idx, matchedMarker, sawStale
	}
	fmt.Fprintf(os.Stderr, "hook-stop: no fresh text message after %d retries, skipping\n", stopHookRetries)
	return "", "", 0, matchedMarker, sawStale
}

// transcriptTiming — один проход по транскрипту: последний assistant-текст
// (с ts записи) и ts последнего user-сообщения с текстом. strict=true —
// семантика requireLastEntryText из GetLastAssistantMessage (пусто, если
// последняя assistant-запись без текста); strict=false —: отдать
// последний текст даже когда последняя запись — tool_use (путь 💡).
// Нужен ts-гейтамb/c: ответ не может быть старше вопроса.
func transcriptTiming(transcriptPath string, strict bool) (lastText string, lastTextTS, lastUserTS time.Time) {
	file, err := os.Open(transcriptPath)
	if err != nil {
		return "", time.Time{}, time.Time{}
	}
	defer file.Close()

	var lastAssistantHadText bool
	scanner := bufio.NewScanner(file)
	buf := make([]byte, 0, 64*1024)
	scanner.Buffer(buf, 10*1024*1024)

	for scanner.Scan() {
		var entry map[string]interface{}
		if err := json.Unmarshal(scanner.Bytes(), &entry); err != nil {
			continue
		}
		tsStr, _ := entry["timestamp"].(string)
		ts := sessions.ParseTranscriptTime(tsStr)
		switch entry["type"] {
		case "assistant":
			lastAssistantHadText = false
			if msg, ok := entry["message"].(map[string]interface{}); ok {
				if content, ok := msg["content"].([]interface{}); ok {
					for _, block := range content {
						if blockMap, ok := block.(map[string]interface{}); ok {
							if blockMap["type"] == "text" {
								if text, ok := blockMap["text"].(string); ok && text != "" {
									lastText = text
									lastTextTS = ts
									lastAssistantHadText = true
								}
							}
						}
					}
				}
			}
		case "user":
			if msg, ok := entry["message"].(map[string]interface{}); ok {
				switch content := msg["content"].(type) {
				case string:
					if content != "" {
						lastUserTS = ts
					}
				case []interface{}:
					for _, block := range content {
						if blockMap, ok := block.(map[string]interface{}); ok {
							if text, ok := blockMap["text"].(string); ok && text != "" {
								lastUserTS = ts
							}
						}
					}
				}
			}
		}
	}
	if strict && !lastAssistantHadText {
		return "", time.Time{}, lastUserTS
	}
	return lastText, lastTextTS, lastUserTS
}

// getAssistantMessageCount returns the number of assistant entries with text in the transcript
func getAssistantMessageCount(transcriptPath string) int {
	file, err := os.Open(transcriptPath)
	if err != nil {
		return 0
	}
	defer file.Close()

	count := 0
	scanner := bufio.NewScanner(file)
	buf := make([]byte, 0, 64*1024)
	scanner.Buffer(buf, 10*1024*1024)

	for scanner.Scan() {
		var entry map[string]interface{}
		if err := json.Unmarshal(scanner.Bytes(), &entry); err != nil {
			continue
		}
		if entry["type"] == "assistant" {
			if msg, ok := entry["message"].(map[string]interface{}); ok {
				if content, ok := msg["content"].([]interface{}); ok {
					for _, block := range content {
						if blockMap, ok := block.(map[string]interface{}); ok {
							if blockMap["type"] == "text" {
								if text, ok := blockMap["text"].(string); ok && text != "" {
									count++
									break
								}
							}
						}
					}
				}
			}
		}
	}
	return count
}

// GetLastAssistantMessage extracts the last text message from assistant.
// requireLastEntryText=true: return "" if the LAST assistant entry has no text
// (only tool_use) — защита от устаревшего текста для финалов/кэшей.
// requireLastEntryText=false: вернуть последний текст независимо от типа
// последней записи (: text и tool_use пишутся отдельными записями,
// иначе промежуточные тексты теряются; дубли отсекает дедупликация).
func GetLastAssistantMessage(transcriptPath string, requireLastEntryText bool) string {
	file, err := os.Open(transcriptPath)
	if err != nil {
		return ""
	}
	defer file.Close()

	var lastMessage string
	var allMessages []string
	var lastAssistantHadText bool
	scanner := bufio.NewScanner(file)
	buf := make([]byte, 0, 64*1024)
	scanner.Buffer(buf, 10*1024*1024)

	for scanner.Scan() {
		var entry map[string]interface{}
		if err := json.Unmarshal(scanner.Bytes(), &entry); err != nil {
			continue
		}

		// Process assistant entries
		if entry["type"] == "assistant" {
			// Reset flag for new assistant entry
			lastAssistantHadText = false

			if msg, ok := entry["message"].(map[string]interface{}); ok {
				if content, ok := msg["content"].([]interface{}); ok {
					for _, block := range content {
						if blockMap, ok := block.(map[string]interface{}); ok {
							if blockMap["type"] == "text" {
								if text, ok := blockMap["text"].(string); ok && text != "" {
									lastMessage = text
									allMessages = append(allMessages, text)
									lastAssistantHadText = true
								}
							}
						}
					}
				}
			}
		}
	}

	// Debug: log what we found
	fmt.Fprintf(os.Stderr, "GetLastAssistantMessage: found %d messages, last_len=%d, lastAssistantHadText=%v\n", len(allMessages), len(lastMessage), lastAssistantHadText)
	if len(allMessages) > 0 {
		for i, msg := range allMessages {
			fmt.Fprintf(os.Stderr, "  msg[%d]: %q\n", i, TruncateString(msg, 100))
		}
	}

	//: транскрипт Claude Code 2.x пишет text и tool_use ОТДЕЛЬНЫМИ
	// записями; на момент PostToolUse последняя запись — tool_use без текста.
	// Для assistant-text пути (requireLastEntryText=false) отдаём последний
	// текст несмотря на это; повторные отправки отсекает fingerprint-
	// дедупликация в sendAssistantTextIfNeeded.
	if requireLastEntryText && !lastAssistantHadText && lastMessage != "" {
		fmt.Fprintf(os.Stderr, "GetLastAssistantMessage: last assistant entry had no text, returning empty\n")
		return ""
	}

	return lastMessage
}

// getLastMessageFromTmux attempts to extract the last Claude response from tmux pane.
// This is a fallback when transcript is not available or empty.
func getLastMessageFromTmux(sessionName string) string {
	tmuxName := "claude-" + sessionName

	// Capture last 200 lines from tmux pane (increased for longer responses)
	cmd := exec.Command("tmux", "capture-pane", "-t", tmuxName, "-p", "-S", "-200")
	output, err := cmd.Output()
	if err != nil {
		fmt.Fprintf(os.Stderr, "getLastMessageFromTmux: capture-pane failed: %v\n", err)
		return ""
	}

	lines := strings.Split(string(output), "\n")
	if len(lines) == 0 {
		return ""
	}

	// Find all "❯" prompts (Claude's input markers)
	// The response is everything AFTER the second-to-last "❯" until the last "❯"
	var promptIndices []int
	for i, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), "❯") {
			promptIndices = append(promptIndices, i)
		}
	}

	var responseLines []string

	if len(promptIndices) >= 2 {
		// We have at least 2 prompts - response is between second-to-last and last prompt
		startIdx := promptIndices[len(promptIndices)-2] + 1
		endIdx := promptIndices[len(promptIndices)-1]
		for j := startIdx; j < endIdx; j++ {
			line := strings.TrimSpace(lines[j])
			if line != "" && !strings.HasPrefix(line, "❯") {
				responseLines = append(responseLines, line)
			}
		}
	} else if len(promptIndices) == 1 {
		// Only one prompt - response is after it
		for j := promptIndices[0] + 1; j < len(lines); j++ {
			line := strings.TrimSpace(lines[j])
			if line != "" && !strings.HasPrefix(line, "❯") {
				responseLines = append(responseLines, line)
			}
		}
	} else {
		// No prompts found - try to extract meaningful content
		// Skip empty lines and common noise patterns
		for _, line := range lines {
			trimmed := strings.TrimSpace(line)
			if trimmed == "" {
				continue
			}
			// Skip UI elements
			if strings.Contains(trimmed, "───") ||
				strings.Contains(trimmed, "Tips for getting started") ||
				strings.Contains(trimmed, "Recent activity") ||
				strings.Contains(trimmed, "Welcome") ||
				strings.HasPrefix(trimmed, "│") {
				continue
			}
			responseLines = append(responseLines, trimmed)
		}
	}

	if len(responseLines) > 0 {
		response := strings.Join(responseLines, "\n")
		// Limit length to avoid Telegram limits
		if len(response) > 3000 {
			response = response[:2997] + "..."
		}
		fmt.Fprintf(os.Stderr, "getLastMessageFromTmux: extracted %d chars from tmux (prompts=%d)\n", len(response), len(promptIndices))
		return response
	}

	fmt.Fprintf(os.Stderr, "getLastMessageFromTmux: no valid response found in tmux output\n")
	return ""
}

// getLastToolResult extracts the most recent tool output from transcript
func getLastToolResult(transcriptPath string) string {
	file, err := os.Open(transcriptPath)
	if err != nil {
		return ""
	}
	defer file.Close()

	var lastResult string
	scanner := bufio.NewScanner(file)
	buf := make([]byte, 0, 64*1024)
	scanner.Buffer(buf, 10*1024*1024)

	for scanner.Scan() {
		var entry TranscriptEntry
		if err := json.Unmarshal(scanner.Bytes(), &entry); err != nil {
			continue
		}
		if entry.Type == "user" && entry.Message != nil {
			for _, block := range entry.Message.Content {
				if block.Type == "tool_result" && block.Content != "" {
					lastResult = block.Content
				}
			}
		}
	}
	return lastResult
}

// hasPendingToolUse checks if the last assistant entry has a tool_use (incomplete)
func hasPendingToolUse(transcriptPath string) bool {
	file, err := os.Open(transcriptPath)
	if err != nil {
		return false
	}
	defer file.Close()

	scanner := bufio.NewScanner(file)
	buf := make([]byte, 0, 64*1024)
	scanner.Buffer(buf, 10*1024*1024)

	var lastAssistantEntry TranscriptEntry
	for scanner.Scan() {
		var entry TranscriptEntry
		if err := json.Unmarshal(scanner.Bytes(), &entry); err != nil {
			continue
		}
		if entry.Type == "assistant" {
			lastAssistantEntry = entry
		}
	}

	if lastAssistantEntry.Message != nil {
		for _, block := range lastAssistantEntry.Message.Content {
			if block.Type == "tool_use" {
				return true
			}
		}
	}
	return false
}

// hasPendingThinking checks if the last assistant entry has thinking (incomplete)
func hasPendingThinking(transcriptPath string) bool {
	file, err := os.Open(transcriptPath)
	if err != nil {
		return false
	}
	defer file.Close()

	scanner := bufio.NewScanner(file)
	buf := make([]byte, 0, 64*1024)
	scanner.Buffer(buf, 10*1024*1024)

	var lastAssistantEntry TranscriptEntry
	for scanner.Scan() {
		var entry TranscriptEntry
		if err := json.Unmarshal(scanner.Bytes(), &entry); err != nil {
			continue
		}
		if entry.Type == "assistant" {
			lastAssistantEntry = entry
		}
	}

	if lastAssistantEntry.Message != nil {
		for _, block := range lastAssistantEntry.Message.Content {
			if block.Type == "thinking" {
				return true
			}
		}
	}
	return false
}

// HandleSessionStartHook —: stdout SessionStart-хука добавляется
// в контекст сессии (additionalContext), поэтому сводка о необработанных
// входящих гарантированно доходит до агента при каждом старте (механизм
// вместо правила «проверяй inbox при старте» в CLAUDE.md — фикс обратной
// связи 2026-09-22: 7 писем пролежали незамеченными). порция 3:
// тем же каноном идёт и канон-дайджест godpack — переживает компакцию и
// доезжает до всех Claude-сессий реестра, включая запущенные руками.
func HandleSessionStartHook() error {
	config, err := loadConfig()
	if err != nil {
		return nil
	}
	var hookData HookData
	if err := json.NewDecoder(os.Stdin).Decode(&hookData); err != nil {
		return nil // не наш формат — молча
	}
	sessionName, _, found := resolveSession(config, hookData.Cwd)
	if !found {
		return nil // сессия вне реестра — не трогаем
	}
	// C: привязываем сессию к её транскрипту (SessionStart знает
	// точный transcript_path; cwd-поиск при общем каталоге неоднозначен).
	if err := WriteTranscriptPointer(sessionName, hookData.TranscriptPath); err != nil {
		logDebug("hook-sessionstart: transcript pointer: %v", err)
	}
	emitAgentEvent(config, &hookData, sessionName, "session_start", nil)
	lines := sessionStartLines(config, &hookData, sessionName)
	if len(lines) == 0 {
		return nil
	}
	logDebug("hook-sessionstart: summary session=%s lines=%d", sessionName, len(lines))
	fmt.Println(strings.Join(lines, "\n"))
	return nil
}

// sessionStartLines — additionalContext SessionStart-хука: канон godpack
// (п3, первой строкой — как в withSessionPreamble) + сессионные
// сводки. Канон идемпотентен по смыслу и короткий: дедуп с преамбулой
// спавна не нужен (тикет).
func sessionStartLines(config *tconfig.Config, hookData *HookData, sessionName string) []string {
	info := config.Sessions[sessionName]
	// Канон — каждой сессии реестра: окружение godpack известно на каждом
	// старте/резюме, независимо от того, кто спавнил сессию.
	lines := []string{canon.Block}
	//: режим off подавляет inbox-сводку; lazy/force/queue печатают.
	// Локальная сводка не зависит от config.Enabled (S2).
	if info != nil && inbox.EffectiveMode(info) != inbox.ModeOff {
		if line := inbox.SummaryLine(info.Path); line != "" {
			lines = append(lines, line)
			if inbox.EffectiveMode(info) == inbox.ModeLazy {
				// маркер, чтобы первый UserPromptSubmit не вставил тот же
				// текст второй раз
				inbox.LazyShouldInject(sessionName, line)
			}
		}
	}
	//: wake-строка vault — STATE.md проекта доходит до агента при
	// старте сессии (механизм вместо правила «прочитай STATE при старте»).
	if info != nil {
		if line := vault.StateLine(info.Path); line != "" {
			lines = append(lines, line)
		}
	}
	//: ребёнок получает identity/task/rules при каждом старте.
	childPath := hookData.Cwd
	if info != nil && info.Path != "" {
		childPath = info.Path
	}
	lines = append(lines, instanceSessionLines(childPath)...)
	lines = append(lines, instanceClaimsLines(hookData.Cwd)...)

	// v2: включённые фичи проекта — в контекст; выключенные не
	// объявляются. AGENTS.md не правится. Одно предупреждение, если в нём
	// осталась секция выключенной фичи.
	var defaults map[string]bool
	if config != nil {
		defaults = config.Features.Defaults
	}
	fst := features.Resolve(childPath, defaults)
	// Ребёнок не создаёт детей (contract): не объявляем ему instances.
	if instances.HasManifest(childPath) {
		fst.Enabled["instances"] = false
	}
	lines = append(lines, features.SessionLines(fst)...)
	if warn := features.WarningLine(fst); warn != "" {
		lines = append(lines, warn)
	}
	//: честная строка о скрытых capability-контрактом
	// MCP-серверах — агент не должен «пытать» инструменты, которых нет.
	if line := claudecode.HiddenMcpLine(childPath, mcpRequires(config)); line != "" {
		lines = append(lines, line)
	}
	return lines
}

// mcpRequires — явные декларации requires из конфига;
// nil-конфиг/нет карты — дефолты mcpcaps.
func mcpRequires(config *tconfig.Config) map[string]string {
	if config == nil {
		return nil
	}
	return config.McpRequires
}

func HandlePromptHook() error {
	config, err := loadConfig()
	if err != nil {
		fmt.Fprintf(os.Stderr, "hook-prompt: no config\n")
		return nil
	}

	var hookData HookData
	decoder := json.NewDecoder(os.Stdin)
	if err := decoder.Decode(&hookData); err != nil {
		fmt.Fprintf(os.Stderr, "hook-prompt: decode error: %v\n", err)
		return nil
	}

	if hookData.Prompt == "" {
		fmt.Fprintf(os.Stderr, "hook-prompt: empty prompt\n")
		return nil
	}

	// Resolve session: tmux-pane identity first, cwd fallback.
	sessionName, topicID, found := resolveSession(config, hookData.Cwd)
	if found {
		emitAgentEvent(config, &hookData, sessionName, "turn_start",
			map[string]any{"prompt": pinPreview(hookData.Prompt, 200)})
	}
	//: lazy — при следующем prompt добавляем в контекст строку о
	// непрочитанных. Печатаем до проверки topic/GroupID: локальное поведение
	// не должно зависеть от Telegram-настроек. Дубли с SessionStart гасит
	// inbox.LazyShouldInject.
	if found {
		if info := config.Sessions[sessionName]; info != nil {
			if line := inbox.LazyLine(info); line != "" && inbox.LazyShouldInject(sessionName, line) {
				fmt.Println(line)
			}
		}
	}
	if !found || topicID == 0 || config.GroupID == 0 {
		fmt.Fprintf(os.Stderr, "hook-prompt: no topic found for cwd=%s\n", hookData.Cwd)
		return nil
	}

	//: prompt accepted for processing — mark the session busy for
	// the automation engine. Must happen BEFORE the answering-marker/answersDir
	// skips below: the session is working regardless of whether we echo the
	// prompt to Telegram.
	automation.MarkBusy(sessionName)

	// Check if we're currently answering questions (hook-permission is sending answers)
	// If so, skip sending the prompt to avoid duplicate/echo messages
	answeringMarker := filepath.Join(os.TempDir(), "godpack-answering-"+sessionName)
	if _, err := os.Stat(answeringMarker); err == nil {
		fmt.Fprintf(os.Stderr, "hook-prompt: skipping, answering questions (marker=%s)\n", answeringMarker)
		return nil
	}

	// Also check for pending answers directory - if answers are being collected, skip
	answersDir := paths.RunFileFor(sessionName, "godpack-answers-"+sessionName)
	if _, err := os.Stat(answersDir); err == nil {
		fmt.Fprintf(os.Stderr, "hook-prompt: skipping, answers directory exists (dir=%s)\n", answersDir)
		return nil
	}

	//: единственная точка записи user-сообщения. Источник берём
	// из маркера, который выставили Telegram/web перед sendToTmux; без
	// маркера это текст, набранный прямо в панели.
	source := consumePendingUserSource(sessionName, hookData.Prompt)
	if source == "" {
		source = eventlog.SourceTmux
	}
	appendSessionEvent(sessionName, eventlog.Event{
		Source: source,
		Type:   eventlog.TypeUserMessage,
		Role:   eventlog.RoleUser,
		Text:   hookData.Prompt,
	})

	// Bot disabled: событие уже записано, дальше — только Telegram-часть.
	if !config.Enabled {
		return nil
	}

	// Cache the current last assistant message to prevent re-sending old messages
	if sessionName != "" && hookData.TranscriptPath != "" {
		if msg := GetLastAssistantMessage(hookData.TranscriptPath, true); msg != "" {
			os.WriteFile(toolCacheFile(sessionName), []byte(msg), 0600)
		}
	}

	// Send typing action (в контейнере bot-токена нет —,
	// typing-индикатор пропускаем)
	if !inContainerProcess() {
		SendTyping(config, config.GroupID, topicID) //: шов → out.notify.typing
	}

	// Send the prompt to Telegram (telegram.SendMessage handles splitting long messages)
	fmt.Fprintf(os.Stderr, "hook-prompt: sending to topic %d\n", topicID)
	telegram.LogTelegram("hook-prompt: mirror source=%s session=%s chatID=%d threadID=%d text_len=%d",
		source, sessionName, config.GroupID, topicID, len(hookData.Prompt))
	//: prompt-mirror — fire-and-forget, через очередь listener'а.
	sendErr := NotifyAsync(config, config.GroupID, topicID, fmt.Sprintf("💬 %s", hookData.Prompt), "")
	LogPromptMirror(source, sessionName, config.GroupID, topicID, len(hookData.Prompt), sendErr)
	return sendErr
}

// sendAssistantTextIfNeeded sends intermediate assistant text messages to Telegram
// This handles the case where Claude Code v2.1.78+ sends text with stop_reason: null
// before using tools. Stop hook only fires on stop_reason: "end_turn".
// Returns true if message was sent, false otherwise
func sendAssistantTextIfNeeded(config *tconfig.Config, sessionName string, topicID int64, transcriptPath string) bool {
	if transcriptPath == "" {
		return false
	}

	//: не теряем текст при tool_use-записи (strict=false — последний
	// текст даже когда последняя запись без текста).
	assistantText, textTS, userTS := transcriptTiming(transcriptPath, false)
	if assistantText == "" {
		return false
	}
	//c: 💡 — только из ТЕКУЩЕГО хода. Stop перезаписывает stop-маркер
	// финальным fp и затирает накопленные output:-отпечатки, поэтому
	// дедуп ниже не ловит повторную отправку финала ПРОШЛОГО хода как 💡
	// (2026-10-31: на «Какой статус» в 09:52:11 ушёл 💡 с финалом 08:44).
	// Текст старше последнего user-сообщения — пропускаем
	// (и не пишем в event log: это пережиток, не событие хода).
	if !userTS.IsZero() && !textTS.IsZero() && textTS.Before(userTS) {
		logDebug("hook-output: skipping stale interim text (text ts %s < last user ts %s)",
			textTS.Format(time.RFC3339), userTS.Format(time.RFC3339))
		return false
	}

	// Use same indexed fingerprint format as Stop hook for deduplication
	hash := sha256.Sum256([]byte(assistantText))
	assistantIdx := getAssistantMessageCount(transcriptPath)
	textFingerprint := fmt.Sprintf("output:%d:%x", assistantIdx, hash[:16])

	//: промежуточный текст — в event log. FP нормализован так же,
	// как у Stop, чтобы один и тот же ответ не задвоился.
	appendSessionEventUnique(sessionName, eventlog.Event{
		Source: eventlog.SourceHook,
		Type:   eventlog.TypeAssistantNote,
		Role:   eventlog.RoleAssistant,
		Text:   assistantText,
		FP:     fmt.Sprintf("%d:%x", assistantIdx, hash[:16]),
		Meta:   map[string]any{"final": false},
	})
	if !config.Enabled {
		return false
	}

	// Check if already sent (shared marker with Stop hook)
	textMarkerFile := filepath.Join("/tmp", "godpack-stop-"+sessionName)
	if markerData, err := os.ReadFile(textMarkerFile); err == nil {
		if strings.Contains(string(markerData), textFingerprint) {
			logDebug("hook-output: text already sent (fingerprint match), skipping")
			return false
		}
	}

	// Send text message with same format as Stop hook (telegram.SendMessage handles splitting)
	messageText := fmt.Sprintf("%s\n\n%s", buildAnswerHeaderWith(config, sessionName, time.Now(), "💡"), assistantText)

	//: interpretation via listener worker; the hook never waits for the model.
	if interp.TriggerEnabled(config, "assistant_text") {
		if interp.Enqueue(sessionName, config.GroupID, topicID, "assistant_text", assistantText, messageText) == nil {
			// Write marker BEFORE the worker sends — prevents dup-enqueues while waiting.
			if f, err := os.OpenFile(textMarkerFile, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600); err == nil {
				fmt.Fprintln(f, textFingerprint)
				f.Close()
			}
			logDebug("interp: queued assistant text, fingerprint: %s", textFingerprint)
			return true
		}
		logDebug("interp: queue unavailable, direct send fallback")
	}

	//: промежуточный текст — через очередь; dedup по fingerprint.
	if err := NotifyAsync(config, config.GroupID, topicID, messageText, textFingerprint); err != nil {
		logDebug("hook-output: failed to enqueue text: %v", err)
		return false
	}

	// Update marker with new fingerprint
	f, err := os.OpenFile(textMarkerFile, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if err == nil {
		fmt.Fprintln(f, textFingerprint)
		f.Close()
	}

	logDebug("hook-output: sent assistant text, fingerprint: %s", textFingerprint)
	return true
}

func HandleQuestionHook() error {
	config, err := loadConfig()
	if err != nil {
		return nil
	}

	rawData, _ := io.ReadAll(os.Stdin)
	if len(rawData) == 0 {
		return nil
	}

	var hookData HookData
	if err := json.Unmarshal(rawData, &hookData); err != nil {
		return nil
	}

	// Resolve session: tmux-pane identity first, cwd fallback.
	sessionName, topicID, found := resolveSession(config, hookData.Cwd)
	if !found || sessionName == "" || !addressReachable(config, sessionName) || topicID == 0 {
		return nil
	}

	// Send questions to Telegram — единая сборка карточек:
	// объект-вопрос + кнопки askButtons, дублировавшая сборка удалена.
	totalQuestions := len(hookData.ToolInput.Questions)
	for qIdx, q := range hookData.ToolInput.Questions {
		if q.Question == "" {
			continue
		}
		obj, err := answersStore().CreateAsk(sessionName, hookData.Cwd, askPayload(q, qIdx, totalQuestions))
		if err != nil {
			logDebug("hook-question: ask question: %v", err)
			continue
		}
		if err := SendQuestionMessage(config, config.GroupID, topicID, askCardText(obj.Ask()), askButtons(obj, nil)); err != nil {
			logDebug("hook-question: send Q%d: %v", qIdx, err)
		}
	}

	// ===: Clean up pending file after answers are processed ===
	// Note: For HandleQuestionHook, we don't wait for answers, so no cleanup here

	return nil
}

func HandleNotificationHook() error {
	config, err := loadConfig()
	if err != nil {
		return nil
	}

	rawData, _ := io.ReadAll(os.Stdin)
	if len(rawData) == 0 {
		return nil
	}

	var hookData HookData
	if err := json.Unmarshal(rawData, &hookData); err != nil {
		return nil
	}

	if hookData.Notification == "" {
		return nil
	}

	// Resolve session: tmux-pane identity first, cwd fallback.
	sessionName, topicID, found := resolveSession(config, hookData.Cwd)
	if !found {
		return nil
	}
	emitAgentEvent(config, &hookData, sessionName, "notification",
		map[string]any{"text": pinPreview(hookData.Notification, 200)})
	//: MM-зеркало — до TG-гейтов (сессия может быть
	// MM-only); TG-ветка ниже не меняется.
	NotifySessionMM(config, sessionName, fmt.Sprintf("🔔 %s", hookData.Notification))
	if topicID == 0 || config.GroupID == 0 {
		return nil
	}

	appendSessionEvent(sessionName, eventlog.Event{
		Source: eventlog.SourceHook,
		Type:   eventlog.TypeSystem,
		Role:   eventlog.RoleSystem,
		Text:   hookData.Notification,
		Meta:   map[string]any{"kind": "notification"},
	})
	if !config.Enabled {
		return nil
	}
	//: уведомление — fire-and-forget, через очередь listener'а.
	return NotifyAsync(config, config.GroupID, topicID, fmt.Sprintf("🔔 %s", hookData.Notification), "")
}

func TruncateString(s string, maxLen int) string {
	runes := []rune(s)
	if len(runes) <= maxLen {
		return s
	}
	return string(runes[:maxLen]) + "..."
}
