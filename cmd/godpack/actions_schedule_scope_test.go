package main

// actions_schedule_scope_test.go — видимость автоматик в /schedule
//: project-ритуал живёт только в своём топике, personal —
// только в личке; из чужого проекта нельзя run/on/off/del.

import (
	"strings"
	"testing"

	"github.com/MaximShalankin/godpack/internal/eventlog"
)

func scheduleScopeCfg() *Config {
	action := AutomationAction{Type: "inject", Session: "proj-a", Prompt: "p"}
	trigger := AutomationTrigger{Type: "time", At: "09:00"}
	return &Config{
		ChatID:  1,
		GroupID: -100,
		Sessions: map[string]*SessionInfo{
			"proj-a": {TopicID: 111},
			"proj-b": {TopicID: 222},
		},
		Automations: []Automation{
			{Name: "a", Enabled: true, Scope: "project", Project: "proj-a", Trigger: trigger, Action: action},
			{Name: "b", Enabled: true, Scope: "project", Project: "proj-b", Trigger: trigger, Action: action},
			{Name: "personal", Enabled: true, Scope: "personal", Trigger: trigger, Action: action},
		},
	}
}

func projectScheduleContext(cfg *Config, project string, threadID int64, io *fakeActionIO) *ActionContext {
	return &ActionContext{
		Config: cfg, LiveConfig: cfg,
		ChatID: -100, ThreadID: threadID, Session: project,
		Source: eventlog.SourceTelegram, IO: io,
	}
}

func TestScheduleProjectTopicShowsOnlyOwnAutomations(t *testing.T) {
	isolateHome(t)
	cfg := scheduleScopeCfg()
	io := &fakeActionIO{}
	ctx := projectScheduleContext(cfg, "proj-a", 111, io)
	if err := actionSchedule(ctx, ""); err != nil {
		t.Fatal(err)
	}
	if len(io.keyboards) != 1 {
		t.Fatalf("keyboards=%d info=%v", len(io.keyboards), io.info)
	}
	card := io.keyboards[0].text
	if !strings.Contains(card, "a —") || strings.Contains(card, " b —") || strings.Contains(card, "personal") {
		t.Fatalf("в топике proj-a чужая карточка: %q", card)
	}
	if !strings.Contains(card, "[проект proj-a]") {
		t.Fatalf("нет метки области: %q", card)
	}
	buttons := io.keyboards[0].buttons
	if len(buttons) != 1 || len(buttons[0]) != 2 {
		t.Fatalf("в проекте ожидались run+on/off без del: %+v", buttons)
	}
	for _, b := range buttons[0] {
		if strings.HasPrefix(b.Data, "sch:del") {
			t.Fatalf("del-кнопка не должна быть доступна в проекте: %+v", buttons)
		}
	}
}

func TestScheduleProjectTopicGuardsForeignAutomation(t *testing.T) {
	isolateHome(t)
	cfg := scheduleScopeCfg()
	io := &fakeActionIO{}
	ctx := projectScheduleContext(cfg, "proj-a", 111, io)

	if err := actionSchedule(ctx, "run b"); err == nil {
		t.Fatal("run чужого проекта должен быть запрещён")
	}
	if err := actionSchedule(ctx, "off b"); err == nil {
		t.Fatal("off чужого проекта должен быть запрещён")
	}
	if len(io.keyboards) != 0 {
		t.Fatalf("чужая автоматика не должна рисоваться: %+v", io.keyboards)
	}
}

func TestScheduleProjectTopicControlsOwnAndCannotDelete(t *testing.T) {
	isolateHome(t)
	cfg := scheduleScopeCfg()
	if err := saveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	io := &fakeActionIO{}
	ctx := projectScheduleContext(cfg, "proj-a", 111, io)

	if err := actionSchedule(ctx, "off a"); err != nil {
		t.Fatalf("on/off своей автоматики должен работать: %v", err)
	}
	got, err := loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if got.Automations[0].Enabled {
		t.Fatal("off a не сохранился")
	}

	if err := actionSchedule(ctx, "del a"); err == nil {
		t.Fatal("del в топике проекта должен быть запрещён")
	}
	if err := actionSchedule(ctx, "add"); err == nil {
		t.Fatal("add в топике проекта должен быть запрещён")
	}
}

func TestScheduleWebDeleteIsImmediate(t *testing.T) {
	isolateHome(t)
	cfg := scheduleScopeCfg()
	if err := saveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	io := &fakeActionIO{}
	ctx := &ActionContext{Config: cfg, LiveConfig: cfg, ChatID: cfg.GroupID, Source: eventlog.SourceUI, IO: io}
	if err := actionSchedule(ctx, "del a"); err != nil {
		t.Fatalf("web del: %v", err)
	}
	if len(io.keyboards) != 0 {
		t.Fatalf("web del не должен рисовать подтверждение: %+v", io.keyboards)
	}
	got, err := loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range got.Automations {
		if a.Name == "a" {
			t.Fatal("a не удалена")
		}
	}
}

func TestSchedulePrivateAndGeneral(t *testing.T) {
	isolateHome(t)
	cfg := scheduleScopeCfg()
	io := &fakeActionIO{}
	private := &ActionContext{Config: cfg, LiveConfig: cfg, ChatID: 1, Source: eventlog.SourceTelegram, IO: io}
	if err := actionSchedule(private, ""); err != nil {
		t.Fatal(err)
	}
	if len(io.keyboards) != 3 {
		t.Fatalf("в личке ожидались все 3 карточки: %d", len(io.keyboards))
	}
	if len(io.keyboards[0].buttons[0]) != 3 {
		t.Fatalf("в личке должна быть del-кнопка: %+v", io.keyboards[0].buttons)
	}

	generalIO := &fakeActionIO{}
	general := projectScheduleContext(cfg, "", 0, generalIO)
	if err := actionSchedule(general, ""); err != nil {
		t.Fatal(err)
	}
	if len(generalIO.keyboards) != 0 {
		t.Fatalf("General не должен показывать автоматики: %+v", generalIO.keyboards)
	}
	if err := actionSchedule(general, "run a"); err == nil {
		t.Fatal("General не должен запускать project-автоматику")
	}
}

func TestScheduleAccessForCallback(t *testing.T) {
	cfg := scheduleScopeCfg()
	private := &CallbackQuery{Message: &TelegramMessage{}}
	private.Message.Chat.ID = cfg.ChatID
	if acc := scheduleAccessForCallback(cfg, private); !acc.Admin {
		t.Fatal("личный callback должен быть admin")
	}

	group := &CallbackQuery{Message: &TelegramMessage{}}
	group.Message.Chat.ID = cfg.GroupID
	group.Message.MessageThreadID = 111
	acc := scheduleAccessForCallback(cfg, group)
	if acc.Admin || acc.Project != "proj-a" {
		t.Fatalf("callback проекта: %+v", acc)
	}
	if !acc.visible(cfg.Automations[0]) || acc.visible(cfg.Automations[1]) || acc.visible(cfg.Automations[2]) {
		t.Fatal("видимость в callback проекта неверна")
	}

	general := &CallbackQuery{Message: &TelegramMessage{}}
	general.Message.Chat.ID = cfg.GroupID
	if acc := scheduleAccessForCallback(cfg, general); acc.Admin || acc.Project != "" {
		t.Fatalf("General callback: %+v", acc)
	}
}
