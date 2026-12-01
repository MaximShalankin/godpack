package webui

// Тесты дисковых аддонов (порция 5.1): .godpack-addons/<id>/ с
// manifest.json + статикой. Подхват без рестарта, sandbox отдачи,
// общий enabled-гейт, удаление каталога = исчезновение аддона.

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MaximShalankin/godpack/internal/paths"
)

func writeDiskAddon(t *testing.T, id string, files map[string]string) {
	t.Helper()
	dir := filepath.Join(paths.AddonsD(), id)
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
}

type webAddonsList struct {
	Addons []struct {
		ID      string `json:"id"`
		Title   string `json:"title"`
		Enabled bool   `json:"enabled"`
		Panels  []struct {
			Slot  string `json:"slot"`
			Entry string `json:"entry"`
		} `json:"panels"`
	} `json:"addons"`
}

func TestWebUIDiskAddons(t *testing.T) {
	srv, ts := newTestWebUI(t)

	// hello — валидный; broken — битый манифест; instances-каталог пытается
	// перекрыть встроенный аддон (должен быть отброшен).
	writeDiskAddon(t, "hello", map[string]string{
		"manifest.json": `{"title":"Hello","panels":[{"slot":"overview","title":"Hello","entry":"panel.js"}]}`,
		"panel.js":      "export function mount(el){ el.textContent = 'hi'; }",
		"evil.exe":      "nope",
	})
	writeDiskAddon(t, "broken", map[string]string{"manifest.json": "{invalid"})
	writeDiskAddon(t, "instances", map[string]string{"manifest.json": `{"title":"fake instances"}`})

	// /api/addons: hello есть и включён по умолчанию; broken нет;
	// instances — встроенный (не перекрыт диском).
	resp, body := webReq(t, ts, http.MethodGet, "/api/addons", "", srv.token, "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("addons: status=%d", resp.StatusCode)
	}
	var list webAddonsList
	if err := json.Unmarshal(body, &list); err != nil {
		t.Fatal(err)
	}
	var hello, instancesAddon, broken *struct {
		ID      string `json:"id"`
		Title   string `json:"title"`
		Enabled bool   `json:"enabled"`
		Panels  []struct {
			Slot  string `json:"slot"`
			Entry string `json:"entry"`
		} `json:"panels"`
	}
	for i := range list.Addons {
		switch list.Addons[i].ID {
		case "hello":
			hello = &list.Addons[i]
		case "instances":
			instancesAddon = &list.Addons[i]
		case "broken":
			broken = &list.Addons[i]
		}
	}
	if hello == nil || !hello.Enabled || len(hello.Panels) != 1 || hello.Panels[0].Slot != "overview" {
		t.Fatalf("hello addon: %+v", hello)
	}
	if broken != nil {
		t.Fatalf("broken manifest must be skipped: %+v", broken)
	}
	if instancesAddon == nil || instancesAddon.Title == "fake instances" {
		t.Fatalf("builtin instances must not be overridden: %+v", instancesAddon)
	}

	// статика отдаётся с диска
	resp, _ = webReq(t, ts, http.MethodGet, "/addons/hello/panel.js", "", srv.token, "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("panel.js: status=%d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "javascript") {
		t.Fatalf("panel.js content-type=%q", ct)
	}

	// расширение вне whitelist → 404
	resp, _ = webReq(t, ts, http.MethodGet, "/addons/hello/evil.exe", "", srv.token, "", "")
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("evil.exe: status=%d, want 404", resp.StatusCode)
	}

	// symlink наружу каталога → 404
	outside := filepath.Join(paths.Home(), "secret.txt")
	if err := os.WriteFile(outside, []byte("secret"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(paths.AddonsD(), "hello", "link.json")); err != nil {
		t.Fatal(err)
	}
	resp, _ = webReq(t, ts, http.MethodGet, "/addons/hello/link.json", "", srv.token, "", "")
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("symlink escape: status=%d, want 404", resp.StatusCode)
	}

	// toggle off → 404, ядро живо; on → 200
	resp, _ = webReq(t, ts, http.MethodPost, "/api/addons/hello", `{"enabled":false}`, srv.token, "", "application/json")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("toggle off: status=%d", resp.StatusCode)
	}
	resp, _ = webReq(t, ts, http.MethodGet, "/addons/hello/panel.js", "", srv.token, "", "")
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("disabled disk addon: status=%d, want 404", resp.StatusCode)
	}
	resp, _ = webReq(t, ts, http.MethodPost, "/api/addons/hello", `{"enabled":true}`, srv.token, "", "application/json")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("toggle on: status=%d", resp.StatusCode)
	}
	resp, _ = webReq(t, ts, http.MethodGet, "/addons/hello/panel.js", "", srv.token, "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("re-enabled disk addon: status=%d", resp.StatusCode)
	}

	// удаление каталога → аддон исчезает без рестарта
	if err := os.RemoveAll(filepath.Join(paths.AddonsD(), "hello")); err != nil {
		t.Fatal(err)
	}
	resp, body = webReq(t, ts, http.MethodGet, "/api/addons", "", srv.token, "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("addons rescan: status=%d", resp.StatusCode)
	}
	if err := json.Unmarshal(body, &list); err != nil {
		t.Fatal(err)
	}
	for _, a := range list.Addons {
		if a.ID == "hello" {
			t.Fatal("hello must disappear after dir removal")
		}
	}
	resp, _ = webReq(t, ts, http.MethodGet, "/addons/hello/panel.js", "", srv.token, "", "")
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("removed addon asset: status=%d, want 404", resp.StatusCode)
	}
}

// Пример из docs/addons/hello не дрейфует: манифест валиден и
// подхватывается сканом как есть (скопированный в addons root).
func TestDiskAddonHelloExample(t *testing.T) {
	srv, ts := newTestWebUI(t)
	_ = srv

	data, err := os.ReadFile("../../docs/addons/hello/manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	panel, err := os.ReadFile("../../docs/addons/hello/panel.js")
	if err != nil {
		t.Fatal(err)
	}
	writeDiskAddon(t, "hello", map[string]string{
		"manifest.json": string(data),
		"panel.js":      string(panel),
	})

	resp, body := webReq(t, ts, http.MethodGet, "/api/addons", "", srv.token, "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("addons: status=%d", resp.StatusCode)
	}
	var list webAddonsList
	if err := json.Unmarshal(body, &list); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, a := range list.Addons {
		if a.ID == "hello" && a.Enabled && len(a.Panels) == 1 && a.Panels[0].Slot == "overview" {
			found = true
		}
	}
	if !found {
		t.Fatalf("hello example not picked up: %+v", list.Addons)
	}
	resp, _ = webReq(t, ts, http.MethodGet, "/addons/hello/panel.js", "", srv.token, "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("hello panel.js: status=%d", resp.StatusCode)
	}
}
