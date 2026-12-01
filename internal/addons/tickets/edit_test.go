package tickets

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSplitTicketStandard(t *testing.T) {
	text := "# Ticket-075: Канбан\n\n**Status:** OPEN\n**Date:** 2026-10-31\n**Related:** ticket-072\n**Owner:** maxim\n\n## 0. Цель\n\nТекст цели.\n"
	title, known, extraKeys, extraVals, body := splitTicket(text)
	if title != "Канбан" || known["status"] != "OPEN" || known["date"] != "2026-10-31" || known["related"] != "ticket-072" {
		t.Fatalf("title=%q known=%v", title, known)
	}
	if len(extraKeys) != 1 || extraKeys[0] != "Owner" || extraVals["Owner"] != "maxim" {
		t.Fatalf("extra: %v %v", extraKeys, extraVals)
	}
	if !strings.HasPrefix(body, "## 0. Цель") {
		t.Fatalf("body=%q", body)
	}
}

func TestSplitTicketLegacy(t *testing.T) {
	text := "просто заметка\nбез шапки\n"
	title, known, _, _, body := splitTicket(text)
	if title != "" || len(known) != 0 || body != text {
		t.Fatalf("легаси: title=%q known=%v body=%q", title, known, body)
	}
}

func TestReadUpdateTicketRoundTrip(t *testing.T) {
	dir := mkProject(t, map[string]string{
		"ticket-009.md": "# Ticket-009: Старое\n\n**Status:** OPEN\n**Owner:** maxim\n\n## 0. Цель\n\nСтарое тело.\n",
	})
	cfg := cfgWith(t, map[string]string{"alpha": dir})
	path := filepath.Join(dir, "tickets", "ticket-009.md")

	f, err := ReadTicket(cfg, "alpha", "ticket-009.md")
	if err != nil {
		t.Fatal(err)
	}
	if f.Title != "Старое" || f.Status != "OPEN" || f.Extra["Owner"] != "maxim" ||
		!strings.Contains(f.Body, "Старое тело.") || f.Mtime == 0 {
		t.Fatalf("form=%+v", f)
	}

	f.Title = "Новое"
	f.Status = "in_progress"
	f.Date = "2026-11-01"
	f.Body = "## 0. Цель\n\nНовое тело."
	if _, err := UpdateTicket(cfg, "alpha", "ticket-009.md", f); err != nil {
		t.Fatal(err)
	}
	body, _ := os.ReadFile(path)
	got := string(body)
	for _, want := range []string{
		"# Ticket-009: Новое", "**Status:** IN_PROGRESS", "**Date:** 2026-11-01",
		"**Owner:** maxim", "Новое тело.", // extra сохранено
	} {
		if !strings.Contains(got, want) {
			t.Errorf("нет %q в:\n%s", want, got)
		}
	}

	// mtime-guard: форма со старым mtime → конфликт.
	f.Mtime = 12345
	if _, err := UpdateTicket(cfg, "alpha", "ticket-009.md", f); err != ErrConflict {
		t.Fatalf("ожидался ErrConflict, got %v", err)
	}
}

func TestUpdateTicketLegacyAddsHeader(t *testing.T) {
	dir := mkProject(t, map[string]string{
		"ticket-010.md": "легаси-заметка\nбез всякой шапки\n",
	})
	cfg := cfgWith(t, map[string]string{"alpha": dir})
	f, err := ReadTicket(cfg, "alpha", "ticket-010.md")
	if err != nil {
		t.Fatal(err)
	}
	if f.Body == "" || f.Status != "" {
		t.Fatalf("легаси: %+v", f)
	}
	// Владелец заполнил поля формой — явная мутация, шапка появляется.
	f.Title = "Осмысленный"
	f.Status = "OPEN"
	if _, err := UpdateTicket(cfg, "alpha", "ticket-010.md", f); err != nil {
		t.Fatal(err)
	}
	body, _ := os.ReadFile(filepath.Join(dir, "tickets", "ticket-010.md"))
	if !strings.HasPrefix(string(body), "# Ticket-010: Осмысленный\n") ||
		!strings.Contains(string(body), "**Status:** OPEN") ||
		!strings.Contains(string(body), "легаси-заметка") {
		t.Fatalf("результат:\n%s", body)
	}
}
