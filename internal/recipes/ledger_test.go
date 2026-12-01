package recipes

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func ledgerLine(t *testing.T, f Finding) string {
	t.Helper()
	b, err := json.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func goodFinding(where, title string) Finding {
	return Finding{
		Hash: FindingHash(where, title), Title: title, Where: where,
		Severity: SeverityWarn, Status: FindingNew,
		FirstSeen: "2026-11-16", LastSeen: "2026-11-16",
	}
}

func TestValidateLedgerGood(t *testing.T) {
	data := ledgerLine(t, goodFinding("docs/pins.md", "дрейф каталога")) + "\n" +
		ledgerLine(t, goodFinding("tickets/ticket-003.md", "тикет противоречит докам")) + "\n" +
		ledgerLine(t, Finding{
			Hash: FindingHash("x", "y"), Title: "y", Where: "x",
			Severity: SeverityInfo, Status: FindingDismissed, DismissReason: "не баг",
			FirstSeen: "2026-11-01", LastSeen: "2026-11-02",
		})
	if errs := ValidateLedger([]byte(data)); len(errs) != 0 {
		t.Fatalf("валидный ledger с ошибками: %v", errs)
	}
}

func TestValidateLedgerErrors(t *testing.T) {
	var lines []string
	wrongHash := goodFinding("a", "b")
	wrongHash.Hash = "deadbeef"
	lines = append(lines, ledgerLine(t, wrongHash)) // короткий + не соответствующий hash
	dup := ledgerLine(t, goodFinding("a", "b"))
	lines = append(lines, dup, dup) // настоящий дубль
	lines = append(lines,
		`{"hash":"`+FindingHash("s", "t")+`","title":"t","where":"s","severity":"fatal","status":"new"}`,
		`{"hash":"`+FindingHash("d", "e")+`","title":"e","where":"d","severity":"warn","status":"dismissed"}`,
		`{"hash":"`+FindingHash("f", "g")+`","title":"g","where":"f","severity":"warn","status":"странно"}`,
		`not json`)
	joined := strings.Join(ValidateLedger([]byte(strings.Join(lines, "\n"))), "\n")
	for _, want := range []string{
		"hash должен быть sha256",
		"hash не соответствует",
		"дубль hash",
		`severity "fatal"`,
		"dismissed требует dismiss_reason",
		`status "странно"`,
		"не JSON",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("ожидалась ошибка %q; got:\n%s", want, joined)
		}
	}
}

func TestCheckLedgerFile(t *testing.T) {
	dir := t.TempDir()
	// отсутствие файла — зелёный (первый прогон)
	if errs := CheckLedgerFile(filepath.Join(dir, "nope.jsonl")); len(errs) != 0 {
		t.Fatalf("пустой ledger: %v", errs)
	}
	p := filepath.Join(dir, "ledger.jsonl")
	if err := os.WriteFile(p, []byte(ledgerLine(t, goodFinding("w", "t"))+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if errs := CheckLedgerFile(p); len(errs) != 0 {
		t.Fatalf("хороший файл: %v", errs)
	}
	if err := os.WriteFile(p, []byte("{oops"), 0o600); err != nil {
		t.Fatal(err)
	}
	if errs := CheckLedgerFile(p); len(errs) == 0 {
		t.Fatal("битый файл должен давать ошибки")
	}
}
