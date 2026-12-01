package main

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/MaximShalankin/godpack/internal/actions"
	"github.com/MaximShalankin/godpack/internal/eventlog"
	"github.com/MaximShalankin/godpack/internal/paths"
)

func TestDeliverUserTextAnsweringMode(t *testing.T) {
	isolateHome(t)
	session := "eventlog-action-test"
	marker := paths.RunFileFor(session, "godpack-answering-"+session)
	answers := paths.RunFileFor(session, "godpack-answers-"+session)
	os.RemoveAll(answers)
	defer os.Remove(marker)
	defer os.RemoveAll(answers)

	if err := os.MkdirAll(filepath.Dir(marker), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(marker, []byte(strconv.FormatInt(time.Now().Unix(), 10)), 0600); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{Sessions: map[string]*SessionInfo{
		session: {TopicID: 1, Path: t.TempDir()},
	}}
	res, err := deliverUserText(cfg, session, "my answer", eventlog.SourceUI, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Kind != DeliveryAnswerSaved || res.QuestionIndex != 0 {
		t.Fatalf("result=%+v", res)
	}
	data, err := os.ReadFile(filepath.Join(answers, "q0"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "my answer" {
		t.Fatalf("answer=%q", data)
	}

	l, err := eventlog.Default()
	if err != nil {
		t.Fatal(err)
	}
	evs, err := l.ReadTail(session, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(evs.Events) != 1 {
		t.Fatalf("events=%d: %+v", len(evs.Events), evs.Events)
	}
	ev := evs.Events[0]
	if ev.Type != eventlog.TypeAnswer || ev.Source != eventlog.SourceUI || ev.Text != "my answer" {
		t.Fatalf("event=%+v", ev)
	}
}

func TestDeliverUserTextMissingSession(t *testing.T) {
	isolateHome(t)
	cfg := &Config{Sessions: map[string]*SessionInfo{}}
	if _, err := deliverUserText(cfg, "absent", "hello", eventlog.SourceUI, nil); err == nil {
		t.Fatal("want error for missing session")
	}
}

func TestStopSessionMissing(t *testing.T) {
	isolateHome(t)
	if err := stopSession("eventlog-absent-session", eventlog.SourceUI); err == nil {
		t.Fatal("want error for missing tmux session")
	}
}

type fakeActionIO struct {
	info      []string
	topics    []string
	errs      []string
	progress  []string
	updates   []string
	keyboards []struct {
		text    string
		buttons [][]actions.Button
	}
}

func (f *fakeActionIO) Info(text string)                 { f.info = append(f.info, text) }
func (f *fakeActionIO) InfoToTopic(_ int64, text string) { f.topics = append(f.topics, text) }
func (f *fakeActionIO) Error(text string)                { f.errs = append(f.errs, text) }
func (f *fakeActionIO) StartProgress(text string) string {
	f.progress = append(f.progress, text)
	return "job-1"
}
func (f *fakeActionIO) UpdateProgress(_, text string, _ bool) {
	f.updates = append(f.updates, text)
}
func (f *fakeActionIO) Attachment(kind, path, caption string) error {
	f.info = append(f.info, kind+": "+path+" "+caption)
	return nil
}

func (f *fakeActionIO) Keyboard(text string, buttons [][]actions.Button) {
	f.keyboards = append(f.keyboards, struct {
		text    string
		buttons [][]actions.Button
	}{text, buttons})
}

func TestActionEscMissingSession(t *testing.T) {
	io := &fakeActionIO{}
	ctx := &ActionContext{Config: &Config{}, Session: "eventlog-absent-session", Source: eventlog.SourceUI, IO: io}
	if err := actionEsc(ctx, ""); err == nil {
		t.Fatal("want error")
	}
	if len(io.errs) == 0 {
		t.Fatal("expected error message via IO")
	}
}

func TestActionBackendStatus(t *testing.T) {
	io := &fakeActionIO{}
	cfg := &Config{
		DefaultBackend: "ds",
		Backends:       map[string]map[string]string{"ds": {"ANTHROPIC_MODEL": "x"}},
		Sessions:       map[string]*SessionInfo{"s": {}},
	}
	ctx := &ActionContext{Config: cfg, Session: "s", Source: eventlog.SourceUI, IO: io}
	if err := actionBackend(ctx, ""); err != nil {
		t.Fatal(err)
	}
	if len(io.info) != 1 || !strings.Contains(io.info[0], "Backend: ds") {
		t.Fatalf("info=%v", io.info)
	}
}

func TestActionToggle(t *testing.T) {
	isolateHome(t)
	cfg := &Config{Enabled: false}
	io := &fakeActionIO{}
	ctx := &ActionContext{Config: cfg, Source: eventlog.SourceUI, IO: io}
	if err := actionToggle(ctx, ""); err != nil {
		t.Fatal(err)
	}
	if !cfg.Enabled {
		t.Fatal("Enabled not toggled")
	}
	if len(io.info) != 1 || !strings.Contains(io.info[0], "включен") {
		t.Fatalf("info=%v", io.info)
	}
	got, err := loadConfig()
	if err != nil || !got.Enabled {
		t.Fatalf("saved config enabled=%v err=%v", got != nil && got.Enabled, err)
	}
}

func TestActionScheduleList(t *testing.T) {
	io := &fakeActionIO{}
	cfg := &Config{
		DefaultBackend: "ds",
		Automations: []Automation{{
			Name: "morning", Enabled: true,
			Trigger: AutomationTrigger{Type: "time", At: "09:00"},
			Action:  AutomationAction{Type: "spawn", Session: "s", Prompt: "p"},
		}},
	}
	ctx := &ActionContext{Config: cfg, Source: eventlog.SourceUI, IO: io}
	if err := actionSchedule(ctx, ""); err != nil {
		t.Fatal(err)
	}
	if len(io.keyboards) != 1 || !strings.Contains(io.keyboards[0].text, "morning") {
		t.Fatalf("keyboards=%v info=%v", io.keyboards, io.info)
	}
}

func TestActionPhotoMissing(t *testing.T) {
	io := &fakeActionIO{}
	ctx := &ActionContext{Config: &Config{}, Source: eventlog.SourceUI, IO: io}
	if err := actionPhoto(ctx, "/no/such/file.png"); err == nil {
		t.Fatal("want error")
	}
}

func TestActionAudioMissingTranscript(t *testing.T) {
	isolateHome(t)
	io := &fakeActionIO{}
	cfg := &Config{Sessions: map[string]*SessionInfo{"s": {Path: t.TempDir()}}}
	ctx := &ActionContext{Config: cfg, Session: "s", Source: eventlog.SourceUI, IO: io}
	if err := actionAudioShort(ctx, ""); err == nil {
		t.Fatal("want error for missing transcript")
	}
	if len(io.errs) == 0 {
		t.Fatal("expected error via IO")
	}
}

func TestActionAuthCodeWithoutStart(t *testing.T) {
	authStateMu.Lock()
	authWaitingCode = false
	authStateMu.Unlock()
	io := &fakeActionIO{}
	ctx := &ActionContext{Config: &Config{}, Source: eventlog.SourceUI, IO: io}
	if err := actionAuth(ctx, "123456"); err == nil {
		t.Fatal("want error without auth flow")
	}
	if len(io.errs) == 0 {
		t.Fatal("expected error via IO")
	}
}

func TestStartAuthAlreadyInProgress(t *testing.T) {
	authInProgress.Lock()
	defer authInProgress.Unlock()
	io := &fakeActionIO{}
	if err := startAuthFlow(io); err != nil {
		t.Fatal(err)
	}
	if len(io.errs) == 0 || !strings.Contains(io.errs[0], "already") {
		t.Fatalf("errs=%v", io.errs)
	}
}

func TestAllBotCommandsHaveActions(t *testing.T) {
	// Р4.1: меню Telegram генерируется из реестра — проверяем, что каждая
	// зарегистрированная команда попадает в меню и наоборот.
	menu := map[string]bool{}
	for _, c := range botCommands() {
		menu[c.Command] = true
	}
	for _, spec := range RegisteredActions() {
		if !menu[spec.Name] {
			t.Errorf("registered action /%s missing from bot menu", spec.Name)
		}
	}
}

func TestSendNotifyDisabledIsNoop(t *testing.T) {
	cfg := &Config{Enabled: false, BotToken: "invalid", GroupID: -1}
	if err := sendNotify(cfg, -1, 1, "must not be sent"); err != nil {
		t.Fatalf("disabled notify returned error: %v", err)
	}
}

func TestDispatchTelegramActionWithIO(t *testing.T) {
	home := isolateHome(t)
	project := filepath.Join(home, "project")
	if err := os.MkdirAll(project, 0755); err != nil {
		t.Fatal(err)
	}
	writeTestConfig(t, home, "eventlog-test", project, false)
	live, err := loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	io := &fakeActionIO{}
	if handled, _ := dispatchTelegramActionWithIO(live, -100, 7, true, "/pwd", io, ""); !handled {
		t.Fatal("/pwd not handled")
	}
	if len(io.info) != 1 || !strings.Contains(io.info[0], project) {
		t.Fatalf("pwd info=%v", io.info)
	}
	io2 := &fakeActionIO{}
	if handled, _ := dispatchTelegramActionWithIO(live, 1, 0, false, "/stats", io2, ""); !handled {
		t.Fatal("/stats not handled")
	}
	if len(io2.info) == 0 {
		t.Fatal("stats info empty")
	}
	io3 := &fakeActionIO{}
	if handled, _ := dispatchTelegramActionWithIO(live, 1, 0, false, "/schedule", io3, ""); !handled {
		t.Fatal("/schedule in private must go through registry")
	}
	if len(io3.info) == 0 {
		t.Fatal("schedule info empty")
	}
	if handled, _ := dispatchTelegramActionWithIO(live, -100, 7, true, "/not_a_command", io3, ""); handled {
		t.Fatal("unknown command handled")
	}
}

// : Telegram-команда пишет actor tg:<chat>:<from> в аудит.
func TestDispatchTelegramActionWritesActor(t *testing.T) {
	home := isolateHome(t)
	project := filepath.Join(home, "project")
	if err := os.MkdirAll(project, 0755); err != nil {
		t.Fatal(err)
	}
	writeTestConfig(t, home, "p", project, false)
	live, err := loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	actor := eventlog.TGActor(-100, 42)
	io := &fakeActionIO{}
	if handled, _ := dispatchTelegramActionWithIO(live, -100, 7, true, "/pwd", io, actor); !handled {
		t.Fatal("/pwd not handled")
	}
	lg := eventlog.New(filepath.Join(home, ".godpack-logs", "events"))
	rr, err := lg.ReadTail("p", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(rr.Events) != 1 || rr.Events[0].Type != eventlog.TypeAction {
		t.Fatalf("аудит-события: %+v", rr.Events)
	}
	if got := rr.Events[0].Meta["actor"]; got != actor {
		t.Fatalf("actor=%v, want %q", got, actor)
	}
}

func TestActionLastIgnoresTrailingToolUse(t *testing.T) {
	home := isolateHome(t)
	project := filepath.Join(home, "proj")
	if err := os.MkdirAll(project, 0755); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(home, ".claude", "projects", encodeProjectPath(project))
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	transcript := filepath.Join(dir, "t.jsonl")
	content := strings.Join([]string{
		`{"type":"assistant","message":{"content":[{"type":"text","text":"final answer"}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Read","input":{}}]}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(transcript, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}

	io := &fakeActionIO{}
	cfg := &Config{Sessions: map[string]*SessionInfo{"s": {Path: project}}}
	ctx := &ActionContext{Config: cfg, Session: "s", Source: eventlog.SourceUI, IO: io}
	if err := actionLast(ctx, ""); err != nil {
		t.Fatalf("actionLast: %v", err)
	}
	if len(io.info) != 1 || !strings.Contains(io.info[0], "final answer") {
		t.Fatalf("info=%v", io.info)
	}
}
