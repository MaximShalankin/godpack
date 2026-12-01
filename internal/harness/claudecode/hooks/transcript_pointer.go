package hooks

// transcript_pointer.go — точная привязка «сессия реестра → транскрипт
// Claude» (дефект C). findTranscriptPath выбирает самый свежий
// *.jsonl в каталоге проекта; когда две сессии делят cwd, это может быть
// чужой транскрипт (`/last` в топике tgtmux читал финал bookworm).
//
// SessionStart/Stop-хук знает точный transcript_path (поле хук-события) —
// сохраняем его в per-session run-dir; /last и другие читатели берут
// указатель первым, findTranscriptPath остаётся fallback'ом.

import (
	"os"
	"strings"

	"github.com/MaximShalankin/godpack/internal/paths"
)

// transcriptPointerName — имя файла-указателя в run-dir сессии.
func transcriptPointerName(session string) string {
	return "claude-transcript-" + session
}

// WriteTranscriptPointer запоминает transcript_path сессии. Пустые
// значения — no-op (не затираем валидный указатель).
func WriteTranscriptPointer(session, transcriptPath string) error {
	if session == "" || transcriptPath == "" {
		return nil
	}
	if err := paths.EnsureRunDir(session); err != nil {
		return err
	}
	return os.WriteFile(paths.RunFileFor(session, transcriptPointerName(session)), []byte(transcriptPath), 0o600)
}

// ReadTranscriptPointer возвращает сохранённый transcript_path сессии.
// Пусто, если указателя нет или файл исчез (устаревший указатель не
// должен ломать /last — вызывающий уйдёт в findTranscriptPath).
func ReadTranscriptPointer(session string) string {
	if session == "" {
		return ""
	}
	data, err := os.ReadFile(paths.RunFileFor(session, transcriptPointerName(session)))
	if err != nil {
		return ""
	}
	path := strings.TrimSpace(string(data))
	if path == "" {
		return ""
	}
	if _, err := os.Stat(path); err != nil {
		return ""
	}
	return path
}
