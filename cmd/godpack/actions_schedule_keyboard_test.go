package main

// actions_schedule_keyboard_test.go — keyboard-путь действий (
// Ф4): карточки автоматик уходят через actions.KeyboardIO, а не только
// текстом.

import (
	"strings"
	"testing"
)

func TestActionScheduleKeyboard(t *testing.T) {
	isolateHome(t)
	cfg := &Config{
		ChatID: 1,
		Automations: []Automation{{
			Name: "morning", Enabled: true,
			Trigger: AutomationTrigger{Type: "time", At: "09:00"},
			Action:  AutomationAction{Type: "spawn", Session: "demo", Prompt: "hi"},
		}},
	}
	io := &fakeActionIO{}
	ctx := &ActionContext{Config: cfg, LiveConfig: cfg, ChatID: 1, IO: io}
	if err := actionSchedule(ctx, ""); err != nil {
		t.Fatal(err)
	}
	if len(io.keyboards) != 1 {
		t.Fatalf("keyboards=%d messages=%v", len(io.keyboards), io.info)
	}
	if !strings.Contains(io.keyboards[0].text, "morning") {
		t.Fatalf("карточка: %q", io.keyboards[0].text)
	}
	bs := io.keyboards[0].buttons
	if len(bs) != 1 || len(bs[0]) != 3 {
		t.Fatalf("buttons=%v", bs)
	}
	for _, b := range bs[0] {
		if b.Text == "" || b.Data == "" {
			t.Fatalf("пустая кнопка: %+v", b)
		}
	}

	// Без автоматик — текст, без клавиатуры.
	empty := &Config{ChatID: 1}
	io2 := &fakeActionIO{}
	if err := actionSchedule(&ActionContext{Config: empty, LiveConfig: empty, ChatID: 1, IO: io2}, ""); err != nil {
		t.Fatal(err)
	}
	if len(io2.keyboards) != 0 || len(io2.info) == 0 {
		t.Fatalf("empty: keyboards=%d messages=%v", len(io2.keyboards), io2.info)
	}
}

func scheduleTestCfg() *Config {
	return &Config{
		ChatID: 1,
		Automations: []Automation{{
			Name: "morning", Enabled: true,
			Trigger: AutomationTrigger{Type: "time", At: "09:00"},
			Action:  AutomationAction{Type: "spawn", Session: "demo", Prompt: "hi"},
		}},
	}
}

func TestActionSchedulePendingAdd(t *testing.T) {
	isolateHome(t)
	cfg := &Config{ChatID: 1}
	io := &fakeActionIO{}
	ctx := &ActionContext{Config: cfg, LiveConfig: cfg, ChatID: 1, IO: io}
	if err := actionSchedule(ctx, "add"); err != nil {
		t.Fatal(err)
	}
	p, ok := getSchedulePending(1)
	if !ok || p.kind != pendingAddJSON {
		t.Fatalf("pending=%+v ok=%v", p, ok)
	}
	if len(io.info) == 0 || !strings.Contains(io.info[0], "JSON") {
		t.Fatalf("info=%v", io.info)
	}
}

func TestActionSchedulePromptPending(t *testing.T) {
	isolateHome(t)
	cfg := scheduleTestCfg()
	io := &fakeActionIO{}
	ctx := &ActionContext{Config: cfg, LiveConfig: cfg, ChatID: 1, IO: io}
	if err := actionSchedule(ctx, "prompt morning"); err != nil {
		t.Fatal(err)
	}
	p, ok := getSchedulePending(1)
	if !ok || p.kind != pendingReplacePrompt || p.name != "morning" {
		t.Fatalf("pending=%+v ok=%v", p, ok)
	}
}

func TestActionScheduleDeleteConfirm(t *testing.T) {
	isolateHome(t)
	cfg := scheduleTestCfg()
	io := &fakeActionIO{}
	ctx := &ActionContext{Config: cfg, LiveConfig: cfg, ChatID: 1, IO: io}
	if err := actionSchedule(ctx, "del morning"); err != nil {
		t.Fatal(err)
	}
	if len(io.keyboards) != 1 || len(io.keyboards[0].buttons) != 1 ||
		len(io.keyboards[0].buttons[0]) != 2 {
		t.Fatalf("keyboards=%+v", io.keyboards)
	}
	if io.keyboards[0].buttons[0][0].Data != "sch:delc:morning" {
		t.Fatalf("buttons=%+v", io.keyboards[0].buttons)
	}
	if len(cfg.Automations) != 1 {
		t.Fatal("del не должен удалять до подтверждения")
	}
}

func TestActionScheduleGroupRestrictions(t *testing.T) {
	isolateHome(t)
	cfg := scheduleTestCfg() // ChatID=1, group ChatID=-100
	io := &fakeActionIO{}
	ctx := &ActionContext{Config: cfg, LiveConfig: cfg, ChatID: -100, IO: io}
	for _, args := range []string{"add", "edit morning at 10:00", "prompt morning"} {
		if err := actionSchedule(ctx, args); err == nil {
			t.Errorf("%q: ожидалась ошибка в группе", args)
		}
	}
}
