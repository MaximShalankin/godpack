package hooks

// seams.go — швы на listener-склейку main (волна hooks),
// по образцу telegram.DebugLog: main выставляет их в hooks_shim.go. Без
// установки каждый шов деградирует в безопасный no-op (пакет тестируем
// изолированно). Здесь же — обёртки с прежними именами, чтобы перенесённый
// код не менялся.

import (
	"os"
	"strconv"
	"strings"

	"errors"
	"time"

	tconfig "github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/eventlog"
)

// DebugLog — отладочный лог хуков (/tmp/godpack-hook-debug.log у main).
var DebugLog = func(format string, args ...any) {}

// LoadConfig — загрузка конфига (main-обёртка с доменными валидациями,
// Р3.1в). Хуки — одноразовые процессы, читают диск by design.
var LoadConfig func() (*tconfig.Config, error)

// AppendEvent / AppendEventUnique — запись в event log (eventlog_glue.go
// остаётся в main: его потребители — webui, actions, interpreter).
var AppendEvent func(session string, ev eventlog.Event)
var AppendEventUnique func(session string, ev eventlog.Event)

// ConsumePendingUserSource — источник user-сообщения по pending-маркеру
// (eventlog_glue.go, main).
var ConsumePendingUserSource func(session, text string) eventlog.Source

// PeakStatus / PeakEmoji — пиковые окна backend'ов (peak.go, main;).
var PeakStatus func(cfg *tconfig.Config, sessionName string, now time.Time) string
var PeakEmoji func(cfg *tconfig.Config, name string, now time.Time) string

func logDebug(format string, args ...interface{}) { DebugLog(format, args...) }

func loadConfig() (*tconfig.Config, error) {
	if LoadConfig == nil {
		return nil, errors.New("hooks: LoadConfig seam not set")
	}
	return LoadConfig()
}

func appendSessionEvent(session string, ev eventlog.Event) {
	if AppendEvent != nil {
		AppendEvent(session, ev)
	}
}

func appendSessionEventUnique(session string, ev eventlog.Event) {
	if AppendEventUnique != nil {
		AppendEventUnique(session, ev)
	}
}

func consumePendingUserSource(session, text string) eventlog.Source {
	if ConsumePendingUserSource == nil {
		return ""
	}
	return ConsumePendingUserSource(session, text)
}

func getPeakStatus(cfg *tconfig.Config, sessionName string, now time.Time) string {
	if PeakStatus == nil {
		return ""
	}
	return PeakStatus(cfg, sessionName, now)
}

func backendPeakEmoji(cfg *tconfig.Config, name string, now time.Time) string {
	if PeakEmoji == nil {
		return ""
	}
	return PeakEmoji(cfg, name, now)
}

// AnsweringMarkerTTL is the maximum age (seconds) for an answering marker file.
// If a marker is older than this, it's considered stale (hook process died without cleanup).
const AnsweringMarkerTTL int64 = 600 // 10 minutes

// IsAnsweringMarkerStale checks if an answering marker file is stale (older than TTL).
// Marker format: Unix timestamp (e.g., "1712736000").
// Old format "1" is treated as valid (backward compatibility).
// Маркер принадлежит AskUser-потоку (этот пакет), поэтому реализация живёт
// здесь; потребители — permission-хук, commands.go (cleanup), webui
// (ответ на вопрос из UI).
func IsAnsweringMarkerStale(markerPath string) bool {
	data, err := os.ReadFile(markerPath)
	if err != nil {
		return true // doesn't exist = stale
	}
	ts, err := strconv.ParseInt(strings.TrimSpace(string(data)), 10, 64)
	if err != nil {
		return false // old format "1" or unparseable = assume valid (backward compat)
	}
	return time.Now().Unix()-ts > AnsweringMarkerTTL
}

// ActiveRunTopic — топик активного прогона рецепта, который сейчас ведёт
// сессия (run.notify=own): вывод уровня сессии (зеркало промпта, 💭
// интерпретатора, ответ хода) уходит в топик прогона, а не сессии.
// Без вайринга (изолированные тесты) — 0, адресация не меняется.
var ActiveRunTopic = func(session string) int64 { return 0 }
