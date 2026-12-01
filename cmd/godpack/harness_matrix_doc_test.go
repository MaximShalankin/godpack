package main

// harness_matrix_doc_test.go — док-гейт: enforcement-матрица
// в docs/harness.md — единственный источник правды «какая политика где
// применяется»; тикеты не должны обещать enforcement, которого нет.
// Тест страхует матрицу от тихого удаления/переименования ключевых
// ячеек и границ.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHarnessMatrixDocGate(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "docs", "harness.md"))
	if err != nil {
		t.Fatalf("docs/harness.md: %v", err)
	}
	doc := string(data)

	must := []string{
		// Секция и её роль.
		"Enforcement-матрица",
		// Строки политик.
		"Tool policy",
		"Бюджеты токенов",
		"Inbox-гейт",
		"Vault-гейт",
		"Instance-zone",
		// Честное «не покрыто» для OpenCode.
		"opencode",
		"не покрыто",
		// Границы enforcement.
		"Без топика",
		"resolve=miss",
		"policyProjectForCwd",
	}
	for _, m := range must {
		if !strings.Contains(doc, m) {
			t.Errorf("docs/harness.md: матрица потеряла маркер %q — "+
				"восстанови секцию или обнови док-гейт осознанно", m)
		}
	}
}
