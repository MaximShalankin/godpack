package vault

import (
	"os"
	"path/filepath"
	"testing"
)

// CoreBin принимает имя vault-agents: публичная поставка ставит такой шим.
func TestCoreBinVaultAgentsName(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	shim := filepath.Join(dir, "bin", "vault-agents")
	if err := os.WriteFile(shim, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", dir)
	// изолируем PATH: на машине разработчика может стоять настоящий vault-core
	t.Setenv("PATH", "/usr/bin:/bin")
	if got := CoreBin(); got != shim {
		t.Fatalf("CoreBin=%q, хочу %q", got, shim)
	}
}
