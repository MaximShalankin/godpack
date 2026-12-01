package addons

import (
	"net/http"
	"testing"

	tconfig "github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/pins"
)

func TestRegistryAndEnabled(t *testing.T) {
	Register(Manifest{ID: "TestAddon", Title: "t"})
	if !Known("testaddon") { // регистрация нижерегистровая
		t.Fatal("not known")
	}
	cfg := &tconfig.Config{}
	// ключа нет — дефолт
	if !Enabled(cfg, "testaddon", true) {
		t.Fatal("absent key must fall back to default true")
	}
	if Enabled(cfg, "testaddon", false) {
		t.Fatal("absent key must fall back to default false")
	}
	// выключили
	if err := SetEnabled(cfg, "testaddon", false); err != nil {
		t.Fatal(err)
	}
	if Enabled(cfg, "testaddon", true) {
		t.Fatal("explicitly disabled")
	}
	// включили обратно
	if err := SetEnabled(cfg, "testaddon", true); err != nil {
		t.Fatal(err)
	}
	if !Enabled(cfg, "testaddon", false) {
		t.Fatal("explicitly enabled")
	}
	// неизвестный аддон — ошибка, конфиг не тронут
	if err := SetEnabled(cfg, "nope", true); err == nil {
		t.Fatal("unknown addon must error")
	}
	if _, ok := cfg.Addons["nope"]; ok {
		t.Fatal("unknown addon must not be written")
	}
}

// : манифест v2 — pins.uses/provides, capabilities, settings.
func TestRegisterPinsManifestV2(t *testing.T) {
	mustPanic := func(name string, m Manifest) {
		t.Helper()
		defer func() {
			if recover() == nil {
				t.Fatalf("%s must panic", name)
			}
		}()
		Register(m)
	}
	mustPanic("bad uses id", Manifest{ID: "v2-bad-uses", Pins: PinsDecl{Uses: []string{"agent.event"}}})
	mustPanic("in provides", Manifest{ID: "v2-in-provides", Pins: PinsDecl{Provides: []string{"in.agent.event"}}})
	mustPanic("dup uses", Manifest{ID: "v2-dup-uses",
		Pins: PinsDecl{Uses: []string{"in.agent.event", "in.agent.event"}}})
	mustPanic("bad capability", Manifest{ID: "v2-bad-cap", Capabilities: []string{"Bad Cap"}})
	mustPanic("dup capability", Manifest{ID: "v2-dup-cap", Capabilities: []string{"panels", "panels"}})
	mustPanic("bad settings type", Manifest{ID: "v2-bad-settings", Settings: &pins.Schema{Type: "array"}})
	//: provides — только собственный домен аддона.
	mustPanic("foreign domain provides", Manifest{ID: "v2-foreign",
		Pins: PinsDecl{Provides: []string{"out.demo.thing"}}})
	mustPanic("reserved domain provides", Manifest{ID: "sessions",
		Pins: PinsDecl{Provides: []string{"out.sessions.thing"}}})
	mustPanic("worker without capability", Manifest{ID: "v2-noworker",
		Capabilities: []string{"panels"}, Worker: &WorkerDecl{Binary: "worker/bin"}})
	mustPanic("worker without binary", Manifest{ID: "v2-nobin",
		Capabilities: []string{"worker"}, Worker: &WorkerDecl{}})

	Register(Manifest{
		ID:           "v2-ok",
		Title:        "v2",
		Pins:         PinsDecl{Uses: []string{"in.agent.event"}, Provides: []string{"out.v2-ok.thing", "in.v2-ok.snap"}},
		Capabilities: []string{"panels", "http", "worker"},
		Worker:       &WorkerDecl{Binary: "worker/v2", Args: []string{"-v"}},
		Settings: &pins.Schema{Type: "object", Properties: map[string]*pins.Schema{
			"enabled": {Type: "boolean"},
		}},
	})
	var found bool
	for _, m := range List() {
		if m.ID == "v2-ok" {
			found = true
			if len(m.Pins.Uses) != 1 || len(m.Pins.Provides) != 2 ||
				len(m.Capabilities) != 3 || m.Settings == nil || m.Settings.Type != "object" ||
				m.Worker == nil || m.Worker.Binary != "worker/v2" || len(m.Worker.Args) != 1 {
				t.Fatalf("manifest v2 lost fields: %+v", m)
			}
		}
	}
	if !found {
		t.Fatal("v2-ok not registered")
	}
}

// : переключатель не должен стирать значения настроек.
func TestSetEnabledKeepsSettings(t *testing.T) {
	Register(Manifest{ID: "settings-keep", Title: "s"})
	cfg := &tconfig.Config{Addons: map[string]tconfig.AddonConfig{
		"settings-keep": {Settings: map[string]any{"greeting": "hi"}},
	}}
	if err := SetEnabled(cfg, "settings-keep", true); err != nil {
		t.Fatal(err)
	}
	a := cfg.Addons["settings-keep"]
	if a.Settings["greeting"] != "hi" {
		t.Fatalf("settings lost: %+v", a)
	}
	if a.Enabled == nil || !*a.Enabled {
		t.Fatalf("enabled not written: %+v", a)
	}
}

func TestRegisterDuplicatePanics(t *testing.T) {
	Register(Manifest{ID: "dup"})
	defer func() {
		if recover() == nil {
			t.Fatal("duplicate registration must panic")
		}
	}()
	Register(Manifest{ID: "DUP"})
}

// Порция 4.1: панели в манифесте — валидация слота и entry.
func TestRegisterPanelsValidation(t *testing.T) {
	mustPanic := func(name string, m Manifest) {
		t.Helper()
		defer func() {
			if recover() == nil {
				t.Fatalf("%s must panic", name)
			}
		}()
		Register(m)
	}
	mustPanic("unknown slot", Manifest{ID: "bad-slot", Panels: []Panel{{Slot: "header", Entry: "p.js"}}})
	mustPanic("empty entry", Manifest{ID: "empty-entry", Panels: []Panel{{Slot: "overview"}}})
	mustPanic("traversal entry", Manifest{ID: "trav-entry", Panels: []Panel{{Slot: "overview", Entry: "../x.js"}}})
	mustPanic("absolute entry", Manifest{ID: "abs-entry", Panels: []Panel{{Slot: "overview", Entry: "/x.js"}}})

	Register(Manifest{ID: "with-panels", Panels: []Panel{
		{Slot: "overview", Title: "A", Entry: "panel.js"},
		{Slot: "page", Title: "B", Entry: "page.js"},
	}})
	var found *Manifest
	for _, m := range List() {
		if m.ID == "with-panels" {
			cp := m
			found = &cp
		}
	}
	if found == nil || len(found.Panels) != 2 || found.Panels[0].Slot != "overview" {
		t.Fatalf("panels not kept: %+v", found)
	}
}

// Порция 4.1: реестр HTTP-обработчиков статики аддонов.
func TestHandlerRegistry(t *testing.T) {
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})
	if _, ok := Handler("no-such-addon"); ok {
		t.Fatal("unexpected handler")
	}
	RegisterHandler("haddon", h)
	if _, ok := Handler("HADDON"); !ok { // нижерегистровый lookup
		t.Fatal("handler not found")
	}
	defer func() {
		if recover() == nil {
			t.Fatal("duplicate handler must panic")
		}
	}()
	RegisterHandler("Haddon", h)
}

// IsExternal — дисковые аддоны отличаются от встроенных (advisory-гранты, §6).
func TestIsExternal(t *testing.T) {
	Register(Manifest{ID: "builtinprobe", Title: "b"})
	if IsExternal("builtinprobe") {
		t.Fatal("встроенный аддон не должен считаться дисковым")
	}
	SyncExternal([]Manifest{{ID: "diskprobe", Title: "d"}})
	if !IsExternal("diskprobe") {
		t.Fatal("дисковый аддон не распознан")
	}
	if IsExternal("nope") {
		t.Fatal("неизвестный аддон не должен быть дисковым")
	}
}
