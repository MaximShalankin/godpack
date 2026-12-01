package tickets

// migrate_test.go — мигратор легаси-статусов (порция 2):
// план (спека + блок Б), применение, идемпотентность, защита от
// внешней смены токена.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPlanMigrations(t *testing.T) {
	pinSpec(t, []byte(sampleSpec), nil)
	dir := mkProject(t, map[string]string{
		"ticket-001.md":      "# Ticket-001: Канон\n\n**Status:** OPEN\n",                     // уже канон
		"ticket-002.md":      "# Ticket-002: Синоним\n\n**Status:** CLOSED\n",                 // А → DONE
		"ticket-003.md":      "# Ticket-003: Расширение\n\n**Status:** ✅ готово 2026-09-01\n", // Б → DONE
		"ticket-004.md":      "# Ticket-004: Ручное\n\n**Status:** P0–P3\n",                   // В — ручная
		"ticket-005.md":      "# Ticket-005: Бесшапочное\n\nтекст без статуса\n",              // Г — нет строки
		"tooling-backlog.md": "# backlog\n\n**Status:** CLOSED\n",                             // вне серии
	})
	cfg := cfgWith(t, map[string]string{"alpha": dir})
	plan := PlanMigrations(cfg, nil)

	if len(plan.Migrations) != 2 {
		t.Fatalf("migrations=%v", plan.Migrations)
	}
	if plan.Migrations[0].From != "CLOSED" || plan.Migrations[0].To != "DONE" {
		t.Errorf("m0=%+v", plan.Migrations[0])
	}
	if plan.Migrations[1].From != "✅" || plan.Migrations[1].To != "DONE" {
		t.Errorf("m1=%+v", plan.Migrations[1])
	}
	if len(plan.Manual) != 1 || plan.Manual[0].From != "P0–P3" {
		t.Errorf("manual=%v", plan.Manual)
	}
	if len(plan.NoStatus) != 1 {
		t.Errorf("nostatus=%v", plan.NoStatus)
	}
}

func TestApplyMigrationsIdempotent(t *testing.T) {
	pinSpec(t, []byte(sampleSpec), nil)
	dir := mkProject(t, map[string]string{
		"ticket-001.md": "# Ticket-001: Старое\n\n**Status:** CLOSED (порция 2)\n\nтело\n",
	})
	cfg := cfgWith(t, map[string]string{"alpha": dir})

	plan := PlanMigrations(cfg, nil)
	if len(plan.Migrations) != 1 {
		t.Fatalf("plan=%v", plan.Migrations)
	}
	ApplyMigrations(plan, nil)

	body, err := os.ReadFile(filepath.Join(dir, "tickets", "ticket-001.md"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(body)
	if !strings.Contains(text, "**Status:** DONE (порция 2)") {
		t.Fatalf("суффикс потерян или статус не заменён:\n%s", text)
	}
	if !strings.Contains(text, "тело") {
		t.Fatal("тело потеряно")
	}
	// Повторный прогон — пустой план.
	if plan2 := PlanMigrations(cfg, nil); len(plan2.Migrations) != 0 {
		t.Fatalf("не идемпотентно: %v", plan2.Migrations)
	}
}

func TestApplyMigrationsLastStatusLine(t *testing.T) {
	pinSpec(t, []byte(sampleSpec), nil)
	dir := mkProject(t, map[string]string{
		// Две строки Status: парсер берёт последнюю — её и правим.
		"ticket-001.md": "# Ticket-001: Двойной\n\n**Status:** OPEN\n\ntекст\n\n**Status:** CLOSED (итог ниже)\n",
	})
	cfg := cfgWith(t, map[string]string{"alpha": dir})
	plan := PlanMigrations(cfg, nil)
	if len(plan.Migrations) != 1 || plan.Migrations[0].From != "CLOSED" {
		t.Fatalf("plan=%v", plan.Migrations)
	}
	ApplyMigrations(plan, nil)
	body, _ := os.ReadFile(filepath.Join(dir, "tickets", "ticket-001.md"))
	text := string(body)
	if !strings.Contains(text, "**Status:** DONE (итог ниже)") {
		t.Fatalf("последняя строка не заменена:\n%s", text)
	}
	if !strings.Contains(text, "**Status:** OPEN") {
		t.Fatal("первая строка не должна меняться")
	}
	if plan2 := PlanMigrations(cfg, nil); len(plan2.Migrations) != 0 {
		t.Fatalf("не идемпотентно: %v", plan2.Migrations)
	}
}

func TestApplyMigrationsConflict(t *testing.T) {
	pinSpec(t, []byte(sampleSpec), nil)
	dir := mkProject(t, map[string]string{
		"ticket-001.md": "# Ticket-001: Старое\n\n**Status:** CLOSED\n",
	})
	cfg := cfgWith(t, map[string]string{"alpha": dir})
	plan := PlanMigrations(cfg, nil)

	// Внешняя правка между планом и применением.
	if err := os.WriteFile(filepath.Join(dir, "tickets", "ticket-001.md"),
		[]byte("# Ticket-001: Старое\n\n**Status:** DONE\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var gotErr error
	ApplyMigrations(plan, func(_ Migration, err error) { gotErr = err })
	if gotErr != ErrConflict {
		t.Fatalf("ожидался ErrConflict, got %v", gotErr)
	}
}

func TestApplyInsertions(t *testing.T) {
	dir := mkProject(t, map[string]string{
		"ticket-001.md": "# Ticket-001: Бесшапочный\n\nтекст\n",
	})
	cfg := cfgWith(t, map[string]string{"alpha": dir})
	_, rest := ClassifyNoStatus(cfg)
	if len(rest) != 1 {
		t.Fatalf("rest=%v", rest)
	}
	rest[0].To = "DEFERRED"
	rest[0].Reason = "llm:high"

	ApplyInsertions(rest, nil)
	body, _ := os.ReadFile(filepath.Join(dir, "tickets", "ticket-001.md"))
	text := string(body)
	if !strings.Contains(text, "**Status:** DEFERRED (auto-078: llm)") {
		t.Fatalf("нет вставки с провенансом:\n%s", text)
	}
	if !strings.Contains(text, "текст") {
		t.Fatal("тело потеряно")
	}
	// Повтор: статус уже есть → ErrConflict, файл не тронут.
	var gotErr error
	ApplyInsertions(rest, func(_ Classification, err error) { gotErr = err })
	if gotErr != ErrConflict {
		t.Fatalf("ожидался ErrConflict, got %v", gotErr)
	}
}

func TestApplyInsertionsFrontmatter(t *testing.T) {
	dir := mkProject(t, map[string]string{
		"ticket-001.md": "---\ntitle: YAML-тикет\nstatus: done\n---\n\nтекст\n",
	})
	cfg := cfgWith(t, map[string]string{"alpha": dir})
	_, rest := ClassifyNoStatus(cfg)
	if len(rest) != 1 {
		t.Fatalf("rest=%v", rest)
	}
	rest[0].To = "DONE"
	rest[0].Reason = "llm:high"
	ApplyInsertions(rest, nil)
	body, _ := os.ReadFile(filepath.Join(dir, "tickets", "ticket-001.md"))
	text := string(body)
	i := strings.Index(text, "**Status:** DONE (auto-078: llm)")
	if i < 0 {
		t.Fatalf("нет вставки:\n%s", text)
	}
	// Вставка после закрывающего --- фронтматтера, не внутри него.
	fm := strings.Index(text, "---\n\n")
	if i < fm {
		t.Fatalf("вставка внутри фронтматтера:\n%s", text)
	}
}
