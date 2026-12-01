package tickets

// classify_test.go — эвристики авторазметки бесшапочных (
// порция 1).

import (
	"strings"
	"testing"
)

func TestClassifyNoStatus(t *testing.T) {
	dir := mkProject(t, map[string]string{
		"ticket-001.md": "# Ticket-001: PARKED — канонизация vault\n\n- [ ] a\n- [ ] b\n", // маркер сильнее чекбоксов
		"ticket-002.md": "# Ticket-002: Всё сделано\n\n- [x] a\n- [x] b\n",                // all-done
		"ticket-003.md": "# Ticket-003: Отмена эксперимента\n\nтекст\n",
		"ticket-004.md": "# Ticket-004: Undone work\n\nтекст\n", // «Undone» ≠ DONE — остаток
		"ticket-005.md": "# Ticket-005: ✅ релиз\n\nтекст\n",
		"ticket-006.md": "# Ticket-006: Обычный план\n\n- [ ] a\n",       // нет сигнала — остаток
		"ticket-007.md": "# Ticket-007: Уже канон\n\n**Status:** OPEN\n", // не бесшапочный
	})
	cfg := cfgWith(t, map[string]string{"alpha": dir})

	heur, rest := ClassifyNoStatus(cfg)
	got := map[string]Classification{}
	for _, h := range heur {
		got[h.File] = h
	}
	if len(heur) != 4 || len(rest) != 2 {
		t.Fatalf("heur=%d rest=%d", len(heur), len(rest))
	}
	if c := got["ticket-001.md"]; c.To != "DEFERRED" {
		t.Errorf("001: %+v", c)
	}
	if c := got["ticket-002.md"]; c.To != "DONE" || c.Reason != "checkboxes:all-done" {
		t.Errorf("002: %+v", c)
	}
	if c := got["ticket-003.md"]; c.To != "CANCELLED" {
		t.Errorf("003: %+v", c)
	}
	if c := got["ticket-005.md"]; c.To != "DONE" {
		t.Errorf("005: %+v", c)
	}
	var restFiles []string
	for _, r := range rest {
		restFiles = append(restFiles, r.File)
	}
	if restFiles[0] != "ticket-004.md" || restFiles[1] != "ticket-006.md" {
		t.Errorf("rest=%v", restFiles)
	}
}

func TestParseLLMReply(t *testing.T) {
	r, err := parseLLMReply(`Вот ответ: {"status":"done","confidence":"high"}`)
	if err != nil || r.Status != "DONE" || r.Confidence != "high" {
		t.Fatalf("%v %+v", err, r)
	}
	if _, err := parseLLMReply(`{"status":"MAYBE"}`); err == nil {
		t.Fatal("статус вне enum должен отклоняться")
	}
	if _, err := parseLLMReply(`нет json`); err == nil {
		t.Fatal("мусор должен отклоняться")
	}
}

func TestLLMClassify(t *testing.T) {
	old := llmQuery
	defer func() { llmQuery = old }()
	llmQuery = func(opts LLMOptions, prompt string) (string, error) {
		switch {
		case strings.Contains(prompt, "ticket-001.md"):
			return `{"status":"DONE","confidence":"high"}`, nil
		case strings.Contains(prompt, "ticket-002.md"):
			return `{"status":"OPEN","confidence":"low"}`, nil
		default:
			return `мусор без json`, nil
		}
	}
	dir := mkProject(t, map[string]string{
		"ticket-001.md": "# Ticket-001: A\n\nтекст\n",
		"ticket-002.md": "# Ticket-002: B\n\nтекст\n",
		"ticket-003.md": "# Ticket-003: C\n\nтекст\n",
	})
	cfg := cfgWith(t, map[string]string{"alpha": dir})
	_, rest := ClassifyNoStatus(cfg)
	if len(rest) != 3 {
		t.Fatalf("rest=%d", len(rest))
	}
	decided, unsure, errs := LLMClassify(cfg, rest, LLMOptions{Workers: 2})
	if len(errs) != 0 {
		t.Fatalf("errs=%v", errs)
	}
	if len(decided) != 1 || decided[0].File != "ticket-001.md" || decided[0].To != "DONE" {
		t.Fatalf("decided=%+v", decided)
	}
	if len(unsure) != 2 { // low + parse-error
		t.Fatalf("unsure=%+v", unsure)
	}
}
