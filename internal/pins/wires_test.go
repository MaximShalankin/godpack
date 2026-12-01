package pins

import (
	"errors"
	"testing"
	"time"
)

func testEvent() Event {
	return Event{
		ID: "evt_1", Pin: "in.agent.event", V: 1,
		Session: "demo", Source: "hook:Stop",
		Payload: map[string]any{
			"event": "turn_end",
			"tool":  "Bash",
			"count": 3,
			"meta":  map[string]any{"ok": true},
		},
	}
}

func testWire() Wire {
	return Wire{
		ID: "turn-end-notify", Enabled: true,
		From: "in.agent.event",
		Match: map[string]any{
			"payload.event": "turn_end",
		},
		To: "out.notify.text",
		Payload: map[string]any{
			"text":    "Сессия {{session}} завершила ход",
			"target":  "telegram",
			"session": "{{session}}",
			"count":   "{{payload.count}}",
		},
	}
}

func TestValidateWire(t *testing.T) {
	r := testRegistry(t)
	if err := ValidateWire(testWire(), r); err != nil {
		t.Fatalf("валидный провод: %v", err)
	}
	bad := []Wire{
		{ID: "Bad ID", From: "in.agent.event", To: "out.notify.text"},
		{ID: "x", From: "out.notify.text", To: "out.notify.text"},
		{ID: "x", From: "in.agent.event", To: "in.agent.event"},
		{ID: "x", From: "in.nope.event", To: "out.notify.text"},
		{ID: "x", From: "in.agent.event", To: "out.nope.text"},
	}
	for _, w := range bad {
		if err := ValidateWire(w, r); err == nil {
			t.Fatalf("ожидалась ошибка для %+v", w)
		}
	}
}

func TestWireMatchOperators(t *testing.T) {
	e := NewWireEngine()
	base := testWire()
	cases := []struct {
		name  string
		match map[string]any
		want  bool
	}{
		{"in", map[string]any{"payload.tool": map[string]any{"$in": []any{"Bash", "Read"}}}, true},
		{"nin", map[string]any{"payload.tool": map[string]any{"$nin": []any{"Read"}}}, true},
		{"ne", map[string]any{"payload.event": map[string]any{"$ne": "turn_start"}}, true},
		{"exists", map[string]any{"payload.meta.ok": map[string]any{"$exists": true}}, true},
		{"exists-missing", map[string]any{"payload.nope": map[string]any{"$exists": true}}, false},
		{"not-exists", map[string]any{"payload.nope": map[string]any{"$exists": false}}, true},
		{"contains", map[string]any{"session": map[string]any{"$contains": "dem"}}, true},
		{"regex", map[string]any{"payload.tool": map[string]any{"$regex": "^Ba"}}, true},
		{"gte", map[string]any{"payload.count": map[string]any{"$gte": 3}}, true},
		{"lt", map[string]any{"payload.count": map[string]any{"$lt": 3}}, false},
	}
	for _, tc := range cases {
		w := base
		w.Match = tc.match
		plan, err := e.Plan(testEvent(), []Wire{w}, false)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if got := len(plan.Calls) == 1; got != tc.want {
			t.Errorf("%s: match=%v, хотим %v", tc.name, got, tc.want)
		}
	}
}

func TestValidateWireOperators(t *testing.T) {
	r := testRegistry(t)
	bad := []Wire{
		{ID: "x", From: "in.agent.event", To: "out.notify.text",
			Match: map[string]any{"payload.event": map[string]any{"$bogus": 1}}},
		{ID: "x", From: "in.agent.event", To: "out.notify.text",
			Match: map[string]any{"payload.event": map[string]any{"$in": "notarray"}}},
		{ID: "x", From: "in.agent.event", To: "out.notify.text",
			Match: map[string]any{"payload.event": map[string]any{"$regex": "["}}},
		{ID: "x", From: "in.agent.event", To: "out.notify.text",
			Match: map[string]any{"payload.event": map[string]any{"$exists": "yes"}}},
		{ID: "x", From: "in.agent.event", To: "out.notify.text", MaxPerMinute: -1},
	}
	for _, w := range bad {
		if err := ValidateWire(w, r); err == nil {
			t.Errorf("ожидалась ошибка для %+v", w.Match)
		}
	}
}

func TestWireRateLimit(t *testing.T) {
	e := NewWireEngine()
	now := time.Date(2026, 11, 13, 12, 0, 0, 0, time.UTC)
	e.SetClock(func() time.Time { return now })
	w := testWire()
	w.MaxPerMinute = 2

	for i := 0; i < 2; i++ {
		plan, err := e.Plan(testEvent(), []Wire{w}, false)
		if err != nil || len(plan.Calls) != 1 {
			t.Fatalf("вызов %d: calls=%d err=%v", i, len(plan.Calls), err)
		}
	}
	plan, err := e.Plan(testEvent(), []Wire{w}, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Calls) != 0 || len(plan.Limited) != 1 {
		t.Fatalf("лимит: calls=%d limited=%v", len(plan.Calls), plan.Limited)
	}
	now = now.Add(time.Minute + time.Second)
	if plan, _ := e.Plan(testEvent(), []Wire{w}, false); len(plan.Calls) != 1 {
		t.Fatalf("окно не сбросилось: calls=%d", len(plan.Calls))
	}
}

func TestWireSet(t *testing.T) {
	r := testRegistry(t)
	set := NewWireSet(r)
	if err := set.Add(testWire()); err != nil {
		t.Fatal(err)
	}
	if err := set.Add(testWire()); err == nil {
		t.Fatal("дубликат должен падать")
	}
	w := testWire()
	w.Title = "new"
	if err := set.Upsert(w); err != nil {
		t.Fatal(err)
	}
	list := set.List()
	if len(list) != 1 || list[0].Title != "new" {
		t.Fatalf("upsert: %+v", list)
	}
	set.Remove(w.ID)
	if len(set.List()) != 0 {
		t.Fatal("Remove не сработал")
	}
}

func TestPlanMatchAndRender(t *testing.T) {
	engine := NewWireEngine()
	ev := testEvent()
	plan, err := engine.Plan(ev, []Wire{testWire()}, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Calls) != 1 {
		t.Fatalf("calls=%d", len(plan.Calls))
	}
	call := plan.Calls[0]
	if call.Pin != "out.notify.text" || call.CausationID != "evt_1" || call.Hops != 1 {
		t.Fatalf("call=%+v", call)
	}
	got := call.PayloadMap()
	if got["text"] != "Сессия demo завершила ход" {
		t.Fatalf("text=%q", got["text"])
	}
	if got["count"] != "3" {
		t.Fatalf("count=%v", got["count"])
	}
}

func TestPlanNoMatch(t *testing.T) {
	engine := NewWireEngine()
	w := testWire()
	w.Match = map[string]any{"payload.event": "tool_start"}
	plan, err := engine.Plan(testEvent(), []Wire{w}, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Calls) != 0 {
		t.Fatalf("calls=%d", len(plan.Calls))
	}
}

func TestPlanNumericMatch(t *testing.T) {
	engine := NewWireEngine()
	w := testWire()
	w.Match = map[string]any{"payload.count": float64(3)}
	plan, err := engine.Plan(testEvent(), []Wire{w}, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Calls) != 1 {
		t.Fatalf("числовое сравнение не сработало")
	}
}

func TestPlanMissingTemplate(t *testing.T) {
	engine := NewWireEngine()
	w := testWire()
	w.Payload = map[string]any{"text": "{{payload.nope}}"}
	if _, err := engine.Plan(testEvent(), []Wire{w}, false); err == nil {
		t.Fatal("ожидалась ошибка отсутствующего поля")
	}
}

func TestPlanReplaySkipsSideEffects(t *testing.T) {
	engine := NewWireEngine()
	w := testWire()
	plan, err := engine.Plan(testEvent(), []Wire{w}, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Calls) != 0 || len(plan.Skipped) != 1 {
		t.Fatalf("replay: %+v", plan)
	}
	w.AllowOnReplay = true
	plan, err = engine.Plan(testEvent(), []Wire{w}, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Calls) != 1 {
		t.Fatalf("allow_on_replay не сработал")
	}
}

func TestPlanLoopBudget(t *testing.T) {
	engine := NewWireEngine()
	engine.SetMaxHops(2)
	ev := testEvent()
	ev.Hops = 2
	if _, err := engine.Plan(ev, []Wire{testWire()}, false); !errors.Is(err, ErrLoop) {
		t.Fatalf("err=%v, want loop", err)
	}
}
