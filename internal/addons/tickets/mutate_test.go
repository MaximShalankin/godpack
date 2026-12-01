package tickets

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tconfig "github.com/MaximShalankin/godpack/internal/config"
)

func cfgWith(t *testing.T, dirs map[string]string) *tconfig.Config {
	t.Helper()
	cfg := &tconfig.Config{Sessions: map[string]*tconfig.SessionInfo{}}
	for name, dir := range dirs {
		cfg.Sessions[name] = &tconfig.SessionInfo{Path: dir}
	}
	return cfg
}

func TestSetTicketStatus(t *testing.T) {
	dir := mkProject(t, map[string]string{
		"ticket-001.md": "# Ticket-001: Альфа\n\n**Status:** OPEN (ждёт порции 2)\n**Date:** 2026-11-01\n",
	})
	cfg := cfgWith(t, map[string]string{"alpha": dir})
	path := filepath.Join(dir, "tickets", "ticket-001.md")
	st, _ := os.Stat(path)

	mt, err := SetTicketStatus(cfg, "alpha", "ticket-001.md", "in_progress", st.ModTime().UnixNano())
	if err != nil {
		t.Fatal(err)
	}
	body, _ := os.ReadFile(path)
	if !strings.Contains(string(body), "**Status:** IN_PROGRESS (ждёт порции 2)") {
		t.Fatalf("суффикс потерян: %q", body)
	}
	if !strings.Contains(string(body), "# Ticket-001: Альфа") {
		t.Fatal("заголовок потерян")
	}
	st2, _ := os.Stat(path)
	if mt != st2.ModTime().UnixNano() {
		t.Fatal("mtime ответа != mtime файла")
	}

	// mtime-guard: старое mtime → конфликт. Файл сдвигаем Chtimes явно:
	// на ФС с грубой гранулярностью mtime (overlayfs в контейнере,
	//) первая запись могла остаться в том же тике, и
	// st.ModTime() совпал бы с текущим — тест проходил бы случайно.
	stale := time.Unix(1_700_000_000, 0)
	current := stale.Add(2 * time.Second)
	if err := os.Chtimes(path, current, current); err != nil {
		t.Fatal(err)
	}
	if _, err := SetTicketStatus(cfg, "alpha", "ticket-001.md", "CLOSED", stale.UnixNano()); err != ErrConflict {
		t.Fatalf("ожидался ErrConflict, got %v", err)
	}
	// Чужой проект → 403.
	if _, err := SetTicketStatus(cfg, "evil", "ticket-001.md", "CLOSED", 0); err != ErrForbidden {
		t.Fatalf("ожидался ErrForbidden, got %v", err)
	}
	// Traversal в имени файла → 400.
	if _, err := SetTicketStatus(cfg, "alpha", "../CLAUDE.md", "CLOSED", 0); err != ErrBadRequest {
		t.Fatalf("ожидался ErrBadRequest, got %v", err)
	}
	// Нет такого файла → 404.
	if _, err := SetTicketStatus(cfg, "alpha", "ticket-999.md", "CLOSED", 0); err != ErrNotFound {
		t.Fatalf("ожидался ErrNotFound, got %v", err)
	}
}

func TestSetTicketStatusInsertMissing(t *testing.T) {
	dir := mkProject(t, map[string]string{
		"ticket-002.md": "# Ticket-002: Без шапки статуса\n\nТекст.\n",
	})
	cfg := cfgWith(t, map[string]string{"alpha": dir})
	if _, err := SetTicketStatus(cfg, "alpha", "ticket-002.md", "PARKED", 0); err != nil {
		t.Fatal(err)
	}
	body, _ := os.ReadFile(filepath.Join(dir, "tickets", "ticket-002.md"))
	want := "# Ticket-002: Без шапки статуса\n\n**Status:** PARKED\n"
	if !strings.Contains(string(body), want) {
		t.Fatalf("вставка после заголовка не сработала: %q", body)
	}
}

func TestSetTicketTitle(t *testing.T) {
	dir := mkProject(t, map[string]string{
		"ticket-003.md": "# Ticket-003: Старое\n\n**Status:** OPEN\n",
	})
	cfg := cfgWith(t, map[string]string{"alpha": dir})
	if _, err := SetTicketTitle(cfg, "alpha", "ticket-003.md", "Новое", 0); err != nil {
		t.Fatal(err)
	}
	body, _ := os.ReadFile(filepath.Join(dir, "tickets", "ticket-003.md"))
	if !strings.Contains(string(body), "# Ticket-003: Новое") {
		t.Fatalf("заголовок не сменился: %q", body)
	}
	if c := ParseTicket("alpha", "ticket-003.md", body); c.Title != "Новое" || c.Status != "OPEN" {
		t.Fatalf("reparse: %+v", c)
	}
}

func TestCreateTicket(t *testing.T) {
	dir := mkProject(t, map[string]string{
		"ticket-001.md":       "# Ticket-001: А\n\n**Status:** CLOSED\n",
		"ticket-007.md":       "# Ticket-007: Б\n\n**Status:** OPEN\n",
		"ticket-007-x.sha256": "не тикет",
	})
	cfg := cfgWith(t, map[string]string{"alpha": dir})
	c, err := CreateTicket(cfg, "alpha", "Свежий тикет", "Проверка создания")
	if err != nil {
		t.Fatal(err)
	}
	if c.Num != 8 || c.File != "ticket-008.md" || c.Status != "OPEN" {
		t.Fatalf("card=%+v", c)
	}
	body, _ := os.ReadFile(filepath.Join(dir, "tickets", "ticket-008.md"))
	if !strings.Contains(string(body), "# Ticket-008: Свежий тикет") ||
		!strings.Contains(string(body), "**Status:** OPEN") ||
		!strings.Contains(string(body), "Проверка создания") ||
		!strings.Contains(string(body), "## 1. Порции") ||
		!strings.Contains(string(body), "## 3. Риски и ограничения") ||
		!strings.Contains(string(body), time.Now().Format("2006-01-02")) {
		t.Fatalf("шаблон: %q", body)
	}
	// Повторное создание — следующий номер, не перезапись.
	c2, err := CreateTicket(cfg, "alpha", "Второй", "")
	if err != nil || c2.Num != 9 {
		t.Fatalf("c2=%+v err=%v", c2, err)
	}
	// Чужой проект → 403.
	if _, err := CreateTicket(cfg, "evil", "X", ""); err != ErrForbidden {
		t.Fatalf("ожидался ErrForbidden, got %v", err)
	}
}
