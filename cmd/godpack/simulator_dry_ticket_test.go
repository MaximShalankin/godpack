package main

// simulator_dry_ticket_test.go — смок инструмента dry-run
// «В работу» (simulator/scripts/dry_ticket_start.py): self-test без
// listener'а/tmux, быстрый и безопасный для гейта.

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestDryTicketStartSelfTest(t *testing.T) {
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 не установлен")
	}
	script := filepath.Join("..", "..", "simulator", "scripts", "dry_ticket_start.py")
	if _, err := os.Stat(script); err != nil {
		// Публичный срез (C7) не включает simulator/ — смок
		// харнесса имеет смысл только в полном репозитории.
		t.Skip("simulator/ отсутствует (публичный срез)")
	}
	out, err := exec.Command(py, "-I", script, "--self-test").CombinedOutput()
	if err != nil {
		t.Fatalf("self-test: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "dry_ticket_start self-test: ok") {
		t.Fatalf("out=%s", out)
	}
}
