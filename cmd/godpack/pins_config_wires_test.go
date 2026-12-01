package main

// pins_config_wires_test.go — хранение проводов в config.pins.wires
//: пользовательские добавляются целиком, встроенные —
// только enabled-оверрайд, битые/устаревшие записи пропускаются.

import (
	"testing"

	"github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/pins"
)

func TestApplyConfigWires(t *testing.T) {
	set := pins.NewWireSet(nil)
	if err := set.Add(pins.Wire{
		ID: "core", Builtin: true, Enabled: true,
		From: "in.agent.event", To: "out.notify.text",
	}); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{Pins: config.PinsConfig{Wires: []config.WireConfig{
		// Встроенный — только enabled-оверрайд, определение не трогаем.
		{ID: "core", Builtin: true, Enabled: boolPtr(false), Title: "из конфига"},
		// Пользовательский — целиком.
		{ID: "user", Title: "u", From: "in.agent.event", To: "out.notify.text",
			Target: "telegram", Match: map[string]any{"harness": "opencode"},
			Enabled: boolPtr(true)},
		// Enabled=nil → провод включён.
		{ID: "on", From: "in.agent.event", To: "out.notify.text"},
		{ID: "off", From: "in.agent.event", To: "out.notify.text", Enabled: boolPtr(false)},
		// Битый from — пропуск.
		{ID: "bad", From: "out.notify.text", To: "out.notify.text"},
		// Устаревший builtin (нет в коде) — пропуск.
		{ID: "ghost", Builtin: true, Enabled: boolPtr(true)},
	}}}
	applyConfigWires(set, cfg)

	if w, ok := set.Get("core"); !ok || w.Enabled || !w.Builtin || w.Title != "" {
		t.Fatalf("core: %+v ok=%v", w, ok)
	}
	if w, ok := set.Get("user"); !ok || !w.Enabled || w.Title != "u" ||
		w.Target != "telegram" || w.Match["harness"] != "opencode" {
		t.Fatalf("user: %+v ok=%v", w, ok)
	}
	if w, ok := set.Get("on"); !ok || !w.Enabled {
		t.Fatalf("on: %+v ok=%v", w, ok)
	}
	if w, ok := set.Get("off"); !ok || w.Enabled {
		t.Fatalf("off: %+v ok=%v", w, ok)
	}
	if _, ok := set.Get("bad"); ok {
		t.Fatal("битый провод не должен применяться")
	}
	if _, ok := set.Get("ghost"); ok {
		t.Fatal("устаревший builtin не должен создаваться")
	}

	// nil cfg — без паники (CLI/тесты без конфига).
	applyConfigWires(set, nil)
}
