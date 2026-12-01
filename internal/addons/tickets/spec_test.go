package tickets

// spec_test.go — спека vault-core: парсер, нормализация, кэш, фолбэк
// (порция 1). Существующие тесты доски пинят спеку на
// встроенный канон через pinBuiltinSpec — иначе порядок колонок зависит
// от наличия vault-core на машине.

import (
	"errors"
	"strings"
	"testing"
	"time"
)

const sampleSpec = `{
  "header": {"required": {"Status": {"enum": ["OPEN","IN_PROGRESS","DONE","DEFERRED","CANCELLED"]}, "Date": "…"}},
  "sections": {"recommended": ["Цель","Порции","DoD","Риски и ограничения","Хронология"]},
  "legacy": {"status_synonyms": {
    "DONE": ["closed","resolved","опубликован"],
    "IN_PROGRESS": ["wip","active","в работе"],
    "DEFERRED": ["deferred","отложен"]
  }}
}`

// pinSpec — подмена вызова vault-core на время теста (сброс кэша).
func pinSpec(t *testing.T, out []byte, err error) {
	t.Helper()
	specMu.Lock()
	oldExec, oldCache, oldAt := execSpec, specCache, specAt
	specCache, specAt = nil, timeZero()
	specMu.Unlock()
	execSpec = func() ([]byte, error) { return out, err }
	t.Cleanup(func() {
		specMu.Lock()
		defer specMu.Unlock()
		execSpec, specCache, specAt = oldExec, oldCache, oldAt
	})
}

func timeZero() (z time.Time) { return }

// pinBuiltinSpec — спека недоступна → встроенный канон (OPEN/
// IN_PROGRESS/CLOSED/PARKED), как до появления vault-core.
func pinBuiltinSpec(t *testing.T) {
	t.Helper()
	pinSpec(t, nil, errors.New("vault-core not found"))
}

func TestParseSpec(t *testing.T) {
	sp, err := parseSpec([]byte(sampleSpec))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(sp.Enum, ",") != "OPEN,IN_PROGRESS,DONE,DEFERRED,CANCELLED" {
		t.Fatalf("enum=%v", sp.Enum)
	}
	for in, want := range map[string]string{
		"CLOSED": "DONE", "closed": "DONE", "в работе": "IN_PROGRESS",
		"wip": "IN_PROGRESS", "DEFERRED": "DEFERRED", "open": "OPEN",
	} {
		if got := sp.NormalizeStatus(in); got != want {
			t.Errorf("normalize %q = %q, want %q", in, got, want)
		}
	}
	if sp.NormalizeStatus("PARKED") != "" { // не покрыто спекой — вербатим
		t.Error("PARKED должен остаться нераспознанным (gap спеки)")
	}
}

func TestSpecFallbackAndCache(t *testing.T) {
	pinBuiltinSpec(t)
	sp := SpecTickets()
	if sp != builtinSpec {
		t.Fatal("ожидался встроенный канон")
	}

	calls := 0
	specMu.Lock()
	specCache, specAt = nil, time.Time{} // сброс кэша между фазами теста
	execSpec = func() ([]byte, error) { calls++; return []byte(sampleSpec), nil }
	specMu.Unlock()
	sp = SpecTickets()
	if sp == builtinSpec || sp.Enum[2] != "DONE" {
		t.Fatalf("спека не подхватилась: %+v", sp.Enum)
	}
	SpecTickets()
	if calls != 1 {
		t.Fatalf("кэш не работает: exec вызван %d раз", calls)
	}
}

func TestBuildBoardSpecColumns(t *testing.T) {
	pinSpec(t, []byte(sampleSpec), nil)
	dir := mkProject(t, map[string]string{
		"ticket-001.md": "# Ticket-001: Свежее\n\n**Status:** OPEN\n",
		"ticket-002.md": "# Ticket-002: Старое\n\n**Status:** CLOSED\n",   // синоним → DONE
		"ticket-003.md": "# Ticket-003: Странное\n\n**Status:** PARKED\n", // gap спеки → вербатим
	})
	cfg := cfgWith(t, map[string]string{"alpha": dir})
	b := BuildBoard(cfg)
	var order []string
	for _, col := range b.Columns {
		order = append(order, col.Status)
	}
	if strings.Join(order, ",") != "OPEN,DONE,PARKED" {
		t.Fatalf("columns=%v (ждём enum спеки, затем вербатим)", order)
	}
	if strings.Join(b.StatusEnum, ",") != "OPEN,IN_PROGRESS,DONE,DEFERRED,CANCELLED" {
		t.Fatalf("status_enum=%v", b.StatusEnum)
	}
	if b.Columns[1].Cards[0].StatusNorm != "DONE" || b.Columns[1].Cards[0].Status != "CLOSED" {
		t.Fatalf("нормализация карточки: %+v", b.Columns[1].Cards[0])
	}
}
