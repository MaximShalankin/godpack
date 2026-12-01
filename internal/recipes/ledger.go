// ledger.go — контракт ledger'а находок (рецепт bookworm):
// append-only JSONL-память между прогонами. Агент читает/дописывает по
// протоколу стадии ledger; корректность проверяет детерминированный гейт
// `godpack run check-ledger` (паттерн vault-core spec|check: движок не
// хранит состояние рецепта — файл в проекте, валидатор — exit-код).
//
// Запись: {"hash","title","severity","where","status","first_seen",
// "last_seen","dismiss_reason"?} — hash = sha256(where + title),
// статусы new|accepted|dismissed|fixed. Повторная находка — только
// last_seen (дедуп), повышение accepted — решением владельца.
package recipes

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

// Статусы находки.
const (
	FindingNew       = "new"
	FindingAccepted  = "accepted"
	FindingDismissed = "dismissed"
	FindingFixed     = "fixed"
)

// Серьёзность.
const (
	SeverityInfo  = "info"
	SeverityWarn  = "warn"
	SeverityError = "error"
)

// Finding — одна запись ledger.jsonl.
type Finding struct {
	Hash          string `json:"hash"`
	Title         string `json:"title"`
	Severity      string `json:"severity"`
	Where         string `json:"where"`
	Status        string `json:"status"`
	FirstSeen     string `json:"first_seen"`
	LastSeen      string `json:"last_seen"`
	DismissReason string `json:"dismiss_reason,omitempty"`
	// Ticket — путь к тикету после promote (bookworm; опционально,
	// learn_to_ignore 2026-11-23: трейсабилити принятой находки).
	Ticket string `json:"ticket,omitempty"`
	// FixedAt — дата подтверждения исправления (опционально).
	FixedAt string `json:"fixed_at,omitempty"`
}

// FindingHash — канонический hash находки: sha256(where + "\n" + title).
func FindingHash(where, title string) string {
	sum := sha256.Sum256([]byte(where + "\n" + title))
	return hex.EncodeToString(sum[:])
}

// ValidateLedger проверяет поток записей: обязательные поля, enum'ы,
// формат hash, отсутствие дублей. Возвращает ошибки (пусто = зелёный).
func ValidateLedger(data []byte) []string {
	var errs []string
	seen := map[string]int{}
	for i, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		ln := i + 1
		var f Finding
		if err := json.Unmarshal([]byte(line), &f); err != nil {
			errs = append(errs, fmt.Sprintf("строка %d: не JSON: %v", ln, err))
			continue
		}
		if f.Hash == "" || f.Title == "" || f.Where == "" {
			errs = append(errs, fmt.Sprintf("строка %d: нужны hash, title, where", ln))
			continue
		}
		if len(f.Hash) != 64 {
			errs = append(errs, fmt.Sprintf("строка %d: hash должен быть sha256-hex (64 символа)", ln))
		}
		if want := FindingHash(f.Where, f.Title); f.Hash != want {
			errs = append(errs, fmt.Sprintf("строка %d: hash не соответствует where+title", ln))
		}
		switch f.Severity {
		case SeverityInfo, SeverityWarn, SeverityError:
		default:
			errs = append(errs, fmt.Sprintf("строка %d: severity %q (info|warn|error)", ln, f.Severity))
		}
		switch f.Status {
		case FindingNew, FindingAccepted, FindingDismissed, FindingFixed:
		default:
			errs = append(errs, fmt.Sprintf("строка %d: status %q (new|accepted|dismissed|fixed)", ln, f.Status))
		}
		if f.Status == FindingDismissed && f.DismissReason == "" {
			errs = append(errs, fmt.Sprintf("строка %d: dismissed требует dismiss_reason", ln))
		}
		if prev, dup := seen[f.Hash]; dup {
			errs = append(errs, fmt.Sprintf("строка %d: дубль hash (уже в строке %d)", ln, prev))
		}
		seen[f.Hash] = ln
	}
	return errs
}

// CheckLedgerFile — гейт: читает файл, возвращает ошибки валидации.
func CheckLedgerFile(path string) []string {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil // пустой ledger легален (первый прогон)
		}
		return []string{fmt.Sprintf("чтение %s: %v", path, err)}
	}
	return ValidateLedger(data)
}
