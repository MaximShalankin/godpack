package webui

// addons_grants_test.go — гранты аддонов (3c): /api/addons
// отдаёт pins.uses/provides, capabilities и признак дискового аддона;
// в UI есть карточка грантов и подтверждение включения.

import (
	"bytes"
	"encoding/json"
	"net/http"
	"testing"
)

func TestWebUIAddonGrants(t *testing.T) {
	srv, ts := newTestWebUI(t)
	writeDiskAddon(t, "granted", map[string]string{
		"manifest.json": `{"title":"Granted","version":"1",` +
			`"pins":{"uses":["in.sessions.snapshot"],"provides":["out.granted.ping"]},` +
			`"capabilities":["sessions-read"]}`,
	})

	resp, body := webReq(t, ts, http.MethodGet, "/api/addons", "", srv.token, "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("addons: status=%d body=%s", resp.StatusCode, body)
	}
	var list struct {
		Addons []struct {
			ID           string   `json:"id"`
			External     bool     `json:"external"`
			Capabilities []string `json:"capabilities"`
			Pins         struct {
				Uses     []string `json:"uses"`
				Provides []string `json:"provides"`
			} `json:"pins"`
		} `json:"addons"`
	}
	if err := json.Unmarshal(body, &list); err != nil {
		t.Fatal(err)
	}
	var granted, inst *struct {
		ID           string   `json:"id"`
		External     bool     `json:"external"`
		Capabilities []string `json:"capabilities"`
		Pins         struct {
			Uses     []string `json:"uses"`
			Provides []string `json:"provides"`
		} `json:"pins"`
	}
	for i := range list.Addons {
		switch list.Addons[i].ID {
		case "granted":
			granted = &list.Addons[i]
		case "instances":
			inst = &list.Addons[i]
		}
	}
	if granted == nil {
		t.Fatal("дисковый аддон granted не найден")
	}
	if !granted.External || len(granted.Pins.Uses) != 1 ||
		granted.Pins.Uses[0] != "in.sessions.snapshot" ||
		len(granted.Pins.Provides) != 1 || granted.Pins.Provides[0] != "out.granted.ping" ||
		len(granted.Capabilities) != 1 || granted.Capabilities[0] != "sessions-read" {
		t.Fatalf("granted: %+v", granted)
	}
	//: instances — встроенный аддон (не дисковый)
	if inst == nil || inst.External {
		t.Fatalf("instances: %+v", inst)
	}

	// UI: карточка грантов и подтверждение включения дискового аддона.
	resp, app := webReq(t, ts, http.MethodGet, "/app.js", "", srv.token, "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("app.js: status=%d", resp.StatusCode)
	}
	for _, needle := range []string{"function addonGrantText", "a.external", "window.confirm"} {
		if !bytes.Contains(app, []byte(needle)) {
			t.Errorf("app.js: нет %s", needle)
		}
	}
}
