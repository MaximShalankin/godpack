package main

// pins_actions_catalog_test.go — типизированный каталог действий и
// типизированные пины out.session.compact/context/last.

import (
	"context"
	"testing"

	"github.com/MaximShalankin/godpack/internal/pins"
)

func TestActionCatalogCoversRegistry(t *testing.T) {
	cat := BuildActionCatalog()
	if len(cat) != len(RegisteredActions()) {
		t.Fatalf("каталог=%d, реестр=%d", len(cat), len(RegisteredActions()))
	}
	if len(cat) < 21 {
		t.Fatalf("каталог слишком мал: %d", len(cat))
	}
	byName := map[string]ActionIODescriptor{}
	for _, a := range cat {
		if a.Name == "" || a.Description == "" || a.Input == nil || a.Output == nil {
			t.Errorf("неполная запись: %+v", a)
			continue
		}
		byName[a.Name] = a
	}
	for _, want := range []string{"compact", "context", "last", "schedule", "instance"} {
		if _, ok := byName[want]; !ok {
			t.Errorf("в каталоге нет %q", want)
		}
	}
	if !hasCap(byName["photo"].Capabilities, "attachments") {
		t.Errorf("photo capabilities: %v", byName["photo"].Capabilities)
	}
	if !hasCap(byName["schedule"].Capabilities, "keyboards") {
		t.Errorf("schedule capabilities: %v", byName["schedule"].Capabilities)
	}
}

func TestTypedActionProviderForcesName(t *testing.T) {
	old := sessionActionFn
	t.Cleanup(func() { sessionActionFn = old })
	var got pins.Call
	sessionActionFn = func(_ context.Context, c pins.Call) (pins.ProviderResult, error) {
		got = c
		return pins.ProviderResult{OK: true}, nil
	}

	_, err := typedActionProvider("compact")(context.Background(), pins.Call{
		Payload: map[string]any{"session": "s", "name": "evil"},
	})
	if err != nil {
		t.Fatal(err)
	}
	p := got.PayloadMap()
	if p["name"] != "compact" || p["session"] != "s" {
		t.Fatalf("payload=%v", p)
	}
}

func TestTypedSessionActionPinsRegistered(t *testing.T) {
	for _, op := range []string{"compact", "context", "last"} {
		id := "out.session." + op
		d, ok := pinsBus.Registry().Lookup(id)
		if !ok || d.Kind != pins.KindOut {
			t.Fatalf("%s: нет дескриптора", id)
		}
		if len(pinsBus.ProviderIDs(id)) == 0 {
			t.Fatalf("%s: нет провайдера", id)
		}
		if d.Schemas.Input == nil || d.Schemas.Output == nil {
			t.Fatalf("%s: нет схем", id)
		}
	}
}

func hasCap(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
