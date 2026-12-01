package hooks

// resolve_test.go — pane-резолвер сессии: две сессии с одним
// path, pane определяет точную.

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tconfig "github.com/MaximShalankin/godpack/internal/config"
)

func withPane(t *testing.T, tmuxName string, ok bool) {
	t.Helper()
	old := paneTmuxSession
	paneTmuxSession = func() (string, bool) { return tmuxName, ok }
	t.Cleanup(func() { paneTmuxSession = old })
}

func duplicatePathConfig(t *testing.T) (*tconfig.Config, string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	return &tconfig.Config{Sessions: map[string]*tconfig.SessionInfo{
		"sx-alpha": {TopicID: 1111, Path: dir},
		"sx-beta":  {TopicID: 2222, Path: dir},
	}}, dir
}

func TestResolveSessionPrefersPane(t *testing.T) {
	cfg, dir := duplicatePathConfig(t)
	withPane(t, "claude-sx-beta", true)

	for i := 0; i < 100; i++ {
		name, topicID, found := resolveSession(cfg, dir)
		if !found || name != "sx-beta" || topicID != 2222 {
			t.Fatalf("pane resolution = (%q,%d,%v), want sx-beta/2222/true (iteration %d)", name, topicID, found, i)
		}
	}
}

func TestResolveSessionPaneWinsOnSubdirCwd(t *testing.T) {
	cfg, dir := duplicatePathConfig(t)
	withPane(t, "claude-sx-alpha", true)

	name, topicID, found := resolveSession(cfg, filepath.Join(dir, "sub"))
	if !found || name != "sx-alpha" || topicID != 1111 {
		t.Fatalf("pane resolution from subdir = (%q,%d,%v), want sx-alpha/1111/true", name, topicID, found)
	}
}

func TestResolveSessionFallsBackWhenPaneOutsideConfig(t *testing.T) {
	cfg, dir := duplicatePathConfig(t)
	withPane(t, "claude-some-other-session", true)

	// Fallback детерминирован: лексикографически первый ключ.
	name, topicID, found := resolveSession(cfg, dir)
	if !found || name != "sx-alpha" || topicID != 1111 {
		t.Fatalf("fallback = (%q,%d,%v), want sx-alpha/1111/true", name, topicID, found)
	}
}

func TestResolveSessionFallsBackOnPathMismatch(t *testing.T) {
	cfg, dir := duplicatePathConfig(t)
	withPane(t, "claude-sx-beta", true)
	// pane от другой сессии с тем же именем, но другим path (конфиг
	// изменился после старта pane) — доверять pane нельзя.
	cfg.Sessions["sx-beta"].Path = filepath.Join(dir, "elsewhere")

	name, topicID, found := resolveSession(cfg, dir)
	if !found || name != "sx-alpha" || topicID != 1111 {
		t.Fatalf("path-mismatch fallback = (%q,%d,%v), want sx-alpha/1111/true", name, topicID, found)
	}
}

func TestResolveSessionFallsBackWithoutPane(t *testing.T) {
	cfg, dir := duplicatePathConfig(t)
	withPane(t, "", false)

	name, topicID, found := resolveSession(cfg, dir)
	if !found || name != "sx-alpha" || topicID != 1111 {
		t.Fatalf("no-pane fallback = (%q,%d,%v), want sx-alpha/1111/true", name, topicID, found)
	}
}

// TestResolveSessionRunTopicOverride (run.notify=own, 2026-11-17):
// пока сессия ведёт прогон с собственным топиком, resolveSession
// отдаёт топик прогона; шов не установлен — топик сессии.
func TestResolveSessionRunTopicOverride(t *testing.T) {
	cfg := &tconfig.Config{Sessions: map[string]*tconfig.SessionInfo{
		"worm-host": {TopicID: 101, Path: "/tmp/proj"},
	}}
	orig := ActiveRunTopic
	defer func() { ActiveRunTopic = orig }()

	ActiveRunTopic = func(string) int64 { return 0 }
	name, topic, ok := resolveSession(cfg, "/tmp/proj")
	if !ok || name != "worm-host" || topic != 101 {
		t.Fatalf("без прогона: %q %d %v", name, topic, ok)
	}

	ActiveRunTopic = func(s string) int64 {
		if s == "worm-host" {
			return 585625
		}
		return 0
	}
	_, topic, _ = resolveSession(cfg, "/tmp/proj")
	if topic != 585625 {
		t.Fatalf("топик прогона не подменён: %d", topic)
	}
}

// --- S1: неоднозначный fallback (дубль path, pane сбойнул) ---

// Сценарий: pane-резолв сбоит у основной сессии, cwd делит
// recipe-ключ (лексикографически первый) и основную. Fallback обязан
// выбрать основную и оставить видимую строку в debug-логе.
func TestResolveSessionAmbiguousFallbackPrefersNonRecipeAndLogs(t *testing.T) {
	dir := t.TempDir()
	cfg := &tconfig.Config{Sessions: map[string]*tconfig.SessionInfo{
		"aaa-worm": {TopicID: 585625, Path: dir, Recipe: "bookworm-demo"},
		"zzz-main": {TopicID: 101747, Path: dir},
	}}
	withPane(t, "", false)

	var lines []string
	oldLog := DebugLog
	DebugLog = func(format string, args ...any) { lines = append(lines, fmt.Sprintf(format, args...)) }
	t.Cleanup(func() { DebugLog = oldLog })

	for i := 0; i < 50; i++ {
		name, topicID, found := resolveSession(cfg, dir)
		if !found || name != "zzz-main" || topicID != 101747 {
			t.Fatalf("ambiguous fallback = (%q,%d,%v), want zzz-main/101747 (iteration %d)", name, topicID, found, i)
		}
	}
	if len(lines) == 0 {
		t.Fatal("неоднозначный fallback не залогирован (resolve:fallback ambiguous)")
	}
	if !strings.Contains(lines[0], "resolve:fallback ambiguous") || !strings.Contains(lines[0], "zzz-main") {
		t.Fatalf("строка лога неожиданна: %q", lines[0])
	}
}

// Однозначный fallback (одна сессия на cwd, pane вне tmux — CLI/контейнер)
// не мусорит в лог.
func TestResolveSessionUnambiguousFallbackSilent(t *testing.T) {
	dir := t.TempDir()
	cfg := &tconfig.Config{Sessions: map[string]*tconfig.SessionInfo{
		"solo": {TopicID: 42, Path: dir},
	}}
	withPane(t, "", false)

	var lines []string
	oldLog := DebugLog
	DebugLog = func(format string, args ...any) { lines = append(lines, fmt.Sprintf(format, args...)) }
	t.Cleanup(func() { DebugLog = oldLog })

	name, topicID, found := resolveSession(cfg, dir)
	if !found || name != "solo" || topicID != 42 {
		t.Fatalf("unambiguous fallback = (%q,%d,%v), want solo/42", name, topicID, found)
	}
	if len(lines) != 0 {
		t.Fatalf("однозначный fallback не должен логироваться: %v", lines)
	}
}
