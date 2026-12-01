package sessionview

// sessionview_test.go — rich-строка сессии: форма полей,
// приоритеты current_activity, preview из event log и sidecar-шов.

import (
	"testing"
	"time"

	tconfig "github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/eventlog"
	"github.com/MaximShalankin/godpack/internal/paths"
	"github.com/MaximShalankin/godpack/internal/statusfeed"
)

func isolateHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GODPACK_HOME", home)
	t.Setenv("TGTMUX_HOME", home)
	return home
}

func TestDisplayName(t *testing.T) {
	cases := map[string]string{
		"plain":                      "plain",
		"home/user/projects/billing": "billing",
		"money/shop":                 "shop",
		"trailing/":                  "trailing/",
	}
	for in, want := range cases {
		if got := DisplayName(in); got != want {
			t.Errorf("DisplayName(%q)=%q, want %q", in, got, want)
		}
	}
}

func TestBuildRichSession(t *testing.T) {
	isolateHome(t)
	at := time.Date(2026, 11, 9, 10, 0, 0, 0, time.UTC)
	now := at.Add(time.Minute)
	cfg := &tconfig.Config{
		DefaultBackend: "claude",
		Sessions: map[string]*tconfig.SessionInfo{
			"home/user/billing": {TopicID: 42, Path: "/p/billing", Backend: "glm"},
		},
	}
	ss := statusfeed.SessionStatus{
		SessionID:   "home/user/billing",
		TopicID:     42,
		State:       statusfeed.StateWorking,
		StateSince:  now.Add(-time.Minute),
		LastEventAt: &at,
		Backend:     "glm",
		Peak:        true,
		Signals:     statusfeed.Signals{TmuxAlive: true},
	}
	v := Build(cfg, "home/user/billing", cfg.Sessions["home/user/billing"], ss, true, now, false,
		Preview{Text: "готово", At: at, Activity: "пишет тесты", LastSeq: 7})

	if v.Session != "home/user/billing" || v.Name != "billing" {
		t.Fatalf("session/name: %q/%q", v.Session, v.Name)
	}
	if v.SID == "" {
		t.Fatal("sid пуст")
	}
	if v.State != statusfeed.StateWorking || v.StateSince != ss.StateSince {
		t.Fatalf("state: %v since %v", v.State, v.StateSince)
	}
	if v.Backend != "glm" || !v.Peak || !v.TmuxAlive || v.TopicID != 42 || v.Path != "/p/billing" {
		t.Fatalf("rich-поля: %+v", v)
	}
	if v.LastResult != "готово" || v.LastResultAt == nil || !v.LastResultAt.Equal(at) || v.LastSeq != 7 {
		t.Fatalf("preview: %q %v seq=%d", v.LastResult, v.LastResultAt, v.LastSeq)
	}
	if v.CurrentActivity != "пишет тесты" {
		t.Fatalf("activity=%q", v.CurrentActivity)
	}
	if v.LastEventAt == nil || !v.LastEventAt.Equal(at) {
		t.Fatalf("last_event_at=%v", v.LastEventAt)
	}
}

func TestBuildActivityByState(t *testing.T) {
	isolateHome(t)
	now := time.Now()
	cfg := &tconfig.Config{DefaultBackend: "claude", Sessions: map[string]*tconfig.SessionInfo{}}
	info := &tconfig.SessionInfo{}

	cases := []struct {
		state    statusfeed.State
		activity string
		want     string
	}{
		{statusfeed.StateQuestion, "пишет тесты", "ждёт ответа"},
		{statusfeed.StateError, "пишет тесты", "ошибка"},
		{statusfeed.StateWorking, "пишет тесты", "пишет тесты"},
		{statusfeed.StateWorking, "", "думает…"},
		{statusfeed.StateDraft, "пишет тесты", "пишет тесты"},
		{statusfeed.StateDraft, "", "черновик"},
		{statusfeed.StateIdle, "пишет тесты", ""},
	}
	for _, tc := range cases {
		v := Build(cfg, "s", info, statusfeed.SessionStatus{State: tc.state, StateSince: now},
			true, now, false, Preview{Activity: tc.activity})
		if v.CurrentActivity != tc.want {
			t.Errorf("state=%v activity=%q: got %q, want %q", tc.state, tc.activity, v.CurrentActivity, tc.want)
		}
	}
}

func TestBuildWithoutFeedEntry(t *testing.T) {
	isolateHome(t)
	now := time.Now()
	cfg := &tconfig.Config{DefaultBackend: "claude"}
	v := Build(cfg, "ghost", nil, statusfeed.SessionStatus{}, false, now, false, Preview{})
	if v.State != statusfeed.StateUnknown || !v.StateSince.Equal(now) {
		t.Fatalf("state=%v since=%v", v.State, v.StateSince)
	}
	if v.Backend != "claude" || v.Name != "ghost" {
		t.Fatalf("backend/name: %q/%q", v.Backend, v.Name)
	}
}

func TestCachePreviewFromEventLogAndSidecar(t *testing.T) {
	isolateHome(t)
	at := time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)
	l := eventlog.New(paths.LogsJoin("events"))
	if _, err := l.Append("s", eventlog.Event{TS: at, Type: eventlog.TypeAssistantMessage, Text: "ответ из журнала"}); err != nil {
		t.Fatal(err)
	}

	c := NewCache()
	pv := c.For("s")
	if pv.Text != "ответ из журнала" || !pv.At.Equal(at) || pv.LastSeq == 0 {
		t.Fatalf("preview из журнала: %+v", pv)
	}

	// Sidecar-шов приоритетнее журнала (TS-correct после backfill).
	old := LastAssistant
	LastAssistant = func(session string) (string, time.Time, bool) {
		if session == "s2" {
			return "живой ответ", at.Add(time.Minute), true
		}
		return "", time.Time{}, false
	}
	t.Cleanup(func() { LastAssistant = old })
	if _, err := l.Append("s2", eventlog.Event{TS: at, Type: eventlog.TypeAssistantMessage, Text: "старый"}); err != nil {
		t.Fatal(err)
	}
	pv = c.For("s2")
	if pv.Text != "живой ответ" || !pv.At.Equal(at.Add(time.Minute)) {
		t.Fatalf("preview из sidecar: %+v", pv)
	}

	// Нет файла журнала → пустой preview (старое из кэша не отдаём).
	if got := c.For("nope"); got.Text != "" || got.LastSeq != 0 {
		t.Fatalf("no log: %+v", got)
	}
}

// : сессия с градией «провайдер → модель» — rich-строка
// показывает полный путь "qwen/flash".
func TestBuildBackendModelPath(t *testing.T) {
	isolateHome(t)
	now := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	cfg := &tconfig.Config{
		DefaultBackend: "qwen",
		Backends: map[string]map[string]string{
			"qwen": {"ANTHROPIC_MODEL": "qwen3.7-plus"},
		},
		BackendModels: map[string]map[string]map[string]string{
			"qwen": {"flash": {"ANTHROPIC_MODEL": "qwen3.8-flash"}},
		},
		Sessions: map[string]*tconfig.SessionInfo{
			"alpha": {TopicID: 1, Backend: "qwen/flash"},
		},
	}
	v := Build(cfg, "alpha", cfg.Sessions["alpha"], statusfeed.SessionStatus{}, false, now, false, Preview{})
	// подпись до уровня модели (решение владельца 2026-11-30)
	if v.Backend != "qwen/qwen3.8-flash" {
		t.Errorf("Backend = %q, want qwen/qwen3.8-flash", v.Backend)
	}
	// дефолт бэкенда — тоже до уровня модели
	v = Build(cfg, "beta", nil, statusfeed.SessionStatus{}, false, now, false, Preview{})
	if v.Backend != "qwen/qwen3.7-plus" {
		t.Errorf("default Backend = %q, want qwen/qwen3.7-plus", v.Backend)
	}
}
