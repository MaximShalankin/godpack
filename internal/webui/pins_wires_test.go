package webui

// pins_wires_test.go — API проводов (/§10.2): список,
// upsert, enable/disable, удаление; сохранение в config.pins.wires;
// встроенный провод нельзя редактировать/удалить, только переключать.

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	tconfig "github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/pins"
)

// captureWires подменяет UpdateConfig и запоминает записанные провода.
func captureWires(t *testing.T) *[]tconfig.WireConfig {
	t.Helper()
	saved := &[]tconfig.WireConfig{}
	old := UpdateConfig
	UpdateConfig = func(fn func(*tconfig.Config) error) error {
		cfg := &tconfig.Config{}
		if err := fn(cfg); err != nil {
			return err
		}
		*saved = append([]tconfig.WireConfig(nil), cfg.Pins.Wires...)
		return nil
	}
	t.Cleanup(func() { UpdateConfig = old })
	return saved
}

// TestPinsWiresImportExport — пакетный импорт (merge/upsert, builtin
// запрещён, валидация до применения) и экспорт.
func TestPinsWiresImportExport(t *testing.T) {
	srv, ts := newTestWebUI(t)
	set := pins.NewWireSet(nil)
	old := PinsWires
	PinsWires = func() *pins.WireSet { return set }
	t.Cleanup(func() { PinsWires = old })
	saved := captureWires(t)

	body := `[` +
		`{"id":"a","enabled":true,"from":"in.agent.event","to":"out.notify.text","payload":{"text":"x"}},` +
		`{"id":"b","enabled":false,"from":"in.agent.event","to":"out.notify.text"}]`
	resp, raw := webReq(t, ts, http.MethodPost, "/api/pins/wires/import", body, srv.token, "", "application/json")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("import: %d %s", resp.StatusCode, raw)
	}
	if len(set.List()) != 2 || len(*saved) != 2 {
		t.Fatalf("после импорта: set=%d saved=%d", len(set.List()), len(*saved))
	}

	resp, raw = webReq(t, ts, http.MethodGet, "/api/pins/wires/export", "", srv.token, "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("export: %d %s", resp.StatusCode, raw)
	}
	var got struct {
		Version int         `json:"version"`
		Count   int         `json:"count"`
		Wires   []pins.Wire `json:"wires"`
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got.Version != 1 || got.Count != 2 || len(got.Wires) != 2 {
		t.Fatalf("export=%+v", got)
	}

	// builtin и невалидный провод отвергаются, частичного импорта нет.
	for _, bad := range []string{
		`[{"id":"c","builtin":true,"enabled":true,"from":"in.agent.event","to":"out.notify.text"}]`,
		`[{"id":"d","enabled":true,"from":"in.agent.event","to":"out.notify.text","max_per_minute":-1}]`,
	} {
		resp, raw = webReq(t, ts, http.MethodPost, "/api/pins/wires/import", bad, srv.token, "", "application/json")
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("bad import: %d %s", resp.StatusCode, raw)
		}
	}
	if len(set.List()) != 2 {
		t.Fatalf("частичный импорт: %d проводов", len(set.List()))
	}
}

func TestPinsWiresAPI(t *testing.T) {
	srv, ts := newTestWebUI(t)
	set := pins.NewWireSet(nil)
	old := PinsWires
	PinsWires = func() *pins.WireSet { return set }
	t.Cleanup(func() { PinsWires = old })
	saved := captureWires(t)

	// Пусто.
	resp, body := webReq(t, ts, http.MethodGet, "/api/pins/wires", "", srv.token, "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list: status=%d body=%s", resp.StatusCode, body)
	}
	var list struct {
		Wires []pins.Wire `json:"wires"`
		Count int         `json:"count"`
	}
	if err := json.Unmarshal(body, &list); err != nil {
		t.Fatal(err)
	}
	if list.Count != 0 || len(list.Wires) != 0 {
		t.Fatalf("initial wires = %+v", list)
	}

	// Upsert → применён и сохранён в конфиг.
	wire := `{"id":"answer-notify","enabled":true,"from":"in.agent.event",` +
		`"match":{"harness":"opencode"},"to":"out.notify.text","target":"telegram",` +
		`"payload":{"text":"{{payload.text}}"}}`
	resp, body = webReq(t, ts, http.MethodPost, "/api/pins/wires", wire, srv.token, "", "application/json")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("upsert: status=%d body=%s", resp.StatusCode, body)
	}
	if err := json.Unmarshal(body, &list); err != nil {
		t.Fatal(err)
	}
	if list.Count != 1 || list.Wires[0].ID != "answer-notify" || !list.Wires[0].Enabled {
		t.Fatalf("after upsert = %+v", list)
	}
	if len(*saved) != 1 || (*saved)[0].ID != "answer-notify" || (*saved)[0].From != "in.agent.event" ||
		(*saved)[0].To != "out.notify.text" || (*saved)[0].Target != "telegram" ||
		(*saved)[0].Enabled == nil || !*(*saved)[0].Enabled {
		t.Fatalf("config wires = %+v", *saved)
	}

	// Enable/disable → сохранено.
	resp, body = webReq(t, ts, http.MethodPost, "/api/pins/wires/answer-notify",
		`{"enabled":false}`, srv.token, "", "application/json")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("toggle: status=%d body=%s", resp.StatusCode, body)
	}
	if list := set.List(); len(list) != 1 || list[0].Enabled {
		t.Fatalf("toggle not applied: %+v", list)
	}
	if len(*saved) != 1 || (*saved)[0].Enabled == nil || *(*saved)[0].Enabled {
		t.Fatalf("toggle not persisted: %+v", *saved)
	}

	// Невалидный провод (from не in.*) — 400.
	resp, body = webReq(t, ts, http.MethodPost, "/api/pins/wires",
		`{"id":"bad","from":"out.notify.text","to":"out.notify.text"}`, srv.token, "", "application/json")
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad wire: status=%d body=%s", resp.StatusCode, body)
	}

	// Удаление → конфиг пуст.
	resp, body = webReq(t, ts, http.MethodDelete, "/api/pins/wires/answer-notify", "", srv.token, "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete: status=%d body=%s", resp.StatusCode, body)
	}
	if len(set.List()) != 0 {
		t.Fatalf("wire not removed: %+v", set.List())
	}
	if len(*saved) != 0 {
		t.Fatalf("config не очищен: %+v", *saved)
	}

	// Неизвестный провод — 404.
	resp, _ = webReq(t, ts, http.MethodPost, "/api/pins/wires/nope", `{"enabled":true}`, srv.token, "", "application/json")
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown wire: status=%d", resp.StatusCode)
	}
}

// TestPinsBuiltinWireReadOnly — встроенный провод задаётся кодом: upsert и
// delete запрещены, toggle разрешён и сохраняется enabled-оверрайдом.
func TestPinsBuiltinWireReadOnly(t *testing.T) {
	srv, ts := newTestWebUI(t)
	set := pins.NewWireSet(nil)
	if err := set.Add(pins.Wire{
		ID: "core", Builtin: true, Enabled: true,
		From: "in.agent.event", To: "out.notify.text",
	}); err != nil {
		t.Fatal(err)
	}
	old := PinsWires
	PinsWires = func() *pins.WireSet { return set }
	t.Cleanup(func() { PinsWires = old })
	saved := captureWires(t)

	// Редактирование встроенного — 400.
	resp, body := webReq(t, ts, http.MethodPost, "/api/pins/wires",
		`{"id":"core","from":"in.agent.event","to":"out.notify.text"}`, srv.token, "", "application/json")
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), "builtin") {
		t.Fatalf("upsert builtin: status=%d body=%s", resp.StatusCode, body)
	}
	// Подделка флага builtin от клиента — 400.
	resp, _ = webReq(t, ts, http.MethodPost, "/api/pins/wires",
		`{"id":"fake","builtin":true,"from":"in.agent.event","to":"out.notify.text"}`, srv.token, "", "application/json")
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("fake builtin: status=%d", resp.StatusCode)
	}
	// Удаление встроенного — 400.
	resp, body = webReq(t, ts, http.MethodDelete, "/api/pins/wires/core", "", srv.token, "", "")
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), "builtin") {
		t.Fatalf("delete builtin: status=%d body=%s", resp.StatusCode, body)
	}
	// Переключение разрешено и сохраняется оверрайдом {id, builtin, enabled}.
	resp, body = webReq(t, ts, http.MethodPost, "/api/pins/wires/core",
		`{"enabled":false}`, srv.token, "", "application/json")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("toggle builtin: status=%d body=%s", resp.StatusCode, body)
	}
	if w, ok := set.Get("core"); !ok || w.Enabled {
		t.Fatalf("toggle: %+v ok=%v", w, ok)
	}
	if len(*saved) != 1 || (*saved)[0].ID != "core" || !(*saved)[0].Builtin ||
		(*saved)[0].Enabled == nil || *(*saved)[0].Enabled {
		t.Fatalf("override не сохранён: %+v", *saved)
	}
}
