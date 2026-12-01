// Package interp — LLM hook-interpretation: короткая
// человекочитаемая заметка о том, что Claude Code делает прямо сейчас,
// добавляется к не-финальным Telegram-сообщениям.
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
//
// Пакет держит контракт: конфиг-дефолты и триггеры, очередь, накопление
// статистики, JSONL-аналитику и клиент ollama. Воркер, keep-alive и
// отправка сообщений живут в main (нужны sendMessage/currentConfig/
// appendSessionEvent до волн hooks/actions) Р1.1.
package interp

import (
	"fmt"
	"strings"

	tconfig "github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/paths"
)

const (
	QueuePath     = "/tmp/godpack-interp-queue.log"
	QueueBusyPath = QueuePath + ".processing"
	StaleAfter    = 60 // секунд — старше не интерпретируем

	OllamaDefaultURL = "http://127.0.0.1:11434/api/chat"

	DefaultModel = "qwen3.5:0.8b"
	// Промпт выбран prompt-test'ом на реальных payload'ах (2026-08-20,
	// /tmp/ollbench/prompt-test*.py): V5-база + настоящее время.
	DefaultSystemPrompt = "Ты — интерпретатор действий Агента. Ответь ОДНОЙ короткой фразой по-русски, до 8 слов, в настоящем времени: что прямо сейчас делает Агент. Только фраза, без пояснений и списков."
)

// Item is one queued interpretation request (one JSON line in the queue file).
type Item struct {
	TS       int64  `json:"ts"`
	Type     string `json:"type"` // "pretool" | "assistant_text"
	Session  string `json:"session"`
	ChatID   int64  `json:"chat_id"`
	ThreadID int64  `json:"thread_id"`
	Prompt   string `json:"prompt"`  // model input: "Событие: ..." (truncated by worker)
	Message  string `json:"message"` // Telegram message body without the note
}

// EffectiveConfig applies defaults over the raw config.
func EffectiveConfig(cfg *tconfig.Config) tconfig.InterpreterConfig {
	ic := cfg.Interpreter
	if ic.Model == "" {
		ic.Model = DefaultModel
	}
	if ic.BaseURL == "" { // Р3.3: настраиваемый endpoint ollama
		ic.BaseURL = OllamaDefaultURL
	}
	if ic.SystemPrompt == "" {
		ic.SystemPrompt = DefaultSystemPrompt
	}
	if ic.Temperature == 0 {
		ic.Temperature = 0.7
	}
	if ic.NumPredict == 0 {
		ic.NumPredict = 64
	}
	if ic.NumCtx == 0 {
		ic.NumCtx = 4096
	}
	if ic.KeepAlive == "" {
		ic.KeepAlive = "10m"
	}
	if ic.MaxWaitMs == 0 {
		ic.MaxWaitMs = 1000
	}
	if ic.TruncateInput == 0 {
		ic.TruncateInput = 200
	}
	return ic
}

// TriggerForItem maps queue item types to trigger config keys:
// hook'и кладут в очередь тип "pretool", а конфиг-триггер называется
// "pretooluse" (имя hook-события Claude Code). Без маппинга воркер искал
// бы триггер "pretool" и интерпретация молча отключалась (регрессия
// поймана live 2026-08-19 после смены дефолта триггеров).
func TriggerForItem(itemType string) string {
	if itemType == "pretool" {
		return "pretooluse"
	}
	return itemType
}

// TriggerEnabled reports whether the given hook trigger should be
// interpreted. По умолчанию интерпретируются только 🔧 PreToolUse;
// assistant_text (💡) шлётся напрямую из hook'а без 💭-заметки (решение юзера
// 2026-08-19, H4), stop — никогда. Значения можно переопределить
// через config.Interpreter.Triggers.
func TriggerEnabled(cfg *tconfig.Config, trigger string) bool {
	if cfg == nil || !cfg.Interpreter.Enabled {
		return false
	}
	if cfg.Interpreter.Triggers == nil {
		return trigger == "pretooluse"
	}
	v, ok := cfg.Interpreter.Triggers[trigger]
	if !ok {
		return trigger == "pretooluse"
	}
	return v
}

// Warnings — конфиг-комбинации, которые заведомо ломают интерпретатор
// (warn-only, паттерн/). Возвращает тексты без
// префикса: печатает вызывающий.
func Warnings(cfg *tconfig.Config) []string {
	ic := cfg.Interpreter
	if !ic.Enabled {
		return nil
	}
	var out []string
	if ic.Temperature != 0 && ic.Temperature < 0.5 {
		out = append(out, fmt.Sprintf("interpreter.temperature=%v < 0.5 — риск thinking-петли у qwen3.5 (Phase 2)", ic.Temperature))
	}
	if ic.Triggers != nil && ic.Triggers["stop"] {
		out = append(out, "interpreter.triggers.stop=true — финальные ✅ не интерпретируются по постановке")
	}
	if strings.Contains(ic.Model, "qwen3-vl") {
		out = append(out, fmt.Sprintf("interpreter.model=%q — qwen3-vl не отключает thinking, интерпретатор работать не будет (Phase 2)", ic.Model))
	}
	return out
}

// NoteFile returns the note-cache path for a sent 🔧 message.
// Read by the PostToolUse hook so its edit does not erase the note.
// D3: per-session run-dir (host-воркер и контейнерный хук
// видят один смонтированный каталог); раньше — os.TempDir, в контейнере
// недоступный host'у.
func NoteFile(session string, msgID int64) string {
	return paths.RunFileFor(session, fmt.Sprintf("godpack-note-%s-%d", session, msgID))
}

// PrependNote inserts the note right after the ✅/💡 header line (if
// present) or at the very beginning of the message.
func PrependNote(message, note string) string {
	noteLine := "💭 " + note
	if strings.HasPrefix(message, "✅") || strings.HasPrefix(message, "💡") {
		if idx := strings.Index(message, "\n\n"); idx > 0 {
			return message[:idx+2] + noteLine + "\n\n" + message[idx+2:]
		}
	}
	return noteLine + "\n\n" + message
}
