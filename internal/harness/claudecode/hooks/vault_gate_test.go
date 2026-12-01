package hooks

// vault_gate_test.go — контракт вызова vault-core из write-хука.

import (
	"slices"
	"testing"
)

// п.2 (vault-core 0.11.1): reindex из хука всегда с --if-idle —
// индекс у живого serve = штатный пропуск с exit 0, отдельный детект
// живости не нужен. Контракт — exit-код и JSON-поля lock, не текст.
func TestVaultReindexArgsIfIdle(t *testing.T) {
	args := vaultReindexArgs("/root", "10_Notes/n.md")
	for _, want := range []string{"reindex", "--project", "/root", "--changed", "10_Notes/n.md", "--if-idle"} {
		if !slices.Contains(args, want) {
			t.Fatalf("в аргументах нет %q: %v", want, args)
		}
	}
}
