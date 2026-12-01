package main

// pins_instances_test.go — Ф2 срез 15: заявка на инстанс идёт через
// out.instance.request[instances]; сервис реестра получает полный Request.

import (
	"errors"
	"testing"

	"github.com/MaximShalankin/godpack/internal/instances"
	"github.com/MaximShalankin/godpack/internal/pins"
)

func activateInstancesTestBus(t *testing.T) {
	t.Helper()
	reg := pins.NewRegistry()
	registerCorePins(reg)
	bus := pins.NewBus(reg, pins.DenyDangerous{}, nil)
	if err := bus.RegisterProvider("out.instance.request", "instances", instanceRequestProvider); err != nil {
		t.Fatalf("provider instance.request: %v", err)
	}
	oldBus, oldActive := pinsBus, pinsBusActive
	pinsBus, pinsBusActive = bus, true
	t.Cleanup(func() { pinsBus, pinsBusActive = oldBus, oldActive })
}

func TestInstanceRequestRoutesThroughPin(t *testing.T) {
	activateInstancesTestBus(t)

	var got instances.Request
	old := instanceRequest
	instanceRequest = func(req instances.Request) (string, error) {
		got = req
		return "i007", nil
	}
	t.Cleanup(func() { instanceRequest = old })

	id, err := requestInstance(instances.Request{
		Project: "proj", Actor: "web", Reason: "task", Ref: "HEAD",
		RequestID: "r1", ParentSession: "mother", ParentPath: "/p/mother",
		CrossSession: "on",
		Zones: instances.Zones{
			Write: []string{"cmd/"}, Read: []string{"docs/"},
			Full: true, CrossSession: "on",
		},
	})
	if err != nil {
		t.Fatalf("requestInstance: %v", err)
	}
	if id != "i007" {
		t.Fatalf("id = %q", id)
	}
	if got.Project != "proj" || got.Actor != "web" || got.Reason != "task" ||
		got.Ref != "HEAD" || got.RequestID != "r1" ||
		got.ParentSession != "mother" || got.ParentPath != "/p/mother" ||
		got.CrossSession != "on" {
		t.Fatalf("provider got %+v", got)
	}
	if len(got.Zones.Write) != 1 || got.Zones.Write[0] != "cmd/" ||
		len(got.Zones.Read) != 1 || got.Zones.Read[0] != "docs/" ||
		!got.Zones.Full || got.Zones.CrossSession != "on" {
		t.Fatalf("zones = %+v", got.Zones)
	}
}

func TestInstanceRequestProviderError(t *testing.T) {
	activateInstancesTestBus(t)

	old := instanceRequest
	instanceRequest = func(instances.Request) (string, error) {
		return "", errors.New("registry locked")
	}
	t.Cleanup(func() { instanceRequest = old })

	if _, err := requestInstance(instances.Request{Project: "proj"}); err == nil {
		t.Fatal("ожидалась ошибка провайдера")
	}
}

func TestInstanceRequestRequiresProject(t *testing.T) {
	activateInstancesTestBus(t)

	called := false
	old := instanceRequest
	instanceRequest = func(instances.Request) (string, error) { called = true; return "i1", nil }
	t.Cleanup(func() { instanceRequest = old })

	if _, err := pinsBus.Call(t.Context(), pins.Call{
		Pin: "out.instance.request", Target: "instances",
		Caller:  pins.Principal{Kind: pins.PrincipalOwner, ID: "core"},
		Payload: map[string]any{"actor": "web"},
	}); err == nil {
		t.Fatal("ожидалась ошибка схемы")
	}
	if called {
		t.Fatal("провайдер не должен вызываться без project")
	}
}
