package hooks

// permission_gate_test.go — gated-карточка разрешения:
// pending-запрос создаётся, карточка уходит в Telegram с кнопками
// perm:allow/deny, решение хуком не принимается.

import (
	"path/filepath"
	"strings"
	"testing"

	tconfig "github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/paths"
	"github.com/MaximShalankin/godpack/internal/permissions"
	"github.com/MaximShalankin/godpack/internal/telegram"
)

func TestGatedPermissionCard(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GODPACK_HOME", home)
	t.Setenv("TGTMUX_HOME", home)

	var gotChat, gotThread int64
	var gotText string
	var gotButtons [][]telegram.InlineKeyboardButton
	old := SendPermissionCard
	SendPermissionCard = func(_ *tconfig.Config, chatID, threadID int64, text string, buttons [][]telegram.InlineKeyboardButton) (int64, error) {
		gotChat, gotThread, gotText, gotButtons = chatID, threadID, text, buttons
		return 99, nil
	}
	t.Cleanup(func() { SendPermissionCard = old })

	cfg := &tconfig.Config{GroupID: -100, ChatID: 1}
	hd := &HookData{
		ToolName: "Bash", Cwd: "/tmp/demo",
		ToolInput: HookToolInput{Raw: map[string]any{"command": "git status"}},
	}
	handleGatedPermission(cfg, hd, "demo", 7)

	if gotChat != -100 || gotThread != 7 {
		t.Fatalf("chat/thread: %d/%d", gotChat, gotThread)
	}
	if !strings.Contains(gotText, "Bash") || !strings.Contains(gotText, "demo") {
		t.Fatalf("text: %q", gotText)
	}
	if len(gotButtons) != 1 || len(gotButtons[0]) != 2 {
		t.Fatalf("buttons: %+v", gotButtons)
	}
	allow, deny := gotButtons[0][0], gotButtons[0][1]
	if !strings.HasPrefix(allow.CallbackData, "perm:allow:p_") ||
		!strings.HasPrefix(deny.CallbackData, "perm:deny:p_") {
		t.Fatalf("callbacks: %+v", gotButtons)
	}
	id := strings.TrimPrefix(allow.CallbackData, "perm:allow:")

	store := permissions.NewPendingStore(filepath.Join(paths.Home(), ".godpack", "permissions", "pending"))
	list, err := store.ListSession("demo")
	if err != nil || len(list) != 1 {
		t.Fatalf("pending: %+v err=%v", list, err)
	}
	p := list[0]
	if p.ID != id || p.Tool != "Bash" || p.MessageID != 99 || p.TopicID != 7 ||
		p.Status != permissions.PendingPending {
		t.Fatalf("pending: %+v", p)
	}
	if !strings.Contains(p.Summary, "git status") {
		t.Fatalf("summary: %q", p.Summary)
	}
}

func TestTmuxNamesSanitizeDots(t *testing.T) {
	short, full := tmuxNames("api.v2", "/tmp/proj.v2")
	if short != "claude-api_v2" || full != "claude-/tmp/proj_v2" {
		t.Fatalf("short=%q full=%q", short, full)
	}
}
