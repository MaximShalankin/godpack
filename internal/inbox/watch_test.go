package inbox

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tconfig "github.com/MaximShalankin/godpack/internal/config"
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

func inboxTestConfig(projects map[string]string, modes map[string]string) *tconfig.Config {
	cfg := &tconfig.Config{Sessions: map[string]*tconfig.SessionInfo{}}
	for name, path := range projects {
		cfg.Sessions[name] = &tconfig.SessionInfo{TopicID: 7, Path: path, InboxMode: modes[name]}
	}
	return cfg
}

func TestEffectiveInboxMode(t *testing.T) {
	if got := EffectiveMode(nil); got != ModeOff {
		t.Fatalf("nil mode=%q", got)
	}
	if got := EffectiveMode(&tconfig.SessionInfo{}); got != ModeLazy {
		t.Fatalf("empty mode=%q", got)
	}
	if got := EffectiveMode(&tconfig.SessionInfo{InboxMode: "FORCE"}); got != ModeForce {
		t.Fatalf("force mode=%q", got)
	}
	if got := EffectiveMode(&tconfig.SessionInfo{InboxMode: "bogus"}); got != ModeLazy {
		t.Fatalf("unknown mode=%q", got)
	}
}

func TestInboxPendingRequestsFilters(t *testing.T) {
	project := t.TempDir()
	writeInboxTestMessage(t, project, "2026-10-28_from-a_req.md", "request", "actual", "a", "Запрос")
	writeInboxTestMessage(t, project, "2026-10-28_from-a_info.md", "info", "actual", "a", "Инфо")
	writeInboxTestMessage(t, project, "2026-10-28_from-a_rcpt.md", "receipt", "", "a", "Квитанция")
	writeInboxTestMessage(t, project, "2026-10-28_from-a_done.md", "request", "resolved", "a", "Закрыт")
	writeInboxTestMessage(t, project, "2026-10-28_from-a_legacy.md", "", "", "a", "Legacy")

	got := PendingRequests(project)
	if len(got) != 2 {
		t.Fatalf("pending=%d, want 2: %+v", len(got), got)
	}
	if got[0].Title != "Legacy" && got[1].Title != "Legacy" {
		t.Fatalf("legacy without kind must count as request: %+v", got)
	}
	if got[0].From != "a" {
		t.Fatalf("from=%q", got[0].From)
	}
}

func TestInboxPendingMessagesAllKinds(t *testing.T) {
	project := t.TempDir()
	writeInboxTestMessage(t, project, "2026-10-28_from-a_req.md", "request", "actual", "a", "Запрос")
	writeInboxTestMessage(t, project, "2026-10-28_from-a_info.md", "info", "actual", "a", "Инфо")
	writeInboxTestMessage(t, project, "2026-10-28_from-a_rcpt.md", "receipt", "", "a", "Квитанция")
	writeInboxTestMessage(t, project, "2026-10-28_from-a_done.md", "request", "resolved", "a", "Закрыт")

	got := PendingMessages(project, true)
	if len(got) != 3 {
		t.Fatalf("all kinds=%d, want 3: %+v", len(got), got)
	}
	kinds := map[string]bool{}
	for _, f := range got {
		kinds[f.Kind] = true
	}
	for _, want := range []string{KindRequest, KindInfo, KindReceipt} {
		if !kinds[want] {
			t.Fatalf("missing kind %q in %+v", want, got)
		}
	}
}

func TestInboxPollForceWakesOnReceiptAndInfo(t *testing.T) {
	alwaysRunning := func(string) bool { return true }

	project := t.TempDir()
	cfg := inboxTestConfig(map[string]string{"p": project}, map[string]string{"p": ModeForce})
	state := &WatchState{Projects: map[string]*ProjectState{
		"p": {Mode: ModeForce, Seen: map[string]bool{}},
	}}
	writeInboxTestMessage(t, project, "2026-10-28_from-a_rcpt.md", "receipt", "", "a", "Квитанция")
	writeInboxTestMessage(t, project, "2026-10-28_from-a_info.md", "info", "actual", "a", "Инфо")

	notices, _ := Poll(cfg, state, time.Now(), alwaysRunning)
	if len(notices) != 1 || len(notices[0].Files) != 2 {
		t.Fatalf("force must wake on receipt/info: %+v", notices)
	}
}

func TestInboxPollQueueIgnoresReceipts(t *testing.T) {
	alwaysRunning := func(string) bool { return true }

	project := t.TempDir()
	cfg := inboxTestConfig(map[string]string{"p": project}, map[string]string{"p": ModeQueue})
	state := &WatchState{Projects: map[string]*ProjectState{
		"p": {Mode: ModeQueue, Seen: map[string]bool{}},
	}}
	writeInboxTestMessage(t, project, "2026-10-28_from-a_rcpt.md", "receipt", "", "a", "Квитанция")

	notices, _ := Poll(cfg, state, time.Now(), alwaysRunning)
	if len(notices) != 0 {
		t.Fatalf("queue must stay request-only: %+v", notices)
	}
}

func TestInboxPollBaselineThenNew(t *testing.T) {
	notRunning := func(string) bool { return false }

	project := t.TempDir()
	writeInboxTestMessage(t, project, "2026-10-28_from-a_old.md", "request", "actual", "a", "Старое")
	cfg := inboxTestConfig(map[string]string{"p": project}, map[string]string{"p": ModeForce})
	state := &WatchState{Projects: map[string]*ProjectState{}}

	notices, changed := Poll(cfg, state, time.Now(), notRunning)
	if len(notices) != 0 || !changed {
		t.Fatalf("baseline: notices=%d changed=%v", len(notices), changed)
	}
	if !state.Projects["p"].Seen["2026-10-28_from-a_old.md"] {
		t.Fatal("baseline must mark existing message seen")
	}

	writeInboxTestMessage(t, project, "2026-10-28_from-a_new.md", "request", "actual", "a", "Новое")
	notices, _ = Poll(cfg, state, time.Now(), notRunning)
	if len(notices) != 1 || len(notices[0].Files) != 1 {
		t.Fatalf("new: %+v", notices)
	}
	if notices[0].Files[0].Title != "Новое" {
		t.Fatalf("wrong fresh file: %+v", notices[0].Files)
	}
}

func TestInboxPollQueueStoppedMarksSeenWithoutStart(t *testing.T) {
	notRunning := func(string) bool { return false }

	project := t.TempDir()
	cfg := inboxTestConfig(map[string]string{"p": project}, map[string]string{"p": ModeQueue})
	state := &WatchState{Projects: map[string]*ProjectState{
		"p": {Mode: ModeQueue, Seen: map[string]bool{}},
	}}
	writeInboxTestMessage(t, project, "2026-10-28_from-a_new.md", "request", "actual", "a", "Новое")

	notices, changed := Poll(cfg, state, time.Now(), notRunning)
	if len(notices) != 0 || !changed {
		t.Fatalf("queue stopped: notices=%d changed=%v", len(notices), changed)
	}
	if !state.Projects["p"].Seen["2026-10-28_from-a_new.md"] {
		t.Fatal("queue+stopped must mark seen (summary will show it later)")
	}
}

func TestInboxPollCooldown(t *testing.T) {
	alwaysRunning := func(string) bool { return true }

	project := t.TempDir()
	writeInboxTestMessage(t, project, "2026-10-28_from-a_new.md", "request", "actual", "a", "Новое")
	cfg := inboxTestConfig(map[string]string{"p": project}, map[string]string{"p": ModeForce})
	now := time.Now()
	state := &WatchState{Projects: map[string]*ProjectState{
		"p": {Mode: ModeForce, Seen: map[string]bool{}, LastNotice: now.Add(-30 * time.Second).Unix()},
	}}

	notices, _ := Poll(cfg, state, now, alwaysRunning)
	if len(notices) != 0 {
		t.Fatalf("cooldown must suppress, got %+v", notices)
	}
	if state.Projects["p"].Seen["2026-10-28_from-a_new.md"] {
		t.Fatal("cooldown must not mark unseen")
	}

	notices, _ = Poll(cfg, state, now.Add(31*time.Second), alwaysRunning)
	if len(notices) != 1 {
		t.Fatalf("after cooldown want one notice, got %+v", notices)
	}
}

func TestInboxPromptModes(t *testing.T) {
	files := []PendingFile{{Name: "f.md", From: "a", Title: "Задача", Kind: KindReceipt}}
	force := Prompt("p", ModeForce, files)
	if !strings.Contains(force, "Режим force") || !strings.Contains(force, "не прерывай") {
		t.Fatalf("force prompt: %s", force)
	}
	if !strings.Contains(force, "[receipt]") {
		t.Fatalf("force prompt must label kind: %s", force)
	}
	queue := Prompt("p", ModeQueue, files)
	if !strings.Contains(queue, "Режим queue") || !strings.Contains(queue, "поставь это в очередь") {
		t.Fatalf("queue prompt: %s", queue)
	}
}

func TestInboxLazyLineModes(t *testing.T) {
	info := &tconfig.SessionInfo{Path: t.TempDir()}
	writeInboxTestMessage(t, info.Path, "2026-10-28_from-a_new.md", "request", "actual", "a", "Новое")
	if line := LazyLine(info); line == "" {
		t.Fatal("default (lazy) must produce a line")
	}
	info.InboxMode = ModeOff
	if line := LazyLine(info); line != "" {
		t.Fatalf("off must not produce a line: %q", line)
	}
}

func TestInboxLazyDedup(t *testing.T) {
	session := fmt.Sprintf("inbox-lazy-%d", time.Now().UnixNano())
	marker := LazyMarkerPath(session)
	os.Remove(marker)
	defer os.Remove(marker)

	if !LazyShouldInject(session, "line-1") {
		t.Fatal("first injection must pass")
	}
	if LazyShouldInject(session, "line-1") {
		t.Fatal("same line within 15m must be suppressed")
	}
	if !LazyShouldInject(session, "line-2") {
		t.Fatal("changed line must inject")
	}
}
