package instances

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestRequestAllocatesAndIsIdempotent(t *testing.T) {
	svc := NewService(t.TempDir())
	id1, err := svc.Request(Request{Project: "p", Actor: "test", Reason: "r", Ref: "HEAD", RequestID: "req-1"})
	if err != nil {
		t.Fatal(err)
	}
	if id1 != "i001" {
		t.Fatalf("id1 = %q, want i001", id1)
	}
	id2, err := svc.Request(Request{Project: "p", Actor: "test", Reason: "r", Ref: "HEAD", RequestID: "req-1"})
	if err != nil {
		t.Fatal(err)
	}
	if id2 != id1 {
		t.Fatalf("idempotent retry = %q, want %q", id2, id1)
	}
	id3, err := svc.Request(Request{Project: "p", Actor: "test", Reason: "r", Ref: "HEAD", RequestID: "req-2"})
	if err != nil {
		t.Fatal(err)
	}
	if id3 != "i002" {
		t.Fatalf("id3 = %q, want i002", id3)
	}
	st, err := svc.List("p")
	if err != nil {
		t.Fatal(err)
	}
	if st.Next != 3 || len(st.Instances) != 2 {
		t.Fatalf("state = %+v", st)
	}
}

func TestLegacyJournalIDsNotReusedAfterRename(t *testing.T) {
	root := t.TempDir()
	writeJournal := func(dir, project string, lines []string) {
		t.Helper()
		p := filepath.Join(root, dir, project)
		if err := os.MkdirAll(p, 0o700); err != nil {
			t.Fatal(err)
		}
		data := strings.Join(lines, "\n") + "\n"
		if err := os.WriteFile(filepath.Join(p, "events.jsonl"), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeJournal(".tgtmux-instances", "p", []string{
		`{"ts":"2026-11-01T00:00:00Z","type":"instance.created","project":"p","id":"i001","instance":{"id":"i001","status":"active"}}`,
		`{"ts":"2026-11-02T00:00:00Z","type":"instance.created","project":"p","id":"i007","instance":{"id":"i007","status":"active"}}`,
	})
	writeJournal(".tgtmux-instances", "legacy-only", []string{
		`{"ts":"2026-11-03T00:00:00Z","type":"instance.created","project":"legacy-only","id":"i003","instance":{"id":"i003","status":"active"}}`,
	})
	// Пост-rename каталог уже существует (первый запуск нового бинаря),
	// но журнал пуст — история осталась в legacy.
	if err := os.MkdirAll(filepath.Join(root, ".godpack-instances", "p"), 0o700); err != nil {
		t.Fatal(err)
	}

	svc := NewService(root)
	st, err := svc.List("p")
	if err != nil {
		t.Fatal(err)
	}
	if st.Next != 8 {
		t.Fatalf("next = %d, want 8 (legacy ids must be visible)", st.Next)
	}
	id, err := svc.Request(Request{Project: "p", Actor: "test", Ref: "HEAD", RequestID: "after-rename"})
	if err != nil {
		t.Fatal(err)
	}
	if id != "i008" {
		t.Fatalf("id = %q, want i008 (no reuse of legacy ids)", id)
	}
	if st, err := svc.List("legacy-only"); err != nil || st.Next != 4 {
		t.Fatalf("legacy-only state = %+v, err=%v", st, err)
	}
	projects, err := svc.Projects()
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(projects, ",")
	if !strings.Contains(joined, "legacy-only") || !strings.Contains(joined, "p") {
		t.Fatalf("projects = %v, want p and legacy-only", projects)
	}
}

func TestFailedIDIsNeverReused(t *testing.T) {
	svc := NewService(t.TempDir())
	id1, err := svc.Request(Request{Project: "p", Actor: "test", Ref: "HEAD", RequestID: "bad"})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.RecordFailed("p", id1, "boom"); err != nil {
		t.Fatal(err)
	}
	id2, err := svc.Request(Request{Project: "p", Actor: "test", Ref: "HEAD", RequestID: "bad"})
	if err != nil {
		t.Fatal(err)
	}
	if id1 != "i001" || id2 != "i002" {
		t.Fatalf("ids = %q, %q; want i001, i002", id1, id2)
	}
	in, ok, err := svc.Get("p", id1)
	if err != nil || !ok {
		t.Fatalf("get failed id: ok=%v err=%v", ok, err)
	}
	if in.Status != StatusFailed || in.Error != "boom" {
		t.Fatalf("failed instance = %+v", in)
	}
}

func TestRecordCreatedPersistsAcrossReopen(t *testing.T) {
	root := t.TempDir()
	svc := NewService(root)
	id, err := svc.Request(Request{Project: "p", Actor: "telegram", Reason: "manual", Ref: "HEAD"})
	if err != nil {
		t.Fatal(err)
	}
	in := Instance{
		ID: id, Child: "p--" + id, Branch: "inst/" + id,
		Path: "/tmp/p--" + id, BaseRef: "HEAD", BaseCommit: "abc123",
		TopicID: 42, Backend: "ds", Status: StatusActive,
	}
	if err := svc.RecordCreated("p", in); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, ".godpack-instances", "p", "events.jsonl")); err != nil {
		t.Fatalf("events log: %v", err)
	}
	svc2 := NewService(root)
	got, ok, err := svc2.Get("p", id)
	if err != nil || !ok {
		t.Fatalf("get: ok=%v err=%v", ok, err)
	}
	if got.Status != StatusActive || got.TopicID != 42 || got.Backend != "ds" || got.Path != in.Path {
		t.Fatalf("instance = %+v", got)
	}
}

func TestReadOnlyListDoesNotCreateProjectDir(t *testing.T) {
	root := t.TempDir()
	svc := NewService(root)
	st, err := svc.List("absent")
	if err != nil {
		t.Fatal(err)
	}
	if st.Project != "absent" || st.Next != 1 || len(st.Instances) != 0 {
		t.Fatalf("state = %+v", st)
	}
	if _, err := os.Stat(filepath.Join(root, ".godpack-instances", "absent")); !os.IsNotExist(err) {
		t.Fatalf("read-only list created project dir: %v", err)
	}
}

func TestClaimAndPending(t *testing.T) {
	svc := NewService(t.TempDir())
	id, err := svc.Request(Request{
		Project: "p", Actor: "hook", Ref: "HEAD",
		ParentSession: "mother", ParentPath: "/tmp/mother",
	})
	if err != nil {
		t.Fatal(err)
	}
	pending, err := svc.Pending(10 * time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 1 || pending[0].Instance.ID != id {
		t.Fatalf("pending = %+v", pending)
	}
	ok, err := svc.Claim("p", id, 10*time.Minute)
	if err != nil || !ok {
		t.Fatalf("claim: ok=%v err=%v", ok, err)
	}
	ok, err = svc.Claim("p", id, 10*time.Minute)
	if err != nil || ok {
		t.Fatalf("second claim must lose: ok=%v err=%v", ok, err)
	}
	pending, err = svc.Pending(10 * time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 0 {
		t.Fatalf("fresh creating must not be pending: %+v", pending)
	}
	ok, err = svc.Claim("p", id, time.Nanosecond)
	if err != nil || !ok {
		t.Fatalf("stale reclaim: ok=%v err=%v", ok, err)
	}
}

func TestConcurrentRequestsUniqueIDs(t *testing.T) {
	svc := NewService(t.TempDir())
	const n = 12
	var wg sync.WaitGroup
	ids := make(chan string, n)
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			id, err := svc.Request(Request{
				Project: "p", Actor: "test", Ref: "HEAD",
				RequestID: fmt.Sprintf("req-%d", i),
			})
			if err != nil {
				errs <- err
				return
			}
			ids <- id
		}(i)
	}
	wg.Wait()
	close(ids)
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for id := range ids {
		if seen[id] {
			t.Fatalf("duplicate id %q", id)
		}
		seen[id] = true
	}
	if len(seen) != n {
		t.Fatalf("ids = %d, want %d", len(seen), n)
	}
	st, err := svc.List("p")
	if err != nil {
		t.Fatal(err)
	}
	if st.Next != n+1 {
		t.Fatalf("next = %d, want %d", st.Next, n+1)
	}
}

// (delegate v1): ручки ребёнка из заявки сохраняются в записи и
// переживают replay журнала.
func TestRequestPersistsDelegateFields(t *testing.T) {
	svc := NewService(t.TempDir())
	mt := int64(4096)
	id, err := svc.Request(Request{
		Project: "proj", Backend: "ds", Harness: "claudecode", MaxTokens: &mt,
	})
	if err != nil {
		t.Fatalf("Request: %v", err)
	}
	st, err := svc.List("proj")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	in := st.Instances[id]
	if in == nil {
		t.Fatalf("instance %s not in state", id)
	}
	if in.Backend != "ds" || in.Harness != "claudecode" {
		t.Fatalf("backend/harness = %q/%q", in.Backend, in.Harness)
	}
	if in.MaxTokens == nil || *in.MaxTokens != 4096 {
		t.Fatalf("max_tokens = %v", in.MaxTokens)
	}
	// Копия указателя: мутация исходного не меняет запись.
	mt = 1
	if in.MaxTokens != nil && *in.MaxTokens == 1 {
		t.Fatal("MaxTokens должен копироваться, а не ссылаться")
	}
}
