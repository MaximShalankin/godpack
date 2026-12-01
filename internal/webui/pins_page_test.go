package webui

// pins_page_test.go — страница «Пины»: разметка таба и
// вьюхи на месте, JS-хуки страницы встроены в app.js.

import (
	"bytes"
	"net/http"
	"testing"
)

func TestPinsPageAssets(t *testing.T) {
	_, ts := newTestWebUI(t)

	resp, page := webReq(t, ts, http.MethodGet, "/", "", "", "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("index: status=%d", resp.StatusCode)
	}
	for _, needle := range []string{
		`id="tab-pins"`, `id="view-pins"`, `id="pins-catalog"`, `id="wires-list"`, `id="wire-editor"`,
		`id="wire-form"`, `id="wire-match-rows"`, `id="wire-payload-rows"`,
		`id="wire-export"`, `id="wire-import"`, `id="wire-import-file"`,
	} {
		if !bytes.Contains(page, []byte(needle)) {
			t.Errorf("index.html: нет %s", needle)
		}
	}

	resp, app := webReq(t, ts, http.MethodGet, "/app.js", "", "", "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("app.js: status=%d", resp.StatusCode)
	}
	for _, needle := range []string{
		"function loadPinsPage", "function loadPinsWires", "function saveWire",
		"function readWireForm", "function fillWireForm", "function exportPinsWires",
		"function importPinsWires", "WIRE_MATCH_OPS",
		"function startPinsStream", "addonPinStream(pin",
		// api.state отдаёт payload, а не конверт шины (Ф3, city/маскот).
		"const payloadOf = (ev) =>",
		// api.sessions() — алиас пина снапшота.
		"addonPinState('in.sessions.snapshot')",
	} {
		if !bytes.Contains(app, []byte(needle)) {
			t.Errorf("app.js: нет %s", needle)
		}
	}
}
