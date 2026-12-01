package eventlog

// action_test.go — аудит действий и версия схемы
//: AppendAction пишет TypeAction с полями meta, Append
// проставляет v, пустая сессия уходит в _system.

import (
	"os"
	"strings"
	"testing"
	"time"
)

func TestAppendSetsSchemaVersion(t *testing.T) {
	l := New(t.TempDir())
	ev, err := l.Append("s1", Event{Type: TypeSystem, Text: "hi"})
	if err != nil {
		t.Fatal(err)
	}
	if ev.V != SchemaVersion {
		t.Fatalf("V = %d, want %d", ev.V, SchemaVersion)
	}
	rr, err := l.ReadTail("s1", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(rr.Events) != 1 || rr.Events[0].V != SchemaVersion {
		t.Fatalf("прочитано %+v, ожидалась v=%d", rr.Events, SchemaVersion)
	}
}

func TestAppendActionFields(t *testing.T) {
	l := New(t.TempDir())
	ev, err := l.AppendAction(SourceTelegram, "proj", ActionFields{
		Action:     "stop",
		OK:         false,
		DurationMS: 42,
		Err:        "boom",
		Verdict:    "deny",
	})
	if err != nil {
		t.Fatal(err)
	}
	if ev.Type != TypeAction || ev.Source != SourceTelegram || ev.Session != "proj" {
		t.Fatalf("неверные поля события: %+v", ev)
	}
	if ev.V != SchemaVersion {
		t.Fatalf("V = %d, want %d", ev.V, SchemaVersion)
	}
	m := ev.Meta
	if m["action"] != "stop" || m["ok"] != false || m["duration_ms"] != int64(42) ||
		m["error"] != "boom" || m["verdict"] != "deny" {
		t.Fatalf("meta не сходится: %+v", m)
	}
	if !strings.Contains(ev.Text, "stop") {
		t.Fatalf("text без имени действия: %q", ev.Text)
	}
}

func TestAppendActionEmptySessionGoesSystem(t *testing.T) {
	l := New(t.TempDir())
	ev, err := l.AppendAction(SourceUI, "", ActionFields{Action: "addon-toggle:x", OK: true})
	if err != nil {
		t.Fatal(err)
	}
	if ev.Session != SystemSession {
		t.Fatalf("session = %q, want %q", ev.Session, SystemSession)
	}
	rr, err := l.ReadTail(SystemSession, 10)
	if err != nil || len(rr.Events) != 1 {
		t.Fatalf("событие не читается из _system: %v %+v", err, rr)
	}
}

func TestAppendActionNoSecrets(t *testing.T) {
	// Аудит несёт фиксированный набор meta-ключей: текст команды и её
	// аргументы конструктивно не попадают в событие.
	l := New(t.TempDir())
	l.Now = func() time.Time { return time.Unix(1000, 0) }
	ev, err := l.AppendAction(SourceUI, "proj", ActionFields{
		Action: "backend", OK: true, Err: "corpus", Verdict: "warn",
	})
	if err != nil {
		t.Fatal(err)
	}
	allowed := map[string]bool{"action": true, "ok": true, "duration_ms": true, "error": true, "verdict": true, "actor": true}
	for k := range ev.Meta {
		if !allowed[k] {
			t.Fatalf("лишний ключ meta: %q (%+v)", k, ev.Meta)
		}
	}
	if strings.Contains(ev.Text, "corpus") {
		t.Fatalf("причина не должна дублироваться в text: %q", ev.Text)
	}
}

func TestValidateFile(t *testing.T) {
	l := New(t.TempDir())
	if _, err := l.Append("s1", Event{Type: TypeSystem, Text: "new"}); err != nil {
		t.Fatal(err)
	}
	path := l.sessionPath("s1")
	// legacy-строка (без v) и битая строка
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	f.WriteString(`{"seq":99,"ts":"2026-01-01T00:00:00Z","session":"s1","source":"hook","type":"system","text":"legacy"}` + "\n")
	f.WriteString("{broken json\n")
	f.WriteString(`{"v":999,"seq":100,"session":"s1","type":"system"}` + "\n")

	rep, err := ValidateFile(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Total != 4 {
		t.Fatalf("Total = %d, want 4", rep.Total)
	}
	if rep.Legacy != 1 {
		t.Fatalf("Legacy = %d, want 1", rep.Legacy)
	}
	if rep.Bad != 2 { // broken json + v=999 из будущего
		t.Fatalf("Bad = %d, want 2", rep.Bad)
	}
}

//: actor в audit-событии; пустой не пишется.

func TestAppendActionActor(t *testing.T) {
	l := New(t.TempDir())
	if _, err := l.AppendAction(SourceUI, "s", ActionFields{
		Action: "stop", OK: true, Actor: "owner",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := l.AppendAction(SourceUI, "s", ActionFields{
		Action: "pwd", OK: true, // без actor — как legacy-запись
	}); err != nil {
		t.Fatal(err)
	}
	rr, err := l.ReadTail("s", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(rr.Events) != 2 {
		t.Fatalf("событий: %d, want 2", len(rr.Events))
	}
	if got := rr.Events[0].Meta["actor"]; got != "owner" {
		t.Fatalf("actor=%v, want owner", got)
	}
	if _, ok := rr.Events[1].Meta["actor"]; ok {
		t.Fatalf("пустой actor не должен писаться: %+v", rr.Events[1].Meta)
	}
}

func TestActorConstructors(t *testing.T) {
	cases := []struct {
		name string
		got  string
		want string
	}{
		{"owner", ActorOwner, "owner"},
		{"hook", ActorHook, "hook"},
		{"tg", TGActor(-100123, 42), "tg:-100123:42"},
		{"token", TokenActor("ci"), "token:ci"},
		{"token-empty", TokenActor(""), ""},
		{"system-budget", SystemActor("budget"), "system:budget"},
		{"system-scheduler", SystemActor("scheduler"), "system:scheduler"},
		{"system-empty", SystemActor(""), ""},
		{"addon", AddonActor("city"), "addon:city"},
		{"addon-empty", AddonActor(""), ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if c.got != c.want {
				t.Fatalf("got %q, want %q", c.got, c.want)
			}
			if !ValidActor(c.got) {
				t.Fatalf("ValidActor(%q)=false, want true", c.got)
			}
		})
	}
}

func TestActorGrammar(t *testing.T) {
	valid := []string{
		"", "owner", "owner:core", "hook",
		"token:ci-bot", "external:ext",
		"tg:1:2", "tg:-100123:42",
		"system:budget", "system:scheduler", "system:instance", "system:recipe",
		"addon:city", "addon:esllimits",
	}
	for _, s := range valid {
		if !ValidActor(s) {
			t.Errorf("ValidActor(%q)=false, want true", s)
		}
	}
	invalid := []string{
		"owner:", "tg:1", "tg:a:b", "system:other", "system:",
		"token:CI", "addon:", "nonsense", "tg:1:2:3",
	}
	for _, s := range invalid {
		if ValidActor(s) {
			t.Errorf("ValidActor(%q)=true, want false", s)
		}
	}
}
