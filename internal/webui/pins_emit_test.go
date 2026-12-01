package webui

import (
	"testing"

	"github.com/MaximShalankin/godpack/internal/pins"
)

func TestEmitWebPin(t *testing.T) {
	reg := pins.NewRegistry()
	reg.Register(pins.Descriptor{
		ID: "in.web.action", Kind: pins.KindIn, Mode: pins.ModeEvent, Title: "web",
		Schemas: pins.Schemas{Payload: &pins.Schema{
			Type: "object", Required: []string{"action"},
			Properties: map[string]*pins.Schema{"action": {Type: "string"}},
		}},
	})
	bus := pins.NewBus(reg, nil, nil)
	old := PinsBus
	PinsBus = func() *pins.Bus { return bus }
	defer func() { PinsBus = old }()

	sub, err := bus.Subscribe("in.web.action", 4)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	emitWebPin("stop", "demo", map[string]any{"extra": 1})
	events, dropped := sub.Poll()
	if len(events) != 1 || dropped != 0 {
		t.Fatalf("events=%d dropped=%d", len(events), dropped)
	}
	if got := events[0].PayloadMap()["action"]; got != "stop" {
		t.Fatalf("action=%v", got)
	}
	if got := events[0].PayloadMap()["extra"]; got != float64(1) && got != 1 {
		t.Fatalf("extra=%v", got)
	}
}
