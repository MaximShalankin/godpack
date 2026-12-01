package permissions

// pending_test.go — постоянный store разрешений:
// создание, поиск, первый ответ побеждает, stale-подтверждение.

import (
	"errors"
	"sync"
	"testing"
	"time"
)

func TestPendingLifecycle(t *testing.T) {
	dir := t.TempDir()
	store := NewPendingStore(dir)
	p, err := store.Create(Pending{
		Session: "demo", Project: "demo", Cwd: "/tmp/demo",
		Tool: "Bash", Summary: "git status",
		MessageID: 42, TopicID: 7,
	})
	if err != nil {
		t.Fatal(err)
	}
	if p.ID == "" || p.Status != PendingPending || p.CreatedAt.IsZero() {
		t.Fatalf("create: %+v", p)
	}

	got, err := store.Get(p.ID)
	if err != nil || got.Session != "demo" || got.Tool != "Bash" || got.MessageID != 42 {
		t.Fatalf("get: %+v err=%v", got, err)
	}
	list, err := store.ListSession("demo")
	if err != nil || len(list) != 1 {
		t.Fatalf("list: %+v err=%v", list, err)
	}

	answered, err := store.MarkAnswered(p.ID, "allow", "telegram")
	if err != nil {
		t.Fatal(err)
	}
	if answered.Status != PendingAnswered || answered.Decision != "allow" ||
		answered.AnsweredBy != "telegram" || answered.AnsweredAt == nil {
		t.Fatalf("answered: %+v", answered)
	}

	// Первый ответ побеждает: повтор — ErrPendingClosed, решение не меняется.
	if _, err := store.MarkAnswered(p.ID, "deny", "web"); !errors.Is(err, ErrPendingClosed) {
		t.Fatalf("повтор: err=%v", err)
	}
	got, _ = store.Get(p.ID)
	if got.Decision != "allow" {
		t.Fatalf("решение перезаписано: %+v", got)
	}

	if _, err := store.Get("p_missing"); !errors.Is(err, ErrPendingNotFound) {
		t.Fatalf("missing: err=%v", err)
	}
}

func TestPendingStaleNeedsConfirm(t *testing.T) {
	store := NewPendingStore(t.TempDir())
	p, err := store.Create(Pending{
		Session: "demo", Tool: "Bash", CreatedAt: time.Now().Add(-2 * time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.MarkAnswered(p.ID, "allow", "web"); !errors.Is(err, ErrPendingStale) {
		t.Fatalf("первый stale-ответ: err=%v", err)
	}
	got, _ := store.Get(p.ID)
	if got.ConfirmAt == nil || got.Status != PendingPending {
		t.Fatalf("confirm не выставлен: %+v", got)
	}
	// Второй ответ в окне подтверждения применяет решение.
	answered, err := store.MarkAnswered(p.ID, "allow", "web")
	if err != nil || answered.Status != PendingAnswered {
		t.Fatalf("второй ответ: %+v err=%v", answered, err)
	}
}

func TestPendingFirstAnswerWinsConcurrent(t *testing.T) {
	store := NewPendingStore(t.TempDir())
	p, err := store.Create(Pending{Session: "demo", Tool: "Bash"})
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for _, decision := range []string{"allow", "deny"} {
		d := decision
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := store.MarkAnswered(p.ID, d, "test")
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	ok, closed := 0, 0
	for err := range errs {
		switch {
		case err == nil:
			ok++
		case errors.Is(err, ErrPendingClosed):
			closed++
		default:
			t.Fatalf("unexpected: %v", err)
		}
	}
	if ok != 1 || closed != 1 {
		t.Fatalf("ok=%d closed=%d", ok, closed)
	}
	got, _ := store.Get(p.ID)
	if got.Status != PendingAnswered || (got.Decision != "allow" && got.Decision != "deny") {
		t.Fatalf("final: %+v", got)
	}
}

func TestPendingMarkExpired(t *testing.T) {
	store := NewPendingStore(t.TempDir())
	p, err := store.Create(Pending{Session: "demo", Tool: "Bash"})
	if err != nil {
		t.Fatal(err)
	}
	exp, err := store.MarkExpired(p.ID)
	if err != nil || exp.Status != PendingExpired {
		t.Fatalf("expire: %+v err=%v", exp, err)
	}
	if _, err := store.MarkAnswered(p.ID, "allow", "web"); !errors.Is(err, ErrPendingClosed) {
		t.Fatalf("answer после expire: %v", err)
	}
	if _, err := store.Get(p.ID); err != nil {
		t.Fatalf("файл должен остаться для аудита: %v", err)
	}
}

func TestPendingAnsweredByPane(t *testing.T) {
	store := NewPendingStore(t.TempDir())
	p, err := store.Create(Pending{Session: "demo", Tool: "Bash"})
	if err != nil {
		t.Fatal(err)
	}
	closed, err := store.MarkAnsweredByPane(p.ID)
	if err != nil || closed.Status != PendingAnswered || closed.AnsweredBy != "pane" || closed.Decision != "" {
		t.Fatalf("pane: %+v err=%v", closed, err)
	}
	if _, err := store.MarkAnswered(p.ID, "allow", "web"); !errors.Is(err, ErrPendingClosed) {
		t.Fatalf("после pane-ответа: %v", err)
	}
}

func TestPendingMarkReminded(t *testing.T) {
	store := NewPendingStore(t.TempDir())
	p, err := store.Create(Pending{Session: "demo", Tool: "Bash"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := store.MarkReminded(p.ID)
	if err != nil || got.RemindedAt == nil {
		t.Fatalf("reminded: %+v err=%v", got, err)
	}
}
