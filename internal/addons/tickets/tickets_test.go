package tickets

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MaximShalankin/godpack/internal/addons"
	tconfig "github.com/MaximShalankin/godpack/internal/config"
)

func TestParseTicket(t *testing.T) {
	body := `# Ticket-075: Канбан-доска тикетов — аддон web UI

**Status:** OPEN (ждёт порции 2)
**Date:** 2026-10-31
**Related:** ticket-072, ticket-074

## DoD
- [x] доска
- [ ] мутации
- [ ] триггер
`
	c := ParseTicket("demo", "ticket-075.md", []byte(body))
	if c.Num != 75 || c.Title != "Канбан-доска тикетов — аддон web UI" {
		t.Fatalf("num=%d title=%q", c.Num, c.Title)
	}
	if c.Status != "OPEN" {
		t.Fatalf("status=%q", c.Status)
	}
	if c.Date != "2026-10-31" || c.Related == "" {
		t.Fatalf("date=%q related=%q", c.Date, c.Related)
	}
	if c.Total != 3 || c.Done != 1 {
		t.Fatalf("checkboxes %d/%d", c.Done, c.Total)
	}
}

func TestParseTicketNoHeader(t *testing.T) {
	c := ParseTicket("p", "ticket-003.md", []byte("просто текст без шапки\n"))
	if c.Status != StatusUnknown {
		t.Fatalf("status=%q, want %q", c.Status, StatusUnknown)
	}
	if c.Title != "ticket-075.md" && c.Title == "" {
		t.Fatal("title пуст")
	}
	if c.Num != 3 {
		t.Fatalf("num=%d", c.Num)
	}
}

func TestParseTicketStatusesVerbatim(t *testing.T) {
	for in, want := range map[string]string{
		"**Status:** PARKED":                  "PARKED",
		"**Status:** done":                    "DONE",
		"**Status:** WIP (порция 2)":          "WIP",
		"**Status:** REVIEW — ждёт владельца": "REVIEW",
		"**Status: DEFERRED**":                "DEFERRED", // вариант без ** у двоеточия
		"**Status:** **DONE** (2026-10-26)":   "DONE",     // маркдаун вокруг значения
		"**Status:** DONE.":                   "DONE",     // хвостовая пунктуация — не часть статуса
		"**Status:** PLANNING, фаза 2":        "PLANNING",
	} {
		c := ParseTicket("p", "ticket-001.md", []byte("# T\n\n"+in+"\n"))
		if c.Status != want {
			t.Errorf("%q → %q, want %q", in, c.Status, want)
		}
	}
}

func mkProject(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	if files != nil {
		os.MkdirAll(filepath.Join(dir, "tickets"), 0o755)
		for name, body := range files {
			if err := os.WriteFile(filepath.Join(dir, "tickets", name), []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	return dir
}

func TestBuildBoard(t *testing.T) {
	pinBuiltinSpec(t)
	p1 := mkProject(t, map[string]string{
		"ticket-002.md":            "# Ticket-002: Бета\n\n**Status:** IN_PROGRESS\n",
		"ticket-001.md":            "# Ticket-001: Альфа\n\n**Status:** OPEN\n",
		"readme.md":                "не тикет — игнор",
		"ticket-003-assets.sha256": "хвосты поставок — не тикет",
	})
	p2 := mkProject(t, map[string]string{
		"ticket-010.md": "# Ticket-010: Чужой\n\n**Status:** CLOSED\n",
		"ticket-011.md": "без шапки\n",
	})
	pEmpty := mkProject(t, nil) // без tickets/ — не ошибка

	cfg := &tconfig.Config{Sessions: map[string]*tconfig.SessionInfo{
		"alpha":     {Path: p1},
		"beta":      {Path: p2},
		"empty":     {Path: pEmpty},
		"alpha-dup": {Path: p1}, // тот же путь — дедупликация
	}}
	b := BuildBoard(cfg)
	if len(b.Errors) != 0 {
		t.Fatalf("errors=%v", b.Errors)
	}
	if len(b.Projects) != 2 {
		t.Fatalf("projects=%v", b.Projects)
	}
	var order []string
	total := 0
	for _, col := range b.Columns {
		order = append(order, col.Status)
		total += len(col.Cards)
	}
	want := []string{"OPEN", "IN_PROGRESS", "CLOSED", StatusUnknown}
	if strings.Join(order, ",") != strings.Join(want, ",") {
		t.Fatalf("columns=%v, want %v", order, want)
	}
	if total != 4 {
		t.Fatalf("total cards=%d, want 4", total)
	}
}

func TestBuildBoardNilConfig(t *testing.T) {
	pinBuiltinSpec(t)
	b := BuildBoard(nil)
	if len(b.Columns) != 0 || len(b.Projects) != 0 {
		t.Fatalf("ожидалась пустая доска, %+v", b)
	}
}

func withTestConfig(t *testing.T, cfg *tconfig.Config) {
	t.Helper()
	old := CurrentConfig
	CurrentConfig = func() *tconfig.Config { return cfg }
	t.Cleanup(func() { CurrentConfig = old })
}

func TestServePanelJS(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/panel.js", nil)
	w := httptest.NewRecorder()
	serve(w, r)
	if w.Code != http.StatusOK ||
		!strings.HasPrefix(w.Header().Get("Content-Type"), "application/javascript") {
		t.Fatalf("status=%d ct=%q", w.Code, w.Header().Get("Content-Type"))
	}
}

func TestServeBoard(t *testing.T) {
	pinBuiltinSpec(t)
	addons.SetAuthorizer(func(http.ResponseWriter, *http.Request) bool { return true })
	dir := mkProject(t, map[string]string{
		"ticket-001.md": "# Ticket-001: Альфа\n\n**Status:** OPEN\n",
	})
	withTestConfig(t, &tconfig.Config{Sessions: map[string]*tconfig.SessionInfo{
		"alpha": {Path: dir},
	}})

	r := httptest.NewRequest(http.MethodGet, "/api/board", nil)
	w := httptest.NewRecorder()
	serve(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d", w.Code)
	}
	var b Board
	if err := json.Unmarshal(w.Body.Bytes(), &b); err != nil {
		t.Fatal(err)
	}
	if len(b.Columns) != 1 || b.Columns[0].Status != "OPEN" || b.Columns[0].Cards[0].Num != 1 {
		t.Fatalf("board=%+v", b)
	}

	// POST — 405
	r = httptest.NewRequest(http.MethodPost, "/api/board", nil)
	w = httptest.NewRecorder()
	serve(w, r)
	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST: status=%d", w.Code)
	}
}

func TestServeBoardUnauthorized(t *testing.T) {
	addons.SetAuthorizer(func(w http.ResponseWriter, _ *http.Request) bool {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return false
	})
	withTestConfig(t, &tconfig.Config{})
	r := httptest.NewRequest(http.MethodGet, "/api/board", nil)
	w := httptest.NewRecorder()
	serve(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("status=%d, want 401", w.Code)
	}
}

func TestServeTraversal404(t *testing.T) {
	for _, p := range []string{"/../secrets", "/api", "/assets/panel.js", "/api/board/x"} {
		r := httptest.NewRequest(http.MethodGet, p, nil)
		w := httptest.NewRecorder()
		serve(w, r)
		if w.Code != http.StatusNotFound {
			t.Fatalf("%s: status=%d, want 404", p, w.Code)
		}
	}
}

func TestManifestRegistered(t *testing.T) {
	if !addons.Known(ID) {
		t.Fatal("tickets not registered")
	}
	var m addons.Manifest
	for _, cand := range addons.List() {
		if cand.ID == ID {
			m = cand
		}
	}
	if len(m.Panels) != 1 || m.Panels[0].Slot != "page" || m.Panels[0].Entry != "panel.js" {
		t.Fatalf("panels=%+v", m.Panels)
	}
}
