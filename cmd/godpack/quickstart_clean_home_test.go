package main

// quickstart_clean_home_test.go — смок инструмента F2
// (simulator/scripts/quickstart_clean_home.py): self-test без listener'а,
// tmux и сети — быстрый и безопасный для гейта.

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestQuickstartCleanHomeSelfTest(t *testing.T) {
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 не установлен")
	}
	script := filepath.Join("..", "..", "simulator", "scripts", "quickstart_clean_home.py")
	if _, err := os.Stat(script); err != nil {
		// Публичный срез (C7) не включает simulator/ — смок
		// харнесса имеет смысл только в полном репозитории.
		t.Skip("simulator/ отсутствует (публичный срез)")
	}
	out, err := exec.Command(py, "-I", script, "--self-test").CombinedOutput()
	if err != nil {
		t.Fatalf("self-test: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "quickstart_clean_home self-test: ok") {
		t.Fatalf("out=%s", out)
	}
}
