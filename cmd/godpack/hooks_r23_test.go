package main

//: тесты чистых частей, выделенных из handlePermissionHook /
// handleOutputHook (кнопки, форматирование, резолв tmux-имени).

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestSingleSelectButtons(t *testing.T) {
	opts := []HookOption{
		{Label: "Да", Description: "first"},
		{Label: "", Description: "пустой label — пропускается"},
		{Label: "Нет", Description: "second"},
	}
	buttons := singleSelectButtons("sess", 0, 2, opts)
	if len(buttons) != 2 {
		t.Fatalf("buttons = %d, want 2 (пустой label пропущен)", len(buttons))
	}
	if buttons[0][0].Text != "Да" || buttons[0][0].CallbackData != "sess:0:2:0" {
		t.Errorf("button[0] = %+v", buttons[0][0])
	}
	// optionIndex — индекс в ИСХОДНОМ массиве опций (пустой label пропущен
	// кнопкой, но нумерация не сдвигается: ответ должен маппиться на опцию
	// диалога Claude).
	if buttons[1][0].CallbackData != "sess:0:2:2" {
		t.Errorf("button[1] callback = %q, want sess:0:2:2 (исходный индекс)", buttons[1][0].CallbackData)
	}

	// Лимит Telegram callback_data — 64 байта: длинное имя сессии укорачивается.
	long := strings.Repeat("s", 80)
	capped := singleSelectButtons(long, 0, 1, []HookOption{{Label: "x"}})
	if n := len(capped[0][0].CallbackData); n != 64 {
		t.Errorf("callback len = %d, want 64 (cap)", n)
	}
}

func TestWithSkipButton(t *testing.T) {
	buttons := withSkipButton(nil, "sess")
	if len(buttons) != 1 || buttons[0][0].Text != "⏭ Skip" || buttons[0][0].CallbackData != "skip:sess" {
		t.Errorf("withSkipButton(nil) = %+v", buttons)
	}
}

func TestMultiselectButtons(t *testing.T) {
	isolateHome(t) // D-3: state-файл в реальном GODPACK_HOME
	session := fmt.Sprintf("r23ms%d", time.Now().UnixNano())
	t.Cleanup(func() { deleteMultiSelectStateFile(session, 1) }) // qIdx=1 — фактически записанный
	opts := []HookOption{{Label: "a"}, {Label: "b"}, {Label: ""}}
	buttons := multiselectButtons(session, 1, opts)
	// 2 опции + Submit; пустой label пропущен
	if len(buttons) != 3 {
		t.Fatalf("buttons = %d, want 3 (2 опции + submit)", len(buttons))
	}
	if buttons[0][0].Text != "☐ a" || buttons[0][0].CallbackData != fmt.Sprintf("ms:%s:1:0", session) {
		t.Errorf("button[0] = %+v", buttons[0][0])
	}
	last := buttons[len(buttons)-1][0]
	if last.Text != "✓ Submit" || last.CallbackData != fmt.Sprintf("ms:%s:1:-1", session) {
		t.Errorf("submit = %+v", last)
	}
}

func TestFormatToolInputInfo(t *testing.T) {
	hd := &HookData{}
	if got := formatToolInputInfo(hd); got != "" {
		t.Errorf("empty raw = %q, want empty", got)
	}
	hd.ToolInput.Raw = map[string]interface{}{
		"command": "ls -la",
		"long":    strings.Repeat("x", 150),
	}
	got := formatToolInputInfo(hd)
	if !strings.Contains(got, "command: ls -la") {
		t.Errorf("missing command: %q", got)
	}
	if !strings.Contains(got, "long: "+strings.Repeat("x", 97)+"...") {
		t.Errorf("long value not truncated to 97+...: %q", got[:80])
	}
}

func TestResolveTmuxSessionName(t *testing.T) {
	// Уникальные имена: таких tmux-сессий точно нет → дефолт на короткое имя.
	session := fmt.Sprintf("r23res%d", time.Now().UnixNano())
	if got := resolveTmuxSessionName(session, "/tmp/r23-cwd"); got != "claude-"+session {
		t.Errorf("resolveTmuxSessionName = %q, want short name default", got)
	}
}
