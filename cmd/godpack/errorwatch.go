package main

// Error watcher: a background goroutine started by listen() that polls each
// session's transcript for NEW "API Error:"-style synthetic assistant messages
// and forwards them to the session's Telegram topic.
//
// Why a watcher instead of a hook: Claude Code writes infra errors (429/529/500/401,
// context-length, ECONNRESET/EHOSTUNREACH, timeouts, "model issue", "not logged in")
// into the transcript as assistant entries whose text starts with "API Error:", but
// those turns do NOT end with stop_reason "end_turn", so the Stop hook never fires
// and the user never gets notified. /last recovers them (proving they're ordinary
// retrievable assistant text); this watcher surfaces them in real time.
//
// Design notes:
// - Cold start at EOF: on first sight of a transcript we seek to the current end
// and record that as the offset, so we only catch errors that occur AFTER the
// watcher starts watching — never dumps historical errors.
// - Offset is keyed by transcript path: when a session's newest transcript
// changes (rotation / new session id), we re-anchor at EOF instead of reading
// a stale mid-file offset of a different file.
// - Reads only appended bytes via ReadAt with a 1MB/tick cap; a guard skips a
// single giant line (>= cap, no newline) so we never livelock on a huge
// tool_result. Real error lines are small, so this only ever skips tool output.
// - Dedup: per-session set of sha-8 fingerprints of sent error texts, so the same
// error repeated in a tight retry loop is reported once.
// - Config snapshot is refreshed at most every 2 minutes (loadConfig logs ~6
// lines per call to stdout; calling it every 5s would flood ~/.godpack.log).

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/MaximShalankin/godpack/internal/eventlog"
	"github.com/MaximShalankin/godpack/internal/pins"
)

// errorKnownPrefixes lists non-"API Error:" error messages Claude Code writes as
// synthetic assistant text. Found by sampling real transcripts.
var errorKnownPrefixes = []string{
	"There's an issue with the selected model",
	"Not logged in",
	"Request timed out",
}

// isErrorTranscriptText reports whether an assistant text block is an error worth
// forwarding. model=="<synthetic>" is intentionally NOT used: the glm/z.ai backend
// tags normal responses as <synthetic> too, so that would false-positive.
func isErrorTranscriptText(text string) bool {
	if strings.HasPrefix(strings.ToLower(text), "api error:") {
		return true
	}
	for _, p := range errorKnownPrefixes {
		if strings.HasPrefix(text, p) {
			return true
		}
	}
	return false
}

// errorFingerprint returns a short stable fingerprint of an error text for dedup.
func errorFingerprint(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:8])
}

// startErrorWatcher launches the background transcript poller. Non-blocking.
func startErrorWatcher() {
	go func() {
		defer func() { recover() }() // a panic here must never take down the listener

		// Р3.1б: снапшот из store на каждом тике — refreshConfigStore читает
		// диск только при изменении (stat на тик), лог-шум loadConfig исчез.
		cfg := currentConfig()
		time.Sleep(5 * time.Second) // let the listener settle before first poll

		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for range ticker.C {
			cfg = currentConfig()
			//: ошибки пишем в marker/event log даже при disabled
			// боте — web UI не должен зависеть от Telegram. Отправка в
			// Telegram гейтится ниже.
			if cfg == nil || len(cfg.Sessions) == 0 {
				continue
			}
			for name, info := range cfg.Sessions {
				func(name string, info *SessionInfo) {
					defer func() { recover() }() // one bad transcript must not stop the others
					scanSessionTranscriptForErrors(cfg, name, info)
				}(name, info)
			}
		}
	}()
}

// scanSessionTranscriptForErrors reads transcript lines appended since the last scan
// for one session and forwards any new error to its topic.
func scanSessionTranscriptForErrors(cfg *Config, name string, info *SessionInfo) {
	if cfg == nil || info == nil || info.Path == "" {
		return
	}
	transcriptPath := findTranscriptPath(info.Path)
	if transcriptPath == "" {
		return
	}

	stat, err := os.Stat(transcriptPath)
	if err != nil {
		return
	}
	size := stat.Size()

	offset, haveOffset := loadErrorOffset(name, transcriptPath)

	// Cold start OR transcript replaced/rotated: anchor at EOF, drop history.
	if !haveOffset {
		saveErrorOffset(name, transcriptPath, size)
		os.Remove(filepath.Join(os.TempDir(), "godpack-err-sent-"+name))
		return
	}
	// Same-path file shrank (truncate/rewrite) — re-anchor at EOF.
	if size < offset {
		saveErrorOffset(name, transcriptPath, size)
		return
	}
	if offset >= size {
		return
	}

	f, err := os.Open(transcriptPath)
	if err != nil {
		return
	}
	defer f.Close()

	const maxRead = 1024 * 1024 // 1MB per tick
	buf := make([]byte, maxRead)
	n, _ := f.ReadAt(buf, offset)
	if n <= 0 {
		return
	}

	sent := loadSentErrors(name)
	sentChanged := false

	rest := buf[:n]
	consumed := int64(0)
	for {
		i := bytes.IndexByte(rest, '\n')
		if i < 0 {
			break // trailing partial line — not consumed; re-read next tick when complete
		}
		scanTranscriptLineForError(cfg, name, info.TopicID, rest[:i], sent, &sentChanged)
		consumed += int64(i) + 1
		rest = rest[i+1:]
	}
	// Livelock guard: a full read with no newline = one giant line (>= maxRead).
	// Skip it to make progress; error lines are tiny, so this only drops tool output.
	if consumed == 0 && n == len(buf) {
		consumed = int64(n)
	}

	if consumed > 0 {
		saveErrorOffset(name, transcriptPath, offset+consumed)
	}
	if sentChanged {
		saveSentErrors(name, sent)
	}
}

// scanTranscriptLineForError parses one transcript JSONL line and, if it is an
// error-bearing assistant entry we haven't forwarded yet, sends it to the topic.
func scanTranscriptLineForError(cfg *Config, name string, topicID int64, line []byte, sent map[string]bool, sentChanged *bool) {
	var entry struct {
		Type    string `json:"type"`
		Message struct {
			Role    string `json:"role"`
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		} `json:"message"`
	}
	if json.Unmarshal(line, &entry) != nil {
		return
	}
	if entry.Type != "assistant" || len(entry.Message.Content) == 0 {
		return
	}
	for _, b := range entry.Message.Content {
		if b.Type != "text" || b.Text == "" || !isErrorTranscriptText(b.Text) {
			continue
		}
		// Маркер для status feed (F2): пишется на КАЖДОЕ
		// совпадение, в т.ч. дедуплицированное — повторяющаяся ошибка в
		// retry-цикле обязана держать маркер свежим.
		writeAPIErrorMarker(name)
		fp := errorFingerprint(b.Text)
		if sent[fp] {
			continue
		}
		sent[fp] = true
		*sentChanged = true
		appendSessionEventUnique(name, eventlog.Event{
			Source: eventlog.SourceSystem,
			Type:   eventlog.TypeSystem,
			Role:   eventlog.RoleSystem,
			Text:   b.Text,
			FP:     "api_error:" + fp,
			Meta:   map[string]any{"kind": "api_error"},
		})
		emitPin(pins.Event{Pin: "in.transcript.error", Session: name, Source: "errorwatch",
			Payload: map[string]any{"kind": "api_error", "message": pinText(b.Text, 300)}})
		if cfg.Enabled && cfg.GroupID != 0 && topicID != 0 {
			msg := fmt.Sprintf("🚨 %s%s\n\n%s", getBackendPrefix(cfg, name, time.Now()), name, truncateString(b.Text, 1500))
			sendNotify(cfg, cfg.GroupID, topicID, msg)
		}
	}
}

// apiErrorMarkerPath — маркер «в сессии произошла ошибка API» для status
// feed (F2). Содержимое — unixtime последней ошибки.
func apiErrorMarkerPath(name string) string {
	return filepath.Join(os.TempDir(), "godpack-apierror-"+name)
}

func writeAPIErrorMarker(name string) {
	os.WriteFile(apiErrorMarkerPath(name),
		[]byte(strconv.FormatInt(time.Now().Unix(), 10)), 0600)
}

// readAPIErrorMarker возвращает время последней ошибки API в сессии.
// ok=false — маркера нет или он битый.
func readAPIErrorMarker(name string) (t time.Time, ok bool) {
	data, err := os.ReadFile(apiErrorMarkerPath(name))
	if err != nil {
		return time.Time{}, false
	}
	unix, err := strconv.ParseInt(strings.TrimSpace(string(data)), 10, 64)
	if err != nil || unix <= 0 {
		return time.Time{}, false
	}
	return time.Unix(unix, 0), true
}

// loadErrorOffset reads the stored (transcriptPath, offset) for a session.
// Returns ok=false on cold start or when the stored path no longer matches
// (transcript rotation), signalling the caller to re-anchor at EOF.
func loadErrorOffset(name, transcriptPath string) (offset int64, ok bool) {
	offsetFile := filepath.Join(os.TempDir(), "godpack-err-offset-"+name)
	data, err := os.ReadFile(offsetFile)
	if err != nil {
		return 0, false
	}
	parts := strings.SplitN(strings.TrimRight(string(data), "\n"), "\n", 2)
	if len(parts) < 2 || parts[0] != transcriptPath {
		return 0, false
	}
	off, err := strconv.ParseInt(strings.TrimSpace(parts[1]), 10, 64)
	if err != nil || off < 0 {
		return 0, false
	}
	return off, true
}

func saveErrorOffset(name, transcriptPath string, offset int64) {
	offsetFile := filepath.Join(os.TempDir(), "godpack-err-offset-"+name)
	os.WriteFile(offsetFile, []byte(transcriptPath+"\n"+strconv.FormatInt(offset, 10)), 0600)
}

func loadSentErrors(name string) map[string]bool {
	sentFile := filepath.Join(os.TempDir(), "godpack-err-sent-"+name)
	data, _ := os.ReadFile(sentFile)
	m := map[string]bool{}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			m[line] = true
		}
	}
	return m
}

func saveSentErrors(name string, sent map[string]bool) {
	sentFile := filepath.Join(os.TempDir(), "godpack-err-sent-"+name)
	var b strings.Builder
	for fp := range sent {
		b.WriteString(fp)
		b.WriteByte('\n')
	}
	os.WriteFile(sentFile, []byte(b.String()), 0600)
}
