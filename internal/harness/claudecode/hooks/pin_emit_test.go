package hooks

import (
	"testing"

	tconfig "github.com/MaximShalankin/godpack/internal/config"
)

func TestEmitAgentEventCanonical(t *testing.T) {
	old := EmitPin
	defer func() { EmitPin = old }()
	var got PinEvent
	EmitPin = func(_ *tconfig.Config, ev PinEvent) { got = ev }

	hd := &HookData{HookEventName: "PostToolUse", ToolName: "Bash"}
	emitAgentEvent(&tconfig.Config{}, hd, "demo", "tool_end", map[string]any{"ok": true})

	if got.Event != "tool_end" || got.Session != "demo" || got.Source != "hook:PostToolUse" {
		t.Fatalf("event=%+v", got)
	}
	if got.Payload["event"] != "tool_end" || got.Payload["tool"] != "Bash" || got.Payload["ok"] != true {
		t.Fatalf("payload=%v", got.Payload)
	}
	if got.Payload["harness_event"] != "PostToolUse" {
		t.Fatalf("harness_event=%v", got.Payload["harness_event"])
	}
}

func TestEmitQuestionPendingKinds(t *testing.T) {
	old := EmitPin
	defer func() { EmitPin = old }()
	var got []PinEvent
	EmitPin = func(_ *tconfig.Config, ev PinEvent) { got = append(got, ev) }

	emitQuestionPending(&tconfig.Config{}, "demo", &HookData{ToolName: "Bash"})
	emitQuestionPending(&tconfig.Config{}, "demo", &HookData{
		ToolName:  "AskUserQuestion",
		ToolInput: HookToolInput{Questions: []HookQuestion{{}, {}}},
	})

	if len(got) != 2 {
		t.Fatalf("events=%d", len(got))
	}
	if got[0].Pin != "in.session.question" || got[0].Payload["kind"] != "permission" ||
		got[0].Payload["status"] != "pending" || got[0].Payload["tool"] != "Bash" {
		t.Fatalf("permission: %+v", got[0])
	}
	if got[1].Payload["kind"] != "ask_user" || got[1].Payload["questions"] != 2 ||
		got[1].Payload["status"] != "pending" {
		t.Fatalf("ask_user: %+v", got[1])
	}
}

func TestEmitDedicatedPinCarriesPin(t *testing.T) {
	old := EmitPin
	defer func() { EmitPin = old }()
	var got PinEvent
	EmitPin = func(_ *tconfig.Config, ev PinEvent) { got = ev }

	emitDedicatedPin(&tconfig.Config{}, "demo", "in.vault.note", map[string]any{"path": "vault/a.md"})

	if got.Pin != "in.vault.note" || got.Session != "demo" || got.Source != "hook" {
		t.Fatalf("event=%+v", got)
	}
	if got.Payload["path"] != "vault/a.md" || got.Payload["origin"] != "native" ||
		got.Payload["observation_method"] != "hook" {
		t.Fatalf("payload=%v", got.Payload)
	}
}

func TestEmitAgentEventNilSeam(t *testing.T) {
	old := EmitPin
	defer func() { EmitPin = old }()
	EmitPin = nil
	emitAgentEvent(&tconfig.Config{}, &HookData{HookEventName: "Stop"}, "demo", "turn_end", nil)
}
