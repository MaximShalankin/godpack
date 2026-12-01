package webui

// port_test.go —: изолированный контур без явного ui.port
// биндится на эфемерный порт и публикует его через discovery-файл;
// клиенты контура читают файл, чужой 8787 не трогают.

import (
	"testing"

	tconfig "github.com/MaximShalankin/godpack/internal/config"
)

func TestBindPortIsolatedEphemeral(t *testing.T) {
	isolateHome(t)
	if got := bindPort(&tconfig.Config{}); got != 0 {
		t.Fatalf("bindPort изоляции = %d, want 0 (эфемерный)", got)
	}
	// Явный ui.port важнее изоляции (приёмочный harness на 8181).
	if got := bindPort(&tconfig.Config{UI: tconfig.UIConfig{Port: 8181}}); got != 8181 {
		t.Fatalf("bindPort с явным ui.port = %d, want 8181", got)
	}
}

func TestBindPortDefault(t *testing.T) {
	isolateHome(t)
	t.Setenv("GODPACK_HOME", "")
	t.Setenv("TGTMUX_HOME", "")
	if got := bindPort(&tconfig.Config{}); got != defaultUIPort {
		t.Fatalf("bindPort без изоляции = %d, want %d", got, defaultUIPort)
	}
}

func TestUIPortIsolatedDiscovery(t *testing.T) {
	isolateHome(t)
	// До bind listener'а порта нет — клиент получает 0 и НЕ идёт на 8787.
	if got := UIPort(&tconfig.Config{}); got != 0 {
		t.Fatalf("UIPort до discovery = %d, want 0", got)
	}
	if err := writeDiscoveredPort(49152); err != nil {
		t.Fatal(err)
	}
	if got := UIPort(&tconfig.Config{}); got != 49152 {
		t.Fatalf("UIPort из discovery = %d, want 49152", got)
	}
	// Битый файл — 0, а не паника/мусор.
	if err := writeDiscoveredPort(0); err != nil {
		t.Fatal(err)
	}
	if got := UIPort(&tconfig.Config{}); got != 0 {
		t.Fatalf("UIPort с битым discovery = %d, want 0", got)
	}
	// Явный ui.port в конфиге важнее discovery-файла.
	if got := UIPort(&tconfig.Config{UI: tconfig.UIConfig{Port: 8181}}); got != 8181 {
		t.Fatalf("UIPort с явным ui.port = %d, want 8181", got)
	}
}

func TestUIPortDefaultUnisolated(t *testing.T) {
	isolateHome(t)
	t.Setenv("GODPACK_HOME", "")
	t.Setenv("TGTMUX_HOME", "")
	if got := UIPort(&tconfig.Config{}); got != defaultUIPort {
		t.Fatalf("UIPort без изоляции = %d, want %d", got, defaultUIPort)
	}
}
