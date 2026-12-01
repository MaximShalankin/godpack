package hooks

// output_events.go — запись tool/assistant-событий в event log из
// output-хука + выжимки текста. Вынесено из eventlog_glue.go
// (волна hooks): потребители — только этот пакет; main
// пользуется TextPreview/ToolInputSummary через шимы (webui, backfill).

import (
	"crypto/sha256"
	"fmt"
	"sort"
	"strings"

	"github.com/MaximShalankin/godpack/internal/eventlog"
	"github.com/MaximShalankin/godpack/internal/textutil"
)

// TextPreview — короткая однострочная выжимка для Text tool-события.
// Реализация — internal/textutil: sessionview и другие
// потребители не должны зависеть от harness-пакета.
func TextPreview(text string, max int) string {
	return textutil.TextPreview(text, max)
}

// ToolInputSummary — стабильная (sorted) выжимка tool_input для event log.
func ToolInputSummary(raw map[string]interface{}) string {
	if len(raw) == 0 {
		return ""
	}
	keys := make([]string, 0, len(raw))
	for k := range raw {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		s := fmt.Sprintf("%v", raw[k])
		if s == "" {
			continue
		}
		if len(s) > 300 {
			s = s[:297] + "..."
		}
		parts = append(parts, k+": "+s)
	}
	return strings.Join(parts, "\n")
}

// RecordToolEvent пишет tool_started/tool_finished с input. Output не читаем
// здесь намеренно: getLastToolResult сканирует весь транскрипт, а Telegram-
// ветка ниже уже делает это для себя. AskUserQuestion не дублируем — для
// него есть отдельное question-событие permission-хука.
func RecordToolEvent(sessionName string, hookData *HookData, output string) {
	if sessionName == "" || hookData == nil || hookData.ToolName == "" {
		return
	}
	if hookData.ToolName == "AskUserQuestion" {
		return
	}
	typ := eventlog.Type("")
	switch hookData.HookEventName {
	case "PreToolUse":
		typ = eventlog.TypeToolStarted
	case "PostToolUse":
		typ = eventlog.TypeToolFinished
	default:
		return
	}
	meta := map[string]any{"tool": hookData.ToolName}
	text := hookData.ToolName
	if input := ToolInputSummary(hookData.ToolInput.Raw); input != "" {
		meta["input"] = input
		text += " · " + TextPreview(input, 160)
	}
	if output != "" {
		meta["output"] = output
	}
	appendSessionEvent(sessionName, eventlog.Event{
		Source: eventlog.SourceHook,
		Type:   typ,
		Role:   eventlog.RoleSystem,
		Text:   text,
		Meta:   meta,
	})
}

// RecordAssistantTextEvent пишет assistant_note для промежуточного текста.
// FP нормализован с Stop-хуком, поэтому повтор не задваивается.
func RecordAssistantTextEvent(sessionName, transcriptPath string) {
	if sessionName == "" || transcriptPath == "" {
		return
	}
	text, textTS, userTS := transcriptTiming(transcriptPath, false)
	if text == "" {
		return
	}
	//c: пережиток прошлого хода (текст старше последнего
	// user-сообщения) не пишем — как и Telegram-ветка 💡.
	if !userTS.IsZero() && !textTS.IsZero() && textTS.Before(userTS) {
		return
	}
	sum := sha256.Sum256([]byte(text))
	idx := getAssistantMessageCount(transcriptPath)
	appendSessionEventUnique(sessionName, eventlog.Event{
		Source: eventlog.SourceHook,
		Type:   eventlog.TypeAssistantNote,
		Role:   eventlog.RoleAssistant,
		Text:   text,
		FP:     fmt.Sprintf("%d:%x", idx, sum[:16]),
		Meta:   map[string]any{"final": false},
	})
}
