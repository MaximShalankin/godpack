package webui

import (
	"os/exec"
	"strings"
	"testing"
)

// TestExternalPythonClient — приёмка Ф0: публичный HTTP+SSE контракт
// работает из другого языка (stdlib Python), без Go-обвязки.
func TestExternalPythonClient(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 недоступен")
	}
	srv, ts, _ := newPinsTestServer(t)
	cmd := exec.Command("python3", "../../scripts/pins_client.py",
		"--base", ts.URL, "--token", srv.token)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("python client: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "OK") {
		t.Fatalf("output=%s", out)
	}
}
