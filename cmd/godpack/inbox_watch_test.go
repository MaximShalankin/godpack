package main

// Тесты доставки/действий inbox-watcher'а. Политика (режимы, poll, state,
// prompt, lazy) тестируется в internal/inbox; здесь — glue пакета main:
// deliverUserText-обёртка, действие /inbox и хук-инъекции в контекст.

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/MaximShalankin/godpack/internal/eventlog"
)

func writeInboxTestMessage(t *testing.T, project, name, kind, status, from, title string) {
	t.Helper()
	dir := filepath.Join(project, "inbox")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	b.WriteString("---\nproto: 1\n")
	if kind != "" {
		fmt.Fprintf(&b, "kind: %s\n", kind)
	}
	fmt.Fprintf(&b, "from: %s\nto: project\ndate: 2026-10-28\n", from)
	if status != "" {
		fmt.Fprintf(&b, "status: %s\n", status)
	}
	b.WriteString("---\n\n# ")
	b.WriteString(title)
	b.WriteString("\n\nтело сообщения\n")
	if err := os.WriteFile(filepath.Join(dir, name), []byte(b.String()), 0644); err != nil {
		t.Fatal(err)
	}
}

func inboxTestConfig(projects map[string]string, modes map[string]string) *Config {
	cfg := &Config{Sessions: map[string]*SessionInfo{}}
	for name, path := range projects {
		cfg.Sessions[name] = &SessionInfo{TopicID: 7, Path: path, InboxMode: modes[name]}
	}
	return cfg
}

func TestDeliverInboxNoticeForce(t *testing.T) {
	isolateHome(t)
	var gotSession, gotText string
	w := &inboxWatcher{deliver: func(_ *Config, session, text string, _ eventlog.Source, _ func(string)) (DeliveryResult, error) {
		gotSession, gotText = session, text
		return DeliveryResult{Kind: DeliveryStarted, AutoStarted: true}, nil
	}}
	cfg := inboxTestConfig(map[string]string{"p": t.TempDir()}, map[string]string{"p": InboxModeForce})
	state := &inboxWatchState{Projects: map[string]*inboxProjectState{
		"p": {Mode: InboxModeForce, Seen: map[string]bool{}},
	}}
	now := time.Now()
	w.deliverInboxNotice(cfg, inboxNotice{
		Session: "p",
		Mode:    InboxModeForce,
		Files:   []inboxPendingFile{{Name: "f.md", From: "a", Title: "Задача"}},
	}, state, now)

	if gotSession != "p" || !strings.Contains(gotText, "Режим force") {
		t.Fatalf("delivery session=%q text=%q", gotSession, gotText)
	}
	if !state.Projects["p"].Seen["f.md"] || state.Projects["p"].LastNotice == 0 {
		t.Fatalf("state not updated: %+v", state.Projects["p"])
	}
}

func TestActionInboxSetsModeAndPersists(t *testing.T) {
	home := isolateHome(t)
	project := filepath.Join(home, "project")
	if err := os.MkdirAll(filepath.Join(project, "inbox"), 0755); err != nil {
		t.Fatal(err)
	}
	writeInboxTestMessage(t, project, "2026-10-28_from-a_new.md", "request", "actual", "a", "Новое")
	cfg := &Config{
		Enabled:  true,
		Sessions: map[string]*SessionInfo{"p": {TopicID: 7, Path: project}},
	}
	io := &fakeActionIO{}
	ctx := &ActionContext{Config: cfg, Session: "p", Source: eventlog.SourceTelegram, IO: io}

	if err := actionInbox(ctx, "force"); err != nil {
		t.Fatal(err)
	}
	if cfg.Sessions["p"].InboxMode != InboxModeForce {
		t.Fatalf("mode=%q", cfg.Sessions["p"].InboxMode)
	}
	data, err := os.ReadFile(filepath.Join(home, ".godpack.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"inbox_mode": "force"`) {
		t.Fatalf("config not persisted: %s", data)
	}

	io.info = nil
	if err := actionInbox(ctx, ""); err != nil {
		t.Fatal(err)
	}
	if len(io.info) == 0 || !strings.Contains(io.info[0], "Inbox policy: force") {
		t.Fatalf("status output: %v", io.info)
	}

	io.errs = nil
	if err := actionInbox(ctx, "bogus"); err == nil || len(io.errs) == 0 {
		t.Fatal("invalid mode must error")
	}
}

func TestDispatchInboxCommand(t *testing.T) {
	home := isolateHome(t)
	project := filepath.Join(home, "project")
	if err := os.MkdirAll(filepath.Join(project, "inbox"), 0755); err != nil {
		t.Fatal(err)
	}
	writeTestConfig(t, home, "p", project, true)
	io := &fakeActionIO{}

	handled, cfg := dispatchTelegramActionWithIO(nil, 1, 7, true, "/inbox force", io, "")
	if !handled || cfg == nil {
		t.Fatalf("handled=%v cfg=%v", handled, cfg)
	}
	if cfg.Sessions["p"].InboxMode != InboxModeForce {
		t.Fatalf("mode=%q", cfg.Sessions["p"].InboxMode)
	}
	if len(io.info) == 0 || !strings.Contains(io.info[0], "force") {
		t.Fatalf("info=%v", io.info)
	}
}

func TestActionInboxRequiresSessionTopic(t *testing.T) {
	io := &fakeActionIO{}
	ctx := &ActionContext{Config: &Config{Sessions: map[string]*SessionInfo{}}, IO: io}
	if err := actionInbox(ctx, "lazy"); err == nil || len(io.errs) == 0 {
		t.Fatal("no session must error")
	}
}

func TestSessionStartInboxPolicyOffAndLazy(t *testing.T) {
	for _, mode := range []string{InboxModeOff, InboxModeLazy} {
		t.Run(mode, func(t *testing.T) {
			home := isolateHome(t)
			project := filepath.Join(home, "project")
			session := "inbox-sessionstart-" + mode
			writeInboxTestMessage(t, project, "2026-10-28_from-a_new.md", "request", "actual", "a", "Новое")
			writeTestConfig(t, home, session, project, false) // enabled=false: локальная сводка не должна зависеть
			cfg, err := loadConfig()
			if err != nil {
				t.Fatal(err)
			}
			cfg.Sessions[session].InboxMode = mode
			if err := saveConfig(cfg); err != nil {
				t.Fatal(err)
			}
			os.Remove(inboxLazyMarkerPath(session))

			payload, _ := json.Marshal(map[string]any{"cwd": project, "hook_event_name": "SessionStart"})
			out := captureStdout(t, func() error {
				return withStdin(t, string(payload), handleSessionStartHook)
			})
			has := strings.Contains(out, "📬 inbox")
			if mode == InboxModeOff && has {
				t.Fatalf("off must suppress summary, got: %s", out)
			}
			if mode == InboxModeLazy && !has {
				t.Fatalf("lazy must print summary, got: %s", out)
			}
		})
	}
}

func TestPromptHookLazyInjection(t *testing.T) {
	home := isolateHome(t)
	project := filepath.Join(home, "project")
	session := "inbox-prompt-lazy"
	writeInboxTestMessage(t, project, "2026-10-28_from-a_new.md", "request", "actual", "a", "Новое")
	writeTestConfig(t, home, session, project, false)
	cfg, err := loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	cfg.Sessions[session].InboxMode = InboxModeLazy
	if err := saveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	marker := inboxLazyMarkerPath(session)
	os.Remove(marker)
	defer os.Remove(marker)
	os.Remove("/tmp/godpack-busy-" + session)
	defer os.Remove("/tmp/godpack-busy-" + session)

	payload, _ := json.Marshal(map[string]any{
		"cwd":             project,
		"prompt":          "hello",
		"hook_event_name": "UserPromptSubmit",
	})
	out := captureStdout(t, func() error {
		return withStdin(t, string(payload), handlePromptHook)
	})
	if !strings.Contains(out, "📬 inbox") {
		t.Fatalf("lazy prompt must inject summary, got: %s", out)
	}

	out = captureStdout(t, func() error {
		return withStdin(t, string(payload), handlePromptHook)
	})
	if strings.Contains(out, "📬 inbox") {
		t.Fatalf("duplicate injection must be suppressed, got: %s", out)
	}
}

func captureStdout(t *testing.T, fn func() error) string {
	t.Helper()
	old := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	runErr := fn()
	w.Close()
	os.Stdout = old
	data, _ := io.ReadAll(r)
	if runErr != nil {
		t.Fatalf("hook error: %v", runErr)
	}
	return string(data)
}
