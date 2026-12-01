package eventlog

// Тесты контракта чтения-подписки: Query с фильтрами и
// Subscribe/Poll с сырым курсором.

import "testing"

func TestQueryFilterTypes(t *testing.T) {
	l := testLog(t)
	mustAppend(t, l, "s", Event{Source: SourceHook, Type: TypeToolStarted, Text: "t1"})
	mustAppend(t, l, "s", Event{Source: SourceHook, Type: TypeAssistantMessage, Text: "a1"})
	mustAppend(t, l, "s", Event{Source: SourceUI, Type: TypeUserMessage, Text: "u1"})

	res, err := l.Query(Filter{Session: "s", Types: []Type{TypeAssistantMessage}})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Events) != 1 || res.Events[0].Text != "a1" {
		t.Fatalf("filtered events=%+v", res.Events)
	}
	// LastSeq — сырой (курсор за пределами фильтра не застревает).
	if res.LastSeq != 3 {
		t.Fatalf("LastSeq=%d, want 3 (raw)", res.LastSeq)
	}
}

func TestQueryFilterSources(t *testing.T) {
	l := testLog(t)
	mustAppend(t, l, "s", Event{Source: SourceHook, Type: TypeToolStarted, Text: "t1"})
	mustAppend(t, l, "s", Event{Source: SourceUI, Type: TypeUserMessage, Text: "u1"})

	res, err := l.Query(Filter{Session: "s", Sources: []Source{SourceUI}})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Events) != 1 || res.Events[0].Text != "u1" {
		t.Fatalf("events=%+v", res.Events)
	}
}

func TestQueryAfterAndBeforeExclusive(t *testing.T) {
	l := testLog(t)
	if _, err := l.Query(Filter{Session: "s", AfterSeq: 1, BeforeSeq: 2}); err == nil {
		t.Fatal("AfterSeq+BeforeSeq должны быть взаимоисключающими")
	}
}

func TestSubscribePollCursorAdvancesRaw(t *testing.T) {
	l := testLog(t)
	mustAppend(t, l, "s", Event{Source: SourceHook, Type: TypeToolStarted, Text: "t1"})

	sub := l.Subscribe(Filter{Session: "s", Types: []Type{TypeAssistantMessage}})

	// Первый Poll (курсор 0): хвост сырой — t1 не матчится фильтром,
	// но курсор обязан уехать на его seq.
	res, err := sub.Poll()
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Events) != 0 {
		t.Fatalf("events=%+v, want none (filtered)", res.Events)
	}
	if sub.Cursor() != 1 {
		t.Fatalf("cursor=%d, want 1 (сырой поток)", sub.Cursor())
	}

	// Дозапись: одно неподходящее (t2), одно подходящее (a2).
	mustAppend(t, l, "s", Event{Source: SourceHook, Type: TypeToolStarted, Text: "t2"})
	mustAppend(t, l, "s", Event{Source: SourceHook, Type: TypeAssistantMessage, Text: "a2"})

	res, err = sub.Poll()
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Events) != 1 || res.Events[0].Text != "a2" {
		t.Fatalf("events=%+v, want [a2]", res.Events)
	}
	if sub.Cursor() != 3 {
		t.Fatalf("cursor=%d, want 3 (t2 тоже пройден курсором)", sub.Cursor())
	}

	// Пустой Poll — курсор не двигается.
	res, err = sub.Poll()
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Events) != 0 || sub.Cursor() != 3 {
		t.Fatalf("events=%+v cursor=%d", res.Events, sub.Cursor())
	}
}

// Две подписки с разными фильтрами на одном потоке не мешают друг другу:
// события, отфильтрованные у одной, целы у другой.
func TestSubscribeIndependentCursors(t *testing.T) {
	l := testLog(t)
	tools := l.Subscribe(Filter{Session: "s", Types: []Type{TypeToolStarted}})
	all := l.Subscribe(Filter{Session: "s"})

	mustAppend(t, l, "s", Event{Source: SourceHook, Type: TypeToolStarted, Text: "t1"})
	mustAppend(t, l, "s", Event{Source: SourceUI, Type: TypeUserMessage, Text: "u1"})

	rt, _ := tools.Poll()
	ra, _ := all.Poll()
	if len(rt.Events) != 1 || rt.Events[0].Text != "t1" {
		t.Fatalf("tools events=%+v", rt.Events)
	}
	if len(ra.Events) != 2 {
		t.Fatalf("all events=%+v", ra.Events)
	}
	if tools.Cursor() != 2 || all.Cursor() != 2 {
		t.Fatalf("cursors: tools=%d all=%d", tools.Cursor(), all.Cursor())
	}
}
