package main

// answers_gate_test.go — адаптеры единого контракта решений:
// callback data, разбор MessageRef/текстового выбора, web-choice.
// Семантика resolver'а (first-answer-wins/stale/closed/cross-channel) —
// в internal/answers/answers_test.go.

import (
	"errors"
	"testing"

	"github.com/MaximShalankin/godpack/internal/answers"
	"github.com/MaximShalankin/godpack/internal/webui"
)

func TestAnswerCallbackData(t *testing.T) {
	if got := answerCallbackData("a_00112233445566", "2"); got != "ans:a_00112233445566:2" {
		t.Fatalf("%q", got)
	}
	// короткий: opaque id без имени сессии — обрезка 64 байта не нужна
	if len(answerCallbackData("a_00112233445566", "submit")) <= 64 {
		return
	}
	t.Fatal("callback data длиннее 64 байт")
}

func TestParseTGMessageRef(t *testing.T) {
	chat, msg, ok := parseTGMessageRef("tg:-100123:456")
	if !ok || chat != -100123 || msg != 456 {
		t.Fatalf("%d %d %v", chat, msg, ok)
	}
	if _, _, ok := parseTGMessageRef("web"); ok {
		t.Fatal("чужой префикс")
	}
	if _, _, ok := parseTGMessageRef("tg:0:0"); ok {
		t.Fatal("нулевые id не валидны")
	}
}

func TestParseChoiceIndices(t *testing.T) {
	got := parseChoiceIndices("1, 3", 4)
	if len(got) != 2 || got[0] != 0 || got[1] != 2 {
		t.Fatalf("%v", got)
	}
	if parseChoiceIndices("2", 1) != nil {
		t.Fatal("вне диапазона")
	}
	if parseChoiceIndices("x,y", 3) != nil {
		t.Fatal("не числа")
	}
}

func TestIsDigits(t *testing.T) {
	for s, want := range map[string]bool{"0": true, "12": true, "": false, "1a": false, "submit": false} {
		if isDigits(s) != want {
			t.Fatalf("%q: %v", s, isDigits(s))
		}
	}
}

func TestWebAskChoice(t *testing.T) {
	cases := []struct {
		req  webui.AnswerRequest
		want string
	}{
		{webui.AnswerRequest{Skip: true}, "skip"},
		{webui.AnswerRequest{MultiSelect: true}, "submit"},
		// web-выборка идёт текстом «1,3», а не submit'ом стор-выбора
		{webui.AnswerRequest{MultiSelect: true, Text: "1,3"}, "1,3"},
		{webui.AnswerRequest{OptionIndex: 2}, "2"},
		{webui.AnswerRequest{}, "0"},
		{webui.AnswerRequest{Text: "custom"}, "custom"},
	}
	for _, c := range cases {
		if got := webAskChoice(c.req); got != c.want {
			t.Fatalf("%+v → %q, хочу %q", c.req, got, c.want)
		}
	}
}

// кнопки карточки → TG-ряды: callback data «ans:<id>:<choice>».
func TestTGRowsFromCard(t *testing.T) {
	card := answers.CardFromAsk(answers.AskPayload{Labels: []string{"one", "two"}})
	card.Skip = true
	rows := tgRowsFromCard(card.Rows(func(choice string) string { return answerCallbackData("a_x", choice) }))
	if len(rows) != 3 {
		t.Fatalf("rows=%d", len(rows))
	}
	if rows[0][0].CallbackData != "ans:a_x:0" || rows[0][0].Text != "one" {
		t.Fatalf("%+v", rows[0][0])
	}
	if rows[2][0].CallbackData != "ans:a_x:skip" {
		t.Fatalf("%+v", rows[2][0])
	}
}

// : текст на вопрос с вариантами — номер 1-based или текст
// варианта; мусор — повторяемая ошибка (вопрос открыт), multi/без
// вариантов — текст как есть.
func TestNormalizeAskTextChoice(t *testing.T) {
	p := answers.AskPayload{Labels: []string{"chess_sim: сверка", "Inbox", "Новое"}}
	cases := []struct {
		text string
		want string
		err  bool
	}{
		{"1", "0", false},
		{"3", "2", false},
		{"4", "", true},
		{"0", "", true},
		{"inbox", "1", false}, // EqualFold
		{"ничем - это проверка", "", true},
	}
	for _, c := range cases {
		got, err := normalizeAskTextChoice(p, c.text)
		if c.err {
			if err == nil {
				t.Fatalf("%q: хочу ошибку, got %q", c.text, got)
			}
			var bad *askBadTextError
			if !errors.As(err, &bad) {
				t.Fatalf("%q: ошибка должна быть повторяемой (askBadTextError), got %T", c.text, err)
			}
			continue
		}
		if err != nil || got != c.want {
			t.Fatalf("%q: got (%q, %v), хочу %q", c.text, got, err, c.want)
		}
	}
	// multi и вопрос без вариантов — текст без разбора
	if got, err := normalizeAskTextChoice(answers.AskPayload{MultiSelect: true, Labels: []string{"a"}}, "1,3"); err != nil || got != "1,3" {
		t.Fatalf("multi: got (%q, %v)", got, err)
	}
	if got, err := normalizeAskTextChoice(answers.AskPayload{}, "свободный текст"); err != nil || got != "свободный текст" {
		t.Fatalf("no-options: got (%q, %v)", got, err)
	}
}
