package hooks

// pin_emit.go — канонические события harness'а для in.agent.event
//. Шов EmitPin ставит main (best-effort HTTP POST в
// локальный API пинов); в тестах шов не установлен — no-op.

import (
	"strings"

	tconfig "github.com/MaximShalankin/godpack/internal/config"
)

// PinEvent — событие, которое main превращает в in-пин.
type PinEvent struct {
	// Pin — пусто = in.agent.event; иначе выделенный in-пин
	// (in.vault.note, in.session.question;).
	Pin     string
	Event   string // session_start|turn_start|turn_end|tool_start|tool_end|notification|question|permission
	Session string
	Source  string
	Payload map[string]any
}

// EmitPin — шов на main. Не установлен — события не эмитятся.
var EmitPin func(cfg *tconfig.Config, ev PinEvent)

// emitAgentEvent нормализует событие хука. Пинсы работают независимо от
// Telegram: вызывать до проверок GroupID/topic.
func emitAgentEvent(config *tconfig.Config, hd *HookData, session, event string, payload map[string]any) {
	if EmitPin == nil || config == nil || session == "" {
		return
	}
	if payload == nil {
		payload = map[string]any{}
	}
	payload["event"] = event
	payload["origin"] = "native"
	payload["observation_method"] = "hook"
	source := "hook"
	if hd != nil {
		if hd.HookEventName != "" {
			source = "hook:" + hd.HookEventName
		}
		payload["harness_event"] = hd.HookEventName
		if hd.ToolName != "" {
			payload["tool"] = hd.ToolName
		}
	}
	EmitPin(config, PinEvent{Event: event, Session: session, Source: source, Payload: payload})
}

// emitDedicatedPin — событие выделенного in-пина (:
// in.vault.note, in.session.question). Тот же шов, что и у
// in.agent.event: best-effort, fail-open, хук не ждёт listener.
func emitDedicatedPin(config *tconfig.Config, session, pin string, payload map[string]any) {
	if EmitPin == nil || config == nil || session == "" || pin == "" {
		return
	}
	if payload == nil {
		payload = map[string]any{}
	}
	payload["origin"] = "native"
	payload["observation_method"] = "hook"
	EmitPin(config, PinEvent{Pin: pin, Session: session, Source: "hook", Payload: payload})
}

// emitQuestionPending — in.session.question: вопрос/разрешение отправлен
// . Содержимое вопроса не дублируем — только вид и счётчик.
func emitQuestionPending(config *tconfig.Config, session string, hd *HookData) {
	payload := map[string]any{"kind": "permission", "status": "pending", "tool": hd.ToolName}
	if hd.ToolName == "AskUserQuestion" {
		payload["kind"] = "ask_user"
		payload["questions"] = len(hd.ToolInput.Questions)
	}
	emitDedicatedPin(config, session, "in.session.question", payload)
}

// pinPreview обрезает текст до n рун (payload не должен раздуваться).
func pinPreview(s string, n int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= n {
		return string(r)
	}
	return string(r[:n]) + "…"
}
