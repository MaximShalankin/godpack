package main

// pins_bridge_script_test.go — внешний мост pins→webhook:
// self-test скрипта (stdlib Python), без сети и без listener'а.

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestPinsBridgeScriptSelfTest(t *testing.T) {
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 не установлен")
	}
	script := filepath.Join("..", "..", "scripts", "pins_bridge.py")
	out, err := exec.Command(py, "-I", script, "--self-test").CombinedOutput()
	if err != nil {
		t.Fatalf("self-test: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "self-test: ok") {
		t.Fatalf("out=%s", out)
	}
}
