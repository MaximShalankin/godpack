package tickets

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MaximShalankin/godpack/internal/actions"
	tconfig "github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/eventlog"
)

func TestStartTicket(t *testing.T) {
	dir := mkProject(t, map[string]string{
		"ticket-005.md": "# Ticket-005: Старт\n\n**Status:** OPEN\n",
	})
	cfg := cfgWith(t, map[string]string{"alpha": dir})
	path := filepath.Join(dir, "tickets", "ticket-005.md")
	st, _ := os.Stat(path)

	var gotSess, gotText string
	var gotSource eventlog.Source
	oldD, oldA := DeliverUserText, AppendEvent
	DeliverUserText = func(_ *tconfig.Config, sess, text string, source eventlog.Source, _ func(string)) (actions.DeliveryResult, error) {
		gotSess, gotText, gotSource = sess, text, source
		return actions.DeliveryResult{Kind: "delivered"}, nil
	}
	var evLogged []eventlog.Event
	AppendEvent = func(s string, ev eventlog.Event) { evLogged = append(evLogged, ev) }
	t.Cleanup(func() { DeliverUserText, AppendEvent = oldD, oldA })

	mt, auto, err := StartTicket(cfg, "alpha", "ticket-005.md", st.ModTime().UnixNano())
	if err != nil {
		t.Fatal(err)
	}
	if mt == 0 || auto {
		t.Fatalf("mt=%d auto=%v", mt, auto)
	}
	body, _ := os.ReadFile(path)
	if !strings.Contains(string(body), "**Status:** IN_PROGRESS") {
		t.Fatalf("статус не сменился: %q", body)
	}
	if gotSess != "alpha" || !strings.Contains(gotText, "tickets/ticket-005.md") ||
		gotSource != eventlog.SourceSystem {
		t.Fatalf("deliver: sess=%q text=%q source=%q", gotSess, gotText, gotSource)
	}
	if len(evLogged) != 1 || evLogged[0].Meta["kind"] != "ticket_start" {
		t.Fatalf("event=%+v", evLogged)
	}

	// Повторный запуск — осмысленное «уже в работе», промпт не уходит.
	gotText = ""
	_, _, err = StartTicket(cfg, "alpha", "ticket-005.md", mt)
	if !errors.Is(err, ErrAlreadyInProgress) {
		t.Fatalf("ожидался ErrAlreadyInProgress, got %v", err)
	}
	if gotText != "" {
		t.Fatal("промпт ушёл повторно")
	}
}

func TestStartTicketDeliveryFailure(t *testing.T) {
	dir := mkProject(t, map[string]string{
		"ticket-006.md": "# Ticket-006: Х\n\n**Status:** PARKED\n",
	})
	cfg := cfgWith(t, map[string]string{"alpha": dir})
	oldD := DeliverUserText
	DeliverUserText = func(_ *tconfig.Config, _, _ string, _ eventlog.Source, _ func(string)) (actions.DeliveryResult, error) {
		return actions.DeliveryResult{}, errors.New("session dead")
	}
	t.Cleanup(func() { DeliverUserText = oldD })

	_, _, err := StartTicket(cfg, "alpha", "ticket-006.md", 0)
	if err == nil || !strings.Contains(err.Error(), "доставка") {
		t.Fatalf("err=%v", err)
	}
	// Статус всё равно сменился (спека: статус → доставка, без отката).
	body, _ := os.ReadFile(filepath.Join(dir, "tickets", "ticket-006.md"))
	if !strings.Contains(string(body), "**Status:** IN_PROGRESS") {
		t.Fatal("статус должен остаться IN_PROGRESS при сбое доставки")
	}
}

func TestStartTicketNoSeam(t *testing.T) {
	dir := mkProject(t, map[string]string{
		"ticket-007.md": "# Ticket-007: Без шва\n\n**Status:** OPEN\n",
	})
	cfg := cfgWith(t, map[string]string{"alpha": dir})
	oldD := DeliverUserText
	DeliverUserText = nil // шов не подключён: статус меняется, доставки нет
	t.Cleanup(func() { DeliverUserText = oldD })
	if _, _, err := StartTicket(cfg, "alpha", "ticket-007.md", 0); err != nil {
		t.Fatal(err)
	}
	body, _ := os.ReadFile(filepath.Join(dir, "tickets", "ticket-007.md"))
	if !strings.Contains(string(body), "**Status:** IN_PROGRESS") {
		t.Fatal("статус не сменился")
	}
}
