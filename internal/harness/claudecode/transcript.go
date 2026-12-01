package claudecode

// transcript.go — layout транскриптов Claude Code: ~/.claude/projects/
// <encoded-path>/*.jsonl. EncodeProjectPath переехал из
// internal/sessions, FindTranscriptPath — из hooks.go (поведение 1:1,
// включая Windows-style фолбэк кодирования).

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// EncodeProjectPath encodes a filesystem path to match Claude Code's project
// directory naming (all non-alphanumeric -> "-").
func EncodeProjectPath(path string) string {
	var b strings.Builder
	for _, r := range path {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	return b.String()
}

// TranscriptDir — каталог транскриптов проекта (~/.claude/projects/<enc>).
func TranscriptDir(projectPath string) string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return TranscriptDirInHome(projectPath, home)
}

// TranscriptDirInHome — то же для явного Claude HOME (container-сессия).
func TranscriptDirInHome(projectPath, home string) string {
	if home == "" {
		return ""
	}
	return filepath.Join(home, ".claude", "projects", EncodeProjectPath(projectPath))
}

// FindTranscriptPath attempts to find the transcript file for a given cwd
// Tries multiple strategies with fallbacks
func FindTranscriptPath(cwd string) string {
	home, err := os.UserHomeDir()
	if err != nil {
		fmt.Fprintf(os.Stderr, "hook: cannot get home dir\n")
		return ""
	}
	return FindTranscriptPathInHome(cwd, home)
}

// FindTranscriptPathInHome ищет транскрипт в явном Claude HOME
// (per-session HOME контейнерной сессии).
func FindTranscriptPathInHome(cwd, home string) string {
	if cwd == "" || home == "" {
		return ""
	}

	// Strategy 1: Try Claude's path encoding (all non-alphanumeric -> "-")
	searchDir := TranscriptDirInHome(cwd, home)

	if files, err := filepath.Glob(filepath.Join(searchDir, "*.jsonl")); err == nil && len(files) > 0 {
		// Limit to 100 files to avoid performance issues
		if len(files) > 100 {
			fmt.Fprintf(os.Stderr, "hook: too many transcript files (%d), limiting search\n", len(files))
		}

		// Get most recent file by modification time
		var newest string
		var newestTime int64
		count := 0
		for _, f := range files {
			if count >= 100 {
				break
			}
			if info, err := os.Stat(f); err == nil {
				if info.ModTime().Unix() > newestTime {
					newest = f
					newestTime = info.ModTime().Unix()
				}
			}
			count++
		}
		if newest != "" {
			return newest
		}
	}

	// Strategy 2: Try Windows-style path encoding as fallback (C:\Users\foo -> -C--Users-foo)
	if strings.Contains(cwd, ":") {
		windowsEncoded := strings.ReplaceAll(cwd, ":", "-")
		windowsEncoded = strings.ReplaceAll(windowsEncoded, "\\", "-")
		searchDir = filepath.Join(home, ".claude", "projects", windowsEncoded)
		if files, err := filepath.Glob(filepath.Join(searchDir, "*.jsonl")); err == nil && len(files) > 0 {
			// Return most recent
			var newest string
			var newestTime int64
			for _, f := range files {
				if info, err := os.Stat(f); err == nil {
					if info.ModTime().Unix() > newestTime {
						newest = f
						newestTime = info.ModTime().Unix()
					}
				}
			}
			if newest != "" {
				return newest
			}
		}
	}

	// No transcript found - not an error, caller will use default
	return ""
}
