package actions

// audit_test.go —: LogAction пишет персистентное событие
// TypeAction в event log (не только stdout), ошибка аудита не ломает
// вызывающего, полного текста/секретов в событии нет.

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/MaximShalankin/godpack/internal/eventlog"
)

func TestLogActionPersistsToEventLog(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GODPACK_HOME", home)

	started := time.Now()
	LogAction(eventlog.SourceTelegram, "proj", "stop", started, nil)
	LogAction(eventlog.SourceUI, "proj", "backend", started, errors.New("denied by policy"))

	lg := eventlog.New(home + "/.godpack-logs/events")
	rr, err := lg.ReadTail("proj", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(rr.Events) != 2 {
		t.Fatalf("событий: %d, want 2", len(rr.Events))
	}
	ev := rr.Events[0]
	if ev.Type != eventlog.TypeAction || ev.Source != eventlog.SourceTelegram {
		t.Fatalf("неверные type/source: %+v", ev)
	}
	if ev.Meta["action"] != "stop" || ev.Meta["ok"] != true {
		t.Fatalf("meta первого: %+v", ev.Meta)
	}
	ev2 := rr.Events[1]
	if ev2.Meta["ok"] != false || ev2.Meta["error"] != "denied by policy" {
		t.Fatalf("meta второго: %+v", ev2.Meta)
	}
}

func TestLogActionEmptySessionGoesSystem(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GODPACK_HOME", home)

	LogAction(eventlog.SourceUI, "", "addon-toggle:x", time.Now(), nil)

	lg := eventlog.New(home + "/.godpack-logs/events")
	rr, err := lg.ReadTail(eventlog.SystemSession, 10)
	if err != nil || len(rr.Events) != 1 {
		t.Fatalf("глобальное действие не попало в _system: %v %+v", err, rr)
	}
}

func TestLogActionBrokenHomeStillPrints(t *testing.T) {
	// GODPACK_HOME в нечитаемом месте: аудит не должен паниковать/ломать
	// действие — stdout-строка уходит в любом случае.
	t.Setenv("GODPACK_HOME", "/dev/null/impossible")
	LogAction(eventlog.SourceTelegram, "proj", "pwd", time.Now(), nil)
	// упали бы — тест красный; дошли — поведение сохранено
}

func TestLogActionNoFullText(t *testing.T) {
	// LogAction получает только имя действия — но страхуемся, что событие
	// не несёт ничего, кроме разрешённых meta-ключей (: без
	// секретов и полного текста).
	home := t.TempDir()
	t.Setenv("GODPACK_HOME", home)

	LogAction(eventlog.SourceUI, "proj", "send", time.Now(), errors.New("contains /Users/secret/path"))

	lg := eventlog.New(home + "/.godpack-logs/events")
	rr, _ := lg.ReadTail("proj", 10)
	if len(rr.Events) != 1 {
		t.Fatalf("событий: %d", len(rr.Events))
	}
	allowed := map[string]bool{"action": true, "ok": true, "duration_ms": true, "error": true, "verdict": true, "actor": true}
	for k := range rr.Events[0].Meta {
		if !allowed[k] {
			t.Fatalf("лишний ключ meta: %q", k)
		}
	}
	if strings.Contains(rr.Events[0].Text, "/Users/secret") {
		t.Fatalf("ошибка не должна дублироваться в text: %q", rr.Events[0].Text)
	}
}

// : LogActionActor кладёт субъекта в Meta; LogAction
// (делегат с пустым actor) ключа не пишет.
func TestLogActionActorPersists(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GODPACK_HOME", home)

	started := time.Now()
	LogActionActor("hook", eventlog.SourceHook, "proj", "gate:inbox tool:Write", started, nil)
	LogAction(eventlog.SourceUI, "proj", "stop", started, nil)

	lg := eventlog.New(home + "/.godpack-logs/events")
	rr, err := lg.ReadTail("proj", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(rr.Events) != 2 {
		t.Fatalf("событий: %d, want 2", len(rr.Events))
	}
	if got := rr.Events[0].Meta["actor"]; got != "hook" {
		t.Fatalf("actor=%v, want hook", got)
	}
	if _, ok := rr.Events[1].Meta["actor"]; ok {
		t.Fatalf("LogAction без actor не должен писать ключ: %+v", rr.Events[1].Meta)
	}
}
