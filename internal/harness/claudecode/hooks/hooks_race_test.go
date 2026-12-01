package hooks

// Тесты waitFreshFinalMessage — защита от гонки «Stop-хук пришёл до записи
// assistant-текста в транскрипт» (2026-10-31: финальное «Да.»
// не дошло до Telegram до ручного /last).

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// setFastRetries уменьшает бюджет ожидания на время теста.
func setFastRetries(t *testing.T, retries int, delay time.Duration) {
	t.Helper()
	oldR, oldD := stopHookRetries, stopHookRetryDelay
	stopHookRetries, stopHookRetryDelay = retries, delay
	t.Cleanup(func() { stopHookRetries, stopHookRetryDelay = oldR, oldD })
}

func assistantLine(text string) string {
	return fmt.Sprintf(`{"type":"assistant","message":{"content":[{"type":"text","text":%q}]}}`, text)
}

// fpOf считает fingerprint так же, как waitFreshFinalMessage (idx+sha256).
func fpOf(t *testing.T, transcriptPath, msg string) string {
	t.Helper()
	hash := sha256.Sum256([]byte(msg))
	return fmt.Sprintf("%d:%x", getAssistantMessageCount(transcriptPath), hash[:16])
}

func writeTranscriptLines(t *testing.T, lines ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "transcript.jsonl")
	content := ""
	for _, l := range lines {
		content += l + "\n"
	}
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

// Гонка: маркер совпадает со старым текстом, но новый текст дописывается
// во время ожидания — хелпер обязан дождаться и вернуть НОВЫЙ текст.
func TestWaitFreshFinalMessage_RaceRecovers(t *testing.T) {
	setFastRetries(t, 20, 20*time.Millisecond)
	path := writeTranscriptLines(t, assistantLine("old answer"))
	marker := fpOf(t, path, "old answer")

	go func() {
		time.Sleep(80 * time.Millisecond)
		f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
		if err != nil {
			return
		}
		defer f.Close()
		fmt.Fprintln(f, assistantLine("new answer"))
	}()

	msg, fp, idx, matched, _ := waitFreshFinalMessage(path, marker)
	if msg != "new answer" {
		t.Fatalf("msg=%q, want %q (race not recovered)", msg, "new answer")
	}
	if fp == marker {
		t.Fatalf("fp unchanged: %q", fp)
	}
	if idx != 2 {
		t.Fatalf("idx=%d, want 2", idx)
	}
	if !matched {
		t.Fatal("matchedMarker should be true (старое значение видели)")
	}
}

// Настоящий дубль Stop: транскрипт не меняется, маркер совпадает — после
// ретраев возвращаем пусто + matchedMarker=true (отправки не будет).
func TestWaitFreshFinalMessage_GenuineDup(t *testing.T) {
	setFastRetries(t, 3, 10*time.Millisecond)
	path := writeTranscriptLines(t, assistantLine("same answer"))
	marker := fpOf(t, path, "same answer")

	msg, _, _, matched, _ := waitFreshFinalMessage(path, marker)
	if msg != "" {
		t.Fatalf("msg=%q, want empty (genuine dup)", msg)
	}
	if !matched {
		t.Fatal("matchedMarker should be true")
	}
}

// Без маркера (первый Stop) — текст возвращается сразу, matchedMarker=false.
func TestWaitFreshFinalMessage_NoMarker(t *testing.T) {
	setFastRetries(t, 3, 10*time.Millisecond)
	path := writeTranscriptLines(t, assistantLine("fresh"))
	msg, fp, idx, matched, _ := waitFreshFinalMessage(path, "")
	if msg != "fresh" || fp == "" || idx != 1 || matched {
		t.Fatalf("msg=%q fp=%q idx=%d matched=%v", msg, fp, idx, matched)
	}
}

// Пустой путь транскрипта — сразу пусто.
func TestWaitFreshFinalMessage_NoTranscript(t *testing.T) {
	msg, _, _, matched, _ := waitFreshFinalMessage("", "x")
	if msg != "" || matched {
		t.Fatalf("msg=%q matched=%v", msg, matched)
	}
}

// ---b: ts-гейт (ответ не может быть старше вопроса) ---

func assistantLineTS(ts, text string) string {
	return fmt.Sprintf(`{"type":"assistant","timestamp":%q,"message":{"content":[{"type":"text","text":%q}]}}`, ts, text)
}

func userLineTS(ts, text string) string {
	return fmt.Sprintf(`{"type":"user","timestamp":%q,"message":{"content":%q}}`, ts, text)
}

// Рваный/отстающий снапшот: последний assistant-текст СТАРШЕ последнего
// user-сообщения → ждём; когда свежий дописывается — возвращаем его.
func TestWaitFreshFinalMessage_StaleTSRecovers(t *testing.T) {
	setFastRetries(t, 20, 20*time.Millisecond)
	path := writeTranscriptLines(t,
		assistantLineTS("2026-10-31T05:43:50Z", "old final"),
		userLineTS("2026-10-31T06:08:26Z", "новый вопрос"),
	)
	go func() {
		time.Sleep(80 * time.Millisecond)
		f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
		if err != nil {
			return
		}
		defer f.Close()
		fmt.Fprintln(f, assistantLineTS("2026-10-31T06:09:07Z", "new final"))
	}()

	msg, _, _, _, sawStale := waitFreshFinalMessage(path, "")
	if msg != "new final" {
		t.Fatalf("msg=%q, want %q (stale text was not filtered)", msg, "new final")
	}
	if !sawStale {
		t.Fatal("sawStale should be true (старый текст видели)")
	}
}

// Свежего ответа так и нет: после ретраев — пусто + sawStale (НЕ отправляем
// предпоследнее сообщение).
func TestWaitFreshFinalMessage_StaleOnly(t *testing.T) {
	setFastRetries(t, 3, 10*time.Millisecond)
	path := writeTranscriptLines(t,
		assistantLineTS("2026-10-31T05:43:50Z", "old final"),
		userLineTS("2026-10-31T06:08:26Z", "вопрос без ответа"),
	)
	msg, _, _, _, sawStale := waitFreshFinalMessage(path, "")
	if msg != "" {
		t.Fatalf("msg=%q, want empty (stale must not be sent)", msg)
	}
	if !sawStale {
		t.Fatal("sawStale should be true")
	}
}

// Свежесть по ts не ломает нормальный путь: ответ новее вопроса — сразу ок.
func TestWaitFreshFinalMessage_FreshTS(t *testing.T) {
	setFastRetries(t, 3, 10*time.Millisecond)
	path := writeTranscriptLines(t,
		userLineTS("2026-10-31T06:08:26Z", "вопрос"),
		assistantLineTS("2026-10-31T06:09:07Z", "свежий ответ"),
	)
	msg, _, _, _, sawStale := waitFreshFinalMessage(path, "")
	if msg != "свежий ответ" || sawStale {
		t.Fatalf("msg=%q sawStale=%v", msg, sawStale)
	}
}

// --- transcriptTiming: strict-семантика и ts пользователя ---

// c расклад: финал прошлого хода + новый вопрос + tool_use-запись.
// strict=false отдаёт старый текст с его ts (дальше гейт режет по userTS),
// strict=true — пусто.
func TestTranscriptTiming_ToolUseTail(t *testing.T) {
	path := writeTranscriptLines(t,
		assistantLineTS("2026-10-31T05:44:26Z", "финал прошлого хода"),
		userLineTS("2026-10-31T06:52:05Z", "Какой статус"),
		`{"type":"assistant","timestamp":"2026-10-31T06:52:09Z","message":{"content":[{"type":"tool_use"}]}}`,
	)
	text, textTS, userTS := transcriptTiming(path, false)
	if text != "финал прошлого хода" {
		t.Fatalf("text=%q", text)
	}
	if textTS.Format(time.RFC3339) != "2026-10-31T05:44:26Z" {
		t.Fatalf("textTS=%v", textTS)
	}
	if userTS.Format(time.RFC3339) != "2026-10-31T06:52:05Z" {
		t.Fatalf("userTS=%v", userTS)
	}
	if !textTS.Before(userTS) {
		t.Fatal("расклад должен быть stale")
	}
	strictText, _, _ := transcriptTiming(path, true)
	if strictText != "" {
		t.Fatalf("strict text=%q, want empty (последняя запись — tool_use)", strictText)
	}
}

// user-контент блоками (не строкой) тоже считается.
func TestTranscriptTiming_UserBlockContent(t *testing.T) {
	path := writeTranscriptLines(t,
		userLineTS("2026-10-31T06:00:00Z", "строковый вопрос"),
		assistantLineTS("2026-10-31T06:01:00Z", "ответ"),
		`{"type":"user","timestamp":"2026-10-31T06:02:00Z","message":{"content":[{"type":"text","text":"блочный вопрос"}]}}`,
	)
	_, _, userTS := transcriptTiming(path, true)
	if userTS.Format(time.RFC3339) != "2026-10-31T06:02:00Z" {
		t.Fatalf("userTS=%v", userTS)
	}
}

// Без timestamp (старые CLI) — гейт не мешает: текст отдаётся, ts нулевые.
func TestTranscriptTiming_NoTimestamps(t *testing.T) {
	path := writeTranscriptLines(t, assistantLine("просто текст"))
	text, textTS, userTS := transcriptTiming(path, true)
	if text != "просто текст" || !textTS.IsZero() || !userTS.IsZero() {
		t.Fatalf("text=%q textTS=%v userTS=%v", text, textTS, userTS)
	}
}

// ---: дедуп telegram_out по содержимому ---

func TestUnchangedSinceSent(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "a.png")
	// нет .sent — отправляем
	os.WriteFile(p, []byte("img-v1"), 0600)
	if unchangedSinceSent(p) {
		t.Fatal("no .sent yet — must send")
	}
	// .sent с тем же содержимым — пропускаем
	os.WriteFile(p+".sent", []byte("img-v1"), 0600)
	if !unchangedSinceSent(p) {
		t.Fatal("same content as .sent — must skip")
	}
	// .sent с другим содержимым (файл перегенерировали) — отправляем
	os.WriteFile(p, []byte("img-v2"), 0600)
	if unchangedSinceSent(p) {
		t.Fatal("new content — must send")
	}
	// битый/нечитаемый .sent — отправляем
	os.Remove(p + ".sent")
	os.Mkdir(p+".sent", 0755)
	if unchangedSinceSent(p) {
		t.Fatal("unreadable .sent — must send")
	}
}
