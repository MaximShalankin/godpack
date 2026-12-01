// Транскрипт-хелперы: общие для метрик сессии и
// backfill'а событий (последний остаётся в main до волны eventlog).

package sessions

import (
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/MaximShalankin/godpack/internal/harness/claudecode"
	"github.com/MaximShalankin/godpack/internal/usage"
)

// ClaudeHomeForSession — shim из main: Claude HOME
// per-session для container-сессии; "" — host HOME (прежнее поведение).
var ClaudeHomeForSession func(session string) string

// ListProjectTranscripts — *.jsonl проекта, новые первыми (макс. 100).
func ListProjectTranscripts(projectPath string) []string {
	return ListProjectTranscriptsFor("", projectPath)
}

// ListProjectTranscriptsFor — то же, но с per-session Claude HOME
// (container-сессия пишет транскрипт в свой HOME).
func ListProjectTranscriptsFor(session, projectPath string) []string {
	dir := ""
	if ClaudeHomeForSession != nil {
		if home := ClaudeHomeForSession(session); home != "" {
			dir = claudecode.TranscriptDirInHome(projectPath, home)
		}
	}
	if dir == "" {
		dir = claudecode.TranscriptDir(projectPath)
	}
	if dir == "" {
		return nil
	}
	files, err := filepath.Glob(filepath.Join(dir, "*.jsonl"))
	if err != nil || len(files) == 0 {
		return nil
	}
	type tr struct {
		path string
		mod  int64
	}
	list := make([]tr, 0, len(files))
	for _, f := range files {
		if info, err := os.Stat(f); err == nil {
			list = append(list, tr{path: f, mod: info.ModTime().UnixNano()})
		}
	}
	sort.Slice(list, func(i, j int) bool { return list[i].mod > list[j].mod })
	if len(list) > 100 {
		list = list[:100]
	}
	out := make([]string, len(list))
	for i, t := range list {
		out[i] = t.path
	}
	return out
}

// ParseTranscriptTime парсит timestamp из строки транскрипта. Оставлен
// как шим: единственная реализация — в internal/usage.
func ParseTranscriptTime(s string) time.Time {
	return usage.ParseTranscriptTime(s)
}
