package webui

// addon_settings_test.go — настройки аддонов: схема из
// манифеста v2, значения в config.addons.<id>.settings, валидация
// схемой при сохранении.

import (
	"encoding/json"
	"net/http"
	"testing"

	tconfig "github.com/MaximShalankin/godpack/internal/config"
)

func TestWebUIAddonSettings(t *testing.T) {
	srv, ts := newTestWebUI(t)
	writeDiskAddon(t, "cfgaddon", map[string]string{
		"manifest.json": `{"title":"Cfg","settings":{"type":"object","properties":{` +
			`"greeting":{"type":"string"},"count":{"type":"number"}}}}`,
	})

	// GET: схема есть, значений ещё нет.
	resp, body := webReq(t, ts, http.MethodGet, "/api/addons/cfgaddon/settings", "", srv.token, "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get settings: status=%d body=%s", resp.StatusCode, body)
	}
	var got struct {
		ID     string         `json:"id"`
		Schema map[string]any `json:"schema"`
		Values map[string]any `json:"values"`
	}
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	if got.ID != "cfgaddon" || got.Schema["type"] != "object" || len(got.Values) != 0 {
		t.Fatalf("settings = %+v", got)
	}

	// POST с неверным типом — 400, конфиг не тронут.
	resp, body = webReq(t, ts, http.MethodPost, "/api/addons/cfgaddon/settings",
		`{"values":{"greeting":5}}`, srv.token, "", "application/json")
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid settings: status=%d body=%s", resp.StatusCode, body)
	}

	// POST валидный — 200 и сохранение в конфиг.
	resp, body = webReq(t, ts, http.MethodPost, "/api/addons/cfgaddon/settings",
		`{"values":{"greeting":"привет","count":2}}`, srv.token, "", "application/json")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("save settings: status=%d body=%s", resp.StatusCode, body)
	}
	cfg, err := tconfig.Load()
	if err != nil {
		t.Fatal(err)
	}
	a, ok := cfg.Addons["cfgaddon"]
	if !ok || a.Settings["greeting"] != "привет" {
		t.Fatalf("config addon settings = %+v", a.Settings)
	}

	// Повторный GET отдаёт сохранённые значения.
	_, body = webReq(t, ts, http.MethodGet, "/api/addons/cfgaddon/settings", "", srv.token, "", "")
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	if got.Values["greeting"] != "привет" {
		t.Fatalf("values after save = %+v", got.Values)
	}

	// Аддон без схемы — 400 и внятный код.
	writeDiskAddon(t, "noschema", map[string]string{"manifest.json": `{"title":"No"}`})
	resp, body = webReq(t, ts, http.MethodPost, "/api/addons/noschema/settings",
		`{"values":{}}`, srv.token, "", "application/json")
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("no schema: status=%d body=%s", resp.StatusCode, body)
	}
}
