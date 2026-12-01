package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MaximShalankin/godpack/internal/eventlog"
)

func writeTestConfig(t *testing.T, home, session, projectPath string, enabled bool) {
	t.Helper()
	cfg := map[string]any{
		"bot_token": "test",
		"chat_id":   int64(1),
		"group_id":  int64(-100),
		"enabled":   enabled,
		"sessions": map[string]any{
			session: map[string]any{
				"topic_id": int64(7),
				"path":     projectPath,
			},
		},
	}
	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".godpack.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
}

func withStdin(t *testing.T, input string, fn func() error) error {
	t.Helper()
	old := os.Stdin
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdin = r
	defer func() { os.Stdin = old }()
	go func() {
		_, _ = w.WriteString(input)
		w.Close()
	}()
	return fn()
}

func TestHandlePromptHookRecordsWhenBotDisabled(t *testing.T) {
	home := isolateHome(t)
	project := filepath.Join(home, "project")
	if err := os.MkdirAll(project, 0755); err != nil {
		t.Fatal(err)
	}
	writeTestConfig(t, home, "eventlog-test", project, false)
	os.Remove("/tmp/godpack-busy-eventlog-test")
	defer os.Remove("/tmp/godpack-busy-eventlog-test")

	if err := markPendingUserSource("eventlog-test", "hello", eventlog.SourceTelegram); err != nil {
		t.Fatal(err)
	}
	payload, _ := json.Marshal(map[string]any{
		"cwd":             project,
		"prompt":          "hello",
		"hook_event_name": "UserPromptSubmit",
	})
	if err := withStdin(t, string(payload), handlePromptHook); err != nil {
		t.Fatal(err)
	}

	l, err := eventlog.Default()
	if err != nil {
		t.Fatal(err)
	}
	res, err := l.ReadTail("eventlog-test", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Events) != 1 {
		t.Fatalf("events=%d, want 1: %+v", len(res.Events), res.Events)
	}
	ev := res.Events[0]
	if ev.Type != eventlog.TypeUserMessage || ev.Text != "hello" {
		t.Fatalf("event=%+v", ev)
	}
	if ev.Source != eventlog.SourceTelegram {
		t.Fatalf("source=%q, want telegram", ev.Source)
	}
}

func TestHandleStopHookRecordsWhenBotDisabled(t *testing.T) {
	home := isolateHome(t)
	project := filepath.Join(home, "project")
	if err := os.MkdirAll(project, 0755); err != nil {
		t.Fatal(err)
	}
	writeTestConfig(t, home, "eventlog-test", project, false)
	transcript := filepath.Join(home, "transcript.jsonl")
	if err := os.WriteFile(transcript, []byte(
		`{"type":"assistant","timestamp":"2026-10-26T10:00:00Z","message":{"content":[{"type":"text","text":"final answer"}]}}`+"\n",
	), 0600); err != nil {
		t.Fatal(err)
	}
	payload, _ := json.Marshal(map[string]any{
		"cwd":             project,
		"transcript_path": transcript,
		"hook_event_name": "Stop",
	})
	if err := withStdin(t, string(payload), handleHook); err != nil {
		t.Fatal(err)
	}
	// Повторный Stop не должен задвоить событие (unique по fp).
	if err := withStdin(t, string(payload), handleHook); err != nil {
		t.Fatal(err)
	}

	l, err := eventlog.Default()
	if err != nil {
		t.Fatal(err)
	}
	res, err := l.ReadTail("eventlog-test", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Events) != 1 {
		t.Fatalf("events=%d, want 1: %+v", len(res.Events), res.Events)
	}
	ev := res.Events[0]
	if ev.Type != eventlog.TypeAssistantMessage || ev.Text != "final answer" {
		t.Fatalf("event=%+v", ev)
	}
	if final, _ := ev.Meta["final"].(bool); !final {
		t.Fatalf("final meta missing: %+v", ev.Meta)
	}
}

func TestErrorWatchRecordsWhenBotDisabled(t *testing.T) {
	isolateHome(t)
	session := "eventlog-error-test"
	defer os.Remove("/tmp/godpack-apierror-" + session)
	cfg := &Config{Enabled: false, GroupID: -100, Sessions: map[string]*SessionInfo{session: {TopicID: 1}}}
	sent := map[string]bool{}
	changed := false
	line := []byte(`{"type":"assistant","message":{"content":[{"type":"text","text":"API Error: boom"}]}}`)
	scanTranscriptLineForError(cfg, session, 1, line, sent, &changed)
	if !changed {
		t.Fatal("sentChanged=false")
	}
	l, err := eventlog.Default()
	if err != nil {
		t.Fatal(err)
	}
	res, err := l.ReadTail(session, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Events) != 1 || res.Events[0].Type != eventlog.TypeSystem {
		t.Fatalf("events=%+v", res.Events)
	}
	if kind, _ := res.Events[0].Meta["kind"].(string); kind != "api_error" {
		t.Fatalf("meta=%+v", res.Events[0].Meta)
	}
}

func TestRecordToolEvent(t *testing.T) {
	isolateHome(t)
	hd := &HookData{
		HookEventName: "PreToolUse",
		ToolName:      "Read",
	}
	hd.ToolInput.Raw = map[string]interface{}{"file_path": "/tmp/x"}
	recordToolEvent("s", hd, "")

	l, err := eventlog.Default()
	if err != nil {
		t.Fatal(err)
	}
	res, err := l.ReadTail("s", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Events) != 1 {
		t.Fatalf("events=%d", len(res.Events))
	}
	ev := res.Events[0]
	if ev.Type != eventlog.TypeToolStarted || ev.Meta["tool"] != "Read" {
		t.Fatalf("event=%+v", ev)
	}
	input, _ := ev.Meta["input"].(string)
	if !strings.Contains(input, "file_path") {
		t.Fatalf("input=%q", input)
	}

	// AskUserQuestion не дублируется tool-событием — у него question-событие.
	recordToolEvent("s", &HookData{HookEventName: "PreToolUse", ToolName: "AskUserQuestion"}, "")
	res, err = l.ReadTail("s", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Events) != 1 {
		t.Fatalf("AskUserQuestion tool event added: %+v", res.Events)
	}
}

func TestRecordAssistantTextEvent(t *testing.T) {
	isolateHome(t)
	path := writeTranscript(t,
		`{"type":"assistant","timestamp":"2026-10-26T10:00:00Z","message":{"content":[{"type":"text","text":"hello"}]}}`,
	)
	recordAssistantTextEvent("s", path)
	recordAssistantTextEvent("s", path) // unique

	l, err := eventlog.Default()
	if err != nil {
		t.Fatal(err)
	}
	res, err := l.ReadTail("s", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Events) != 1 {
		t.Fatalf("events=%d, want 1: %+v", len(res.Events), res.Events)
	}
	ev := res.Events[0]
	if ev.Type != eventlog.TypeAssistantNote || ev.Text != "hello" {
		t.Fatalf("event=%+v", ev)
	}
}
