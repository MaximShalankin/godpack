package instances

// instances_test.go — панель экземпляров: live-обновление
// доски через пин in.instance.event, поллинг — только редкий фолбэк.

import (
	"io/fs"
	"strings"
	"testing"

	"github.com/MaximShalankin/godpack/internal/addons"
)

func TestInstancesUsesInstancePin(t *testing.T) {
	m, ok := addons.Get(ID)
	if !ok || len(m.Pins.Uses) != 1 || m.Pins.Uses[0] != "in.instance.event" {
		t.Fatalf("manifest pins.uses=%v", m.Pins.Uses)
	}
	data, err := fs.ReadFile(assets, "assets/panel.js")
	if err != nil {
		t.Fatal(err)
	}
	js := string(data)
	if !strings.Contains(js, "api.on('in.instance.event'") {
		t.Error("panel.js не слушает in.instance.event")
	}
	if strings.Contains(js, "setInterval(refresh, 5000)") {
		t.Error("частый поллинг доски не убран")
	}
}
