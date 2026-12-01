package answers

// answers_test.go — сценарии тикета («Состав/Тесты»):
// first-answer-wins / stale / closed / cross-channel close (закрытие
// из другого канала) / текстовый fallback / карточка в канале без
// кнопок.

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func testStore(t *testing.T) *Store {
	t.Helper()
	return NewStore(filepath.Join(t.TempDir(), "answers"))
}

func mkAsk(t *testing.T, s *Store) Question {
	t.Helper()
	q, err := s.CreateAsk("sess", "/tmp/p", AskPayload{
		Index: 0, Total: 1, Header: "H", Question: "Q?",
		Labels: []string{"one", "two"}, Descriptions: []string{"d1", "d2"},
	})
	if err != nil {
		t.Fatal(err)
	}
	return q
}

// first-answer-wins: второй ответ из другого канала — ErrClosed.
func TestFirstAnswerWinsCrossChannel(t *testing.T) {
	s := testStore(t)
	q := mkAsk(t, s)
	var applied []string
	r := NewResolver(s)
	r.Register(KindAsk, func(a Answer, cur Question) error {
		applied = append(applied, a.Transport)
		return nil
	})
	res, err := r.Resolve(Answer{Kind: KindAsk, ObjectID: q.ID, Choice: "1", Transport: "telegram"})
	if err != nil || !res.Applied {
		t.Fatalf("первый ответ: res=%+v err=%v", res, err)
	}
	_, err = r.Resolve(Answer{Kind: KindAsk, ObjectID: q.ID, Choice: "0", Transport: "web"})
	if !errors.Is(err, ErrClosed) {
		t.Fatalf("второй ответ: ожидается ErrClosed, получено %v", err)
	}
	if len(applied) != 1 || applied[0] != "telegram" {
		t.Fatalf("handler применён один раз: %v", applied)
	}
	got, _ := s.Get(q.ID)
	if got.Status != StatusAnswered || got.AnsweredBy != "telegram" || got.Choice != "1" {
		t.Fatalf("статус после ответа: %+v", got)
	}
}

// closed: ответ на отменённый/закрытый вопрос.
func TestClosedAfterCancel(t *testing.T) {
	s := testStore(t)
	q := mkAsk(t, s)
	if _, err := s.Close(q.ID, StatusCancelled); err != nil {
		t.Fatal(err)
	}
	_, err := s.Answer(q.ID, Answer{Choice: "0", Transport: "web"}, nil)
	if !errors.Is(err, ErrClosed) {
		t.Fatalf("ответ на закрытый: %v", err)
	}
}

// stale: старый вопрос — первый ответ ErrStale, повтор в окне применяет.
func TestStaleConfirm(t *testing.T) {
	s := testStore(t)
	q := mkAsk(t, s)
	age(t, s, q.ID, 2*time.Hour)
	r := NewResolver(s)
	calls := 0
	r.Register(KindAsk, func(a Answer, cur Question) error { calls++; return nil })
	_, err := r.Resolve(Answer{Kind: KindAsk, ObjectID: q.ID, Choice: "0", Transport: "telegram"})
	if !errors.Is(err, ErrStale) {
		t.Fatalf("первый stale-ответ: %v", err)
	}
	if calls != 0 {
		t.Fatal("handler не должен зваться на stale-подтверждении")
	}
	res, err := r.Resolve(Answer{Kind: KindAsk, ObjectID: q.ID, Choice: "0", Transport: "telegram"})
	if err != nil || !res.Applied {
		t.Fatalf("второй ответ в окне: res=%+v err=%v", res, err)
	}
}

// закрытие сессии гасит все открытые вопросы (done-marker путь).
func TestCloseSession(t *testing.T) {
	s := testStore(t)
	q1 := mkAsk(t, s)
	q2, _ := s.CreateAsk("sess", "/tmp/p", AskPayload{Index: 1})
	other, _ := s.CreateAsk("other", "/tmp/p", AskPayload{Index: 0})
	if n := s.CloseSession("sess", StatusCancelled); n != 2 {
		t.Fatalf("закрыто %d, ожидалось 2", n)
	}
	for _, id := range []string{q1.ID, q2.ID} {
		got, _ := s.Get(id)
		if got.Status != StatusCancelled {
			t.Fatalf("%s: %s", id, got.Status)
		}
	}
	got, _ := s.Get(other.ID)
	if got.Status != StatusPending {
		t.Fatal("чужая сессия не тронута")
	}
}

// handler error → вопрос снова открыт, ответ можно повторить.
func TestHandlerErrorReopens(t *testing.T) {
	s := testStore(t)
	q := mkAsk(t, s)
	boom := errors.New("boom")
	r := NewResolver(s)
	fail := true
	r.Register(KindAsk, func(a Answer, cur Question) error {
		if fail {
			return boom
		}
		return nil
	})
	if _, err := r.Resolve(Answer{Kind: KindAsk, ObjectID: q.ID, Choice: "0", Transport: "web"}); !errors.Is(err, boom) {
		t.Fatalf("err=%v", err)
	}
	got, _ := s.Get(q.ID)
	if got.Status != StatusPending {
		t.Fatalf("после сбоя handler'а вопрос открыт, а не %s", got.Status)
	}
	fail = false
	if _, err := r.Resolve(Answer{Kind: KindAsk, ObjectID: q.ID, Choice: "0", Transport: "web"}); err != nil {
		t.Fatal(err)
	}
}

// текстовый fallback: открытый вопрос ищется по ссылке на карточку.
func TestFindByMessageRef(t *testing.T) {
	s := testStore(t)
	q := mkAsk(t, s)
	if _, err := s.SetMessageRef(q.ID, "tg:100:200"); err != nil {
		t.Fatal(err)
	}
	if got, ok := s.FindByMessageRef("tg:100:200"); !ok || got.ID != q.ID {
		t.Fatalf("fallback-поиск: %+v ok=%v", got, ok)
	}
	if _, err := s.Answer(q.ID, Answer{Choice: "0", Transport: "web"}, nil); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.FindByMessageRef("tg:100:200"); ok {
		t.Fatal("отвеченный вопрос больше не резолвится по карточке")
	}
}

// OpenAskByIndex — web адресует сессией+индексом.
func TestOpenAskByIndex(t *testing.T) {
	s := testStore(t)
	q := mkAsk(t, s)
	if got, ok := s.OpenAskByIndex("sess", 0); !ok || got.ID != q.ID {
		t.Fatalf(" %+v ok=%v", got, ok)
	}
	if _, ok := s.OpenAskByIndex("sess", 5); ok {
		t.Fatal("нет такого индекса")
	}
}

// multiselect: toggle в payload, submit читает Selected.
func TestMultiSelectToggle(t *testing.T) {
	s := testStore(t)
	q, _ := s.CreateAsk("sess", "", AskPayload{Index: 0, MultiSelect: true, Labels: []string{"a", "b", "c"}})
	q, err := s.ToggleOption(q.ID, 2)
	if err != nil {
		t.Fatal(err)
	}
	q, err = s.ToggleOption(q.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	p := q.Ask()
	if len(p.Selected) != 2 || p.Selected[0] != 0 || p.Selected[1] != 2 {
		t.Fatalf("selected=%v", p.Selected)
	}
	// повторный toggle снимает
	q, _ = s.ToggleOption(q.ID, 2)
	if got := q.Ask().Selected; len(got) != 1 || got[0] != 0 {
		t.Fatalf("после снятия: %v", got)
	}
}

// passthrough: единая точка входа для legacy-kind (permission).
func TestPassthrough(t *testing.T) {
	s := testStore(t)
	r := NewResolver(s)
	var seen Answer
	r.Register(KindPermission, func(a Answer, cur Question) error {
		seen = a
		return nil
	})
	res, err := r.ResolvePassthrough(Answer{
		Kind: KindPermission, ObjectID: "p_abc", Choice: "allow",
		Actor: "owner", Transport: "telegram", MessageRef: "tg:1:2",
	})
	if err != nil || !res.Applied {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	if seen.ObjectID != "p_abc" || seen.Choice != "allow" {
		t.Fatalf("handler увидел %+v", seen)
	}
	if _, err := r.ResolvePassthrough(Answer{Kind: KindGate, ObjectID: "x"}); !errors.Is(err, ErrNoHandler) {
		t.Fatalf("незарегистрированный kind: %v", err)
	}
}

// карточка в канале без кнопок — текстовое тело с fallback-подсказкой.
func TestCardTextBody(t *testing.T) {
	c := CardFromAsk(AskPayload{
		Header: "Lib", Question: "Which?",
		Labels: []string{"a", "b"}, Descriptions: []string{"first", ""},
	})
	body := c.TextBody()
	for _, want := range []string{"❓ Lib", "Which?", "1. a — first", "2. b", "Ответьте текстом"} {
		if !contains(body, want) {
			t.Fatalf("нет %q в:\n%s", want, body)
		}
	}
	// multiselect-подсказка другая
	c.MultiSelect = true
	if !contains(c.TextBody(), "номера вариантов через запятую") {
		t.Fatal("нет multiselect-подсказки")
	}
}

// один билдер: single и multiselect сетки, callback data фабрикой,
// отметки для перерисовки.
func TestCardRows(t *testing.T) {
	c := CardFromAsk(AskPayload{Header: "H", Labels: []string{"one", "two"}})
	c.Skip = true
	rows := c.Rows(func(ch string) string { return "ans:qid:" + ch })
	if len(rows) != 3 {
		t.Fatalf("rows=%d (2 опции + skip)", len(rows))
	}
	if rows[0][0].Data != "ans:qid:0" || rows[0][0].Text != "one" {
		t.Fatalf("row0=%+v", rows[0][0])
	}
	if rows[2][0].Text != "⏭ Skip" || rows[2][0].Choice != "skip" {
		t.Fatalf("skip=%+v", rows[2][0])
	}
	// multiselect: чекбоксы + submit, отметки из WithSelection
	cm := CardFromAsk(AskPayload{MultiSelect: true, Labels: []string{"a", "b"}})
	cm = cm.WithSelection([]int{1})
	rows = cm.Rows(func(ch string) string { return "ans:qid:" + ch })
	if rows[0][0].Text != "☐ a" || rows[1][0].Text != "☑ b" {
		t.Fatalf("чекбоксы: %+v / %+v", rows[0][0], rows[1][0])
	}
	if rows[2][0].Text != "✓ Submit" || rows[2][0].Choice != "submit" {
		t.Fatalf("submit=%+v", rows[2][0])
	}
}

// cross-channel close: стор фиксирует transport ответа — карточка в
// другом канале гасится по MessageRef/AnsweredBy (проверяем данные).
func TestCrossChannelCloseData(t *testing.T) {
	s := testStore(t)
	q := mkAsk(t, s)
	_, _ = s.SetMessageRef(q.ID, "tg:100:200")
	r := NewResolver(s)
	r.Register(KindAsk, func(a Answer, cur Question) error { return nil })
	if _, err := r.Resolve(Answer{Kind: KindAsk, ObjectID: q.ID, Choice: "1", Transport: "web", MessageRef: "web:1"}); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Get(q.ID)
	if got.AnsweredBy != "web" || got.Status != StatusAnswered {
		t.Fatalf("%+v", got)
	}
	// повтор из TG по той же карточке — closed, канал гасит кнопки
	if _, err := r.Resolve(Answer{Kind: KindAsk, ObjectID: q.ID, Choice: "0", Transport: "telegram"}); !errors.Is(err, ErrClosed) {
		t.Fatalf("%v", err)
	}
}

// id — opaque, без имени сессии.
func TestIDOpaque(t *testing.T) {
	s := testStore(t)
	q := mkAsk(t, s)
	if len(q.ID) != 16 || q.ID[:2] != "a_" {
		t.Fatalf("id=%q", q.ID)
	}
	if contains(q.ID, "sess") {
		t.Fatal("id не должен содержать имя сессии")
	}
}

func TestParseKind(t *testing.T) {
	for _, k := range []string{"permission", "ask", "gate", "park", "schedule"} {
		if got, ok := ParseKind(k); !ok || string(got) != k {
			t.Fatalf("%s: %v %v", k, got, ok)
		}
	}
	if _, ok := ParseKind("nope"); ok {
		t.Fatal("неизвестный kind")
	}
}

func contains(s, sub string) bool {
	return len(s) >= len(sub) && (func() bool {
		for i := 0; i+len(sub) <= len(s); i++ {
			if s[i:i+len(sub)] == sub {
				return true
			}
		}
		return false
	})()
}

// age — состарить вопрос напрямую (файл стора).
func age(t *testing.T, s *Store, id string, d time.Duration) {
	t.Helper()
	q, err := s.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	q.CreatedAt = time.Now().UTC().Add(-d)
	raw, _ := json.Marshal(q)
	if err := os.WriteFile(filepath.Join(s.Dir, id+".json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}
