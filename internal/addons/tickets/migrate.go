package tickets

// migrate.go — мигратор легаси-статусов (порция 2):
// приведение строки `**Status:**` к enum спеки vault-core.
//
// Правила (тикет, таблица маппинга согласована владельцем 2026-11-02):
// - блок А: синоним-карта спеки vault-core (CLOSED→DONE, PARKED→DEFERRED…);
// - блок Б: MigrationExtra — однозначные токены вне спеки;
// - блок В: прочие токены — НЕ трогаем (ручная сверка);
// - блок Г: файлы без строки Status — НЕ трогаем (списком в отчёт).
//
// Применение точечное (та же замена строки, что у доски), с перечтением
// файла перед записью: если токен сменился снаружи — файл пропускается.
// Повторный прогон после apply — пустой план (идемпотентно).

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/MaximShalankin/godpack/internal/actions"
	tconfig "github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/eventlog"
	"github.com/MaximShalankin/godpack/internal/paths"
)

// MigrationExtra — блок Б таблицы маппинга (согласовано владельцем
// 2026-11-02): однозначные легаси-токены, не покрытые спекой vault-core.
var MigrationExtra = map[string]string{
	"IMPLEMENTED": "DONE",
	"COMPLETE":    "DONE",
	"ЗАКРЫТ":      "DONE",
	"APPLIED":     "DONE",
	"DEPLOYED":    "DONE",
	"✅":           "DONE",
	"🟢":           "DONE",
	"СОЗДАН":      "OPEN",
	"❌":           "CANCELLED",
	"SKIPPED":     "CANCELLED",
	"IN":          "IN_PROGRESS", // усечённое IN PROGRESS
}

// Migration — одна правка (или отчётная строка для manual/no-status).
type Migration struct {
	Project string
	File    string // ticket-NNN….md
	Path    string // абсолютный путь
	From    string // вербатим-токен ("" — нет строки Status)
	To      string // целевой статус ("" — ручная сверка)
}

// MigrationPlan — итог сканирования реестра.
type MigrationPlan struct {
	Migrations []Migration // From → To (к применению)
	Manual     []Migration // токен вне таблиц (To="")
	NoStatus   []Migration // нет строки Status (From=To="")
}

// MigrationDecisions — owner-local per-file decisions (block В of the
// mapping table): "project/ticket.md" → status. The data references
// private projects, so it is NOT embedded in the binary: it lives in
// $GODPACK_HOME/.godpack-ticket-migrations.json (mode 0600) and is loaded
// on demand. A missing or malformed file means "no decisions" — the plan
// simply reports those tickets as manual.
func MigrationDecisions() map[string]string {
	path := paths.File(".godpack-ticket-migrations.json")
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var m map[string]string
	if err := json.Unmarshal(data, &m); err != nil {
		DebugLog("tickets migrate: %s: %v", path, err)
		return nil
	}
	return m
}

// migrationTarget — целевой статус токена: спека, затем блок Б.
// "" — токен не покрыт (ручная сверка).
func migrationTarget(spec *TicketSpec, token string) string {
	if n := spec.NormalizeStatus(token); n != "" {
		return n
	}
	return MigrationExtra[strings.ToUpper(token)]
}

// walkCards — обход всех тикетов реестра (дедуп проектов по пути, как у
// доски). fn получает разобранную карточку и абсолютный путь файла.
func walkCards(cfg *tconfig.Config, fn func(c Card, fullPath string)) {
	if cfg == nil {
		return
	}
	names := make([]string, 0, len(cfg.Sessions))
	for name := range cfg.Sessions {
		names = append(names, name)
	}
	sort.Strings(names)
	seenPath := map[string]bool{}
	for _, name := range names {
		si := cfg.Sessions[name]
		if si == nil || si.Path == "" || seenPath[si.Path] {
			continue
		}
		seenPath[si.Path] = true
		tdir := filepath.Join(si.Path, "tickets")
		entries, err := os.ReadDir(tdir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() || !reTicketFile.MatchString(strings.ToLower(e.Name())) ||
				!strings.HasSuffix(e.Name(), ".md") {
				continue
			}
			full := filepath.Join(tdir, e.Name())
			body, err := os.ReadFile(full)
			if err != nil {
				DebugLog("tickets walk: %s/%s: %v", name, e.Name(), err)
				continue
			}
			fn(ParseTicket(name, e.Name(), body), full)
		}
	}
}

// PlanMigrations — скан всех проектов реестра. spec=nil → текущая
// SpecTickets().
func PlanMigrations(cfg *tconfig.Config, spec *TicketSpec) MigrationPlan {
	var plan MigrationPlan
	if cfg == nil {
		return plan
	}
	if spec == nil {
		spec = SpecTickets()
	}
	decisions := MigrationDecisions()
	walkCards(cfg, func(c Card, full string) {
		m := Migration{Project: c.Project, File: c.File, Path: full}
		switch {
		case c.Status == StatusUnknown:
			plan.NoStatus = append(plan.NoStatus, m)
		default:
			m.From = c.Status
			m.To = migrationTarget(spec, c.Status)
			if m.To == "" {
				// Блок В: точечное решение по файлу (см. MigrationDecisions).
				m.To = decisions[c.Project+"/"+c.File]
			}
			if m.To == "" {
				plan.Manual = append(plan.Manual, m)
			} else if !strings.EqualFold(m.To, c.Status) {
				plan.Migrations = append(plan.Migrations, m)
			}
			// уже канон — не миграция
		}
	})
	return plan
}

// replaceStatusLine — точечная замена токена статуса с сохранением
// суффикса-комментария («(порция 2)» и т.п.). false — строки Status нет.
// Заменяется ПОСЛЕДНЯЯ строка Status — как и парсер (ParseTicket берёт
// последнюю): доска и мутации должны смотреть на одну строку, иначе
// файлы со «вторым статусом» в теле мигрируют бесконечно.
func replaceStatusLine(text, status string) (string, bool) {
	locs := reStatusLine.FindAllStringIndex(text, -1)
	if len(locs) == 0 {
		return "", false
	}
	loc := locs[len(locs)-1]
	suffix := ""
	if m := reStatus.FindStringSubmatch(text[loc[0]:loc[1]]); m != nil {
		if f := strings.Fields(m[1]); len(f) > 1 {
			suffix = " " + strings.Join(f[1:], " ")
		}
	}
	return text[:loc[0]] + "**Status:** " + status + suffix + text[loc[1]:], true
}

// ApplyMigrations — применение плана: перечитываем файл, сверяем токен
// (сменился снаружи → пропуск с ошибкой-отметкой), пишем атомарно.
// onChange вызывается по каждому файлу (err=nil — записано).
func ApplyMigrations(plan MigrationPlan, onChange func(Migration, error)) {
	for _, m := range plan.Migrations {
		started := time.Now()
		err := applyOne(m)
		if onChange != nil {
			onChange(m, err)
		}
		actions.LogAction(eventlog.SourceSystem, m.Project,
			"ticket-migrate:"+m.File+" "+m.From+"→"+m.To, started, err)
	}
}

func applyOne(m Migration) error {
	body, err := os.ReadFile(m.Path)
	if err != nil {
		return err
	}
	if got := ParseTicket(m.Project, m.File, body).Status; got != m.From {
		return ErrConflict // токен сменился с момента планирования
	}
	text, ok := replaceStatusLine(string(body), m.To)
	if !ok {
		return ErrNotFound
	}
	return writeAtomic(m.Path, []byte(text))
}

// --- Порция 3: вставка Status бесшапочным по карте решений ---

// ApplyInsertions — вставка строки Status файлам без неё по внешней
// карте решений (эвристики/LLM). Провенанс: суффикс
// «(auto-078: heuristic|llm)». Перечитываем файл перед записью: если
// строка Status появилась снаружи — пропуск с ErrConflict.
func ApplyInsertions(items []Classification, onChange func(Classification, error)) {
	for _, c := range items {
		started := time.Now()
		err := applyInsertion(c)
		if onChange != nil {
			onChange(c, err)
		}
		actions.LogAction(eventlog.SourceSystem, c.Project,
			"ticket-classify:"+c.File+" →"+c.To, started, err)
	}
}

// provenanceSuffix — суффикс провенанса по источнику решения.
func provenanceSuffix(reason string) string {
	if strings.HasPrefix(reason, "llm") {
		return "(auto-078: llm)"
	}
	return "(auto-078: heuristic)"
}

func applyInsertion(c Classification) error {
	body, err := os.ReadFile(c.Path)
	if err != nil {
		return err
	}
	if ParseTicket(c.Project, c.File, body).Status != StatusUnknown {
		return ErrConflict // статус появился с момента разметки — не трогаем
	}
	text, ok := insertStatusLine(string(body),
		"**Status:** "+c.To+" "+provenanceSuffix(c.Reason))
	if !ok {
		return ErrBadRequest
	}
	return writeAtomic(c.Path, []byte(text))
}
