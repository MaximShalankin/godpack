package eventlog

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

func testLog(t *testing.T) *Log {
	t.Helper()
	l := New(t.TempDir())
	l.Now = func() time.Time {
		return time.Date(2026, 10, 26, 12, 0, 0, 0, time.UTC)
	}
	return l
}

func mustAppend(t *testing.T, l *Log, session string, ev Event) Event {
	t.Helper()
	got, err := l.Append(session, ev)
	if err != nil {
		t.Fatalf("append: %v", err)
	}
	return got
}

func TestEventLogAppendRead(t *testing.T) {
	l := testLog(t)
	for i := 0; i < 3; i++ {
		ev := mustAppend(t, l, "demo", Event{
			Source: SourceHook,
			Type:   TypeUserMessage,
			Role:   RoleUser,
			Text:   fmt.Sprintf("m%d", i),
		})
		if ev.Seq != int64(i+1) {
			t.Fatalf("event %d: seq=%d, want %d", i, ev.Seq, i+1)
		}
		if ev.Session != "demo" || ev.Source != SourceHook || ev.TS.IsZero() {
			t.Fatalf("event %d not filled: %+v", i, ev)
		}
	}

	res, err := l.ReadTail("demo", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Events) != 3 || res.LastSeq != 3 || res.Skipped != 0 || res.Gap {
		t.Fatalf("tail: %+v", res)
	}
	if n, ok := l.LastSeq("demo"); !ok || n != 3 {
		t.Fatalf("LastSeq=%d ok=%v, want 3", n, ok)
	}
	for i, ev := range res.Events {
		if ev.Seq != int64(i+1) || ev.Text != fmt.Sprintf("m%d", i) {
			t.Errorf("event %d: %+v", i, ev)
		}
	}

	res, err = l.ReadTail("demo", 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Events) != 2 || res.Events[0].Seq != 2 || res.Events[1].Seq != 3 {
		t.Fatalf("tail limit: %+v", res)
	}

	res, err = l.ReadAfter("demo", 1, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Events) != 2 || res.Events[0].Seq != 2 || res.Gap {
		t.Fatalf("after 1: %+v", res)
	}

	res, err = l.ReadAfter("demo", 3, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Events) != 0 || res.LastSeq != 0 {
		t.Fatalf("after 3: %+v", res)
	}

	// afterSeq<=0 — это tail, без ложного gap.
	res, err = l.ReadAfter("demo", 0, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Events) != 2 || res.Gap {
		t.Fatalf("after 0: %+v", res)
	}
}

func TestEventLogSeqPersists(t *testing.T) {
	l := testLog(t)
	mustAppend(t, l, "s", Event{Type: TypeUserMessage, Text: "one"})

	l2 := New(l.Dir)
	l2.Now = l.Now
	ev := mustAppend(t, l2, "s", Event{Type: TypeUserMessage, Text: "two"})
	if ev.Seq != 2 {
		t.Fatalf("seq after reopen = %d, want 2", ev.Seq)
	}
}

func TestEventLogConcurrentAppends(t *testing.T) {
	l := testLog(t)
	l.MaxFileBytes = -1
	const n = 100
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, err := l.Append("s", Event{
				Type: TypeAssistantNote,
				Text: fmt.Sprintf("event %d", i),
			})
			if err != nil {
				errs <- err
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("append: %v", err)
	}

	res, err := l.ReadTail("s", MaxLimit)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Events) != n {
		t.Fatalf("read %d events, want %d", len(res.Events), n)
	}
	seen := map[int64]bool{}
	for _, ev := range res.Events {
		if ev.Seq < 1 || ev.Seq > n {
			t.Errorf("seq out of range: %d", ev.Seq)
		}
		if seen[ev.Seq] {
			t.Errorf("duplicate seq %d", ev.Seq)
		}
		seen[ev.Seq] = true
	}
	if len(seen) != n {
		t.Errorf("unique seqs=%d, want %d", len(seen), n)
	}
}

func TestEventLogSkipsCorruptLines(t *testing.T) {
	l := testLog(t)
	mustAppend(t, l, "s", Event{Type: TypeUserMessage, Text: "good-1"})

	f, err := os.OpenFile(l.sessionPath("s"), os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("{not json}\n"); err != nil {
		t.Fatal(err)
	}
	f.Close()

	mustAppend(t, l, "s", Event{Type: TypeAssistantMessage, Text: "good-2"})
	res, err := l.ReadTail("s", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Events) != 2 || res.Skipped != 1 || res.LastSeq != 2 {
		t.Fatalf("corrupt read: %+v", res)
	}
}

func TestEventLogRotationAndReadAcrossFiles(t *testing.T) {
	l := testLog(t)
	l.MaxFileBytes = 1000
	const n = 12
	for i := 0; i < n; i++ {
		mustAppend(t, l, "s", Event{
			Type: TypeToolFinished,
			Text: strings.Repeat("x", 60),
			Meta: map[string]any{"i": i},
		})
	}
	if _, err := os.Stat(l.sessionPath("s") + ".1"); err != nil {
		t.Fatalf("expected rotated file: %v", err)
	}

	res, err := l.ReadTail("s", 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Events) != n {
		t.Fatalf("read %d events across rotation, want %d", len(res.Events), n)
	}
	for i, ev := range res.Events {
		if ev.Seq != int64(i+1) {
			t.Errorf("event %d: seq=%d", i, ev.Seq)
		}
	}

	// afterSeq в предыдущем файле: склеиваем .1 и текущий, gap не нужен.
	res, err = l.ReadAfter("s", 3, 100)
	if err != nil {
		t.Fatal(err)
	}
	if res.Gap {
		t.Errorf("unexpected gap: %+v", res)
	}
	if len(res.Events) != n-3 || res.Events[0].Seq != 4 {
		t.Fatalf("after rotation: %+v", res)
	}
}

func TestEventLogReadAfterGap(t *testing.T) {
	l := testLog(t)
	l.MaxFileBytes = -1
	l.TailBytes = 128 << 10
	for i := 0; i < 300; i++ {
		mustAppend(t, l, "s", Event{
			Type: TypeToolFinished,
			Text: strings.Repeat("y", 1000),
		})
	}
	res, err := l.ReadAfter("s", 5, 100)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Gap {
		t.Fatalf("expected gap, got %+v", res)
	}
	if len(res.Events) == 0 {
		t.Fatalf("expected some tail events")
	}
	for _, ev := range res.Events {
		if ev.Seq <= 5 {
			t.Errorf("event <= afterSeq: %d", ev.Seq)
		}
	}
}

func TestEventLogCleanupRetention(t *testing.T) {
	l := testLog(t)
	l.Retention = 24 * time.Hour
	mustAppend(t, l, "old/session", Event{Type: TypeUserMessage, Text: "old"})
	mustAppend(t, l, "fresh", Event{Type: TypeUserMessage, Text: "fresh"})

	old := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(l.sessionPath("old/session"), old, old); err != nil {
		t.Fatal(err)
	}
	if err := l.Cleanup(time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(l.sessionPath("old/session")); !os.IsNotExist(err) {
		t.Errorf("old log still exists: %v", err)
	}
	if _, err := os.Stat(l.seqPath("old/session")); !os.IsNotExist(err) {
		t.Errorf("old seq still exists: %v", err)
	}
	if _, err := os.Stat(l.sessionPath("fresh")); err != nil {
		t.Errorf("fresh log removed: %v", err)
	}
}

func TestEventLogTruncatesTextAndMeta(t *testing.T) {
	l := testLog(t)
	l.MaxTextBytes = 120
	l.MaxMetaStringBytes = 80
	long := strings.Repeat("привет ", 200)
	mustAppend(t, l, "s", Event{
		Type: TypeToolFinished,
		Text: long,
		Meta: map[string]any{
			"output": long,
			"items":  []string{long, "short"},
		},
	})

	res, err := l.ReadTail("s", 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Events) != 1 {
		t.Fatalf("events: %+v", res)
	}
	ev := res.Events[0]
	if len(ev.Text) >= len(long) || !strings.Contains(ev.Text, "truncated") || !utf8.ValidString(ev.Text) {
		t.Errorf("text not truncated: len=%d", len(ev.Text))
	}
	out, _ := ev.Meta["output"].(string)
	if len(out) >= len(long) || !strings.Contains(out, "truncated") {
		t.Errorf("meta output not truncated: len=%d", len(out))
	}
	items, _ := ev.Meta["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("items: %#v", ev.Meta["items"])
	}
	first, _ := items[0].(string)
	if len(first) >= len(long) || !strings.Contains(first, "truncated") {
		t.Errorf("meta item not truncated: len=%d", len(first))
	}
}

func TestTruncateText(t *testing.T) {
	if got := TruncateText("short", 100); got != "short" {
		t.Errorf("short changed: %q", got)
	}
	if got := TruncateText("short", -1); got != "short" {
		t.Errorf("negative max changed: %q", got)
	}
	s := "a" + strings.Repeat("б", 200)
	got := TruncateText(s, 51)
	if !utf8.ValidString(got) {
		t.Fatalf("invalid utf8: %q", got)
	}
	if !strings.Contains(got, "truncated") {
		t.Fatalf("no marker: %q", got)
	}
	if !strings.HasPrefix(got, "a") {
		t.Errorf("head lost: %q", got)
	}
	if !strings.HasSuffix(got, strings.Repeat("б", 5)) {
		t.Errorf("tail lost: %q", got)
	}
}

func TestEventLogSIDIsPathSafe(t *testing.T) {
	for _, session := range []string{
		"home/user/projects/demo",
		"проект с пробелом",
		"a+b/c=",
	} {
		sid := SID(session)
		if sid == "" {
			t.Fatalf("empty sid for %q", session)
		}
		if strings.ContainsAny(sid, `/\+= `) {
			t.Errorf("unsafe sid %q for %q", sid, session)
		}
		l := New(filepath.Join(t.TempDir(), "events"))
		path := l.sessionPath(session)
		if filepath.Dir(path) != l.Dir {
			t.Errorf("session escaped dir: %q", path)
		}
	}
}

func TestEventLogEmptyErrors(t *testing.T) {
	l := testLog(t)
	if _, err := l.Append("", Event{Type: TypeUserMessage}); err == nil {
		t.Error("empty session: want error")
	}
	if _, err := l.Append("s", Event{}); err == nil {
		t.Error("empty type: want error")
	}
	if _, err := l.ReadTail("", 10); err == nil {
		t.Error("empty session read: want error")
	}
}

func TestEventLogReadBefore(t *testing.T) {
	l := testLog(t)
	for i := 0; i < 10; i++ {
		mustAppend(t, l, "s", Event{Type: TypeUserMessage, Text: fmt.Sprintf("m%d", i)})
	}
	res, err := l.ReadBefore("s", 6, 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Events) != 3 || res.Events[0].Seq != 3 || res.Events[2].Seq != 5 || !res.More {
		t.Fatalf("before: %+v", res)
	}
	res, err = l.ReadBefore("s", 3, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Events) != 2 || res.Events[0].Seq != 1 || res.Events[1].Seq != 2 || res.More {
		t.Fatalf("before start: %+v", res)
	}
	res, _ = l.ReadBefore("s", 1, 10)
	if len(res.Events) != 0 {
		t.Fatalf("before 1: %+v", res)
	}
}

func TestSIDLongKeyHashed(t *testing.T) {
	longA := strings.Repeat("x", 5000)
	longB := strings.Repeat("x", 4999) + "y"
	a := SID(longA)
	b := SID(longB)
	if len(a) > 180 || len(b) > 180 {
		t.Fatalf("sid too long for a filename: %d/%d", len(a), len(b))
	}
	if a == b {
		t.Fatalf("different long keys collide: %q", a)
	}
	if SID(longA) != a {
		t.Fatal("SID is not deterministic")
	}
	if len(SID("short")) > 180 {
		t.Fatal("short sid unexpectedly hashed")
	}
}
