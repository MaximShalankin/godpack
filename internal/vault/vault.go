// Package vault — vault-контракт: схема заметок, разбор имён и
// фронтматтера, валидация заметки, wake-строка STATE.md и провижининг ядра
// памяти vault-core.
//
// Уровень строгости: схема явная и расширяемая (правка JSON), поэтому
// структурные нарушения — deny (решает хук-гейт в main; невалидная заметка
// не появляется на диске). Исключение — Edit заметки, которая УЖЕ нарушает
// схему (легаси): её нельзя потребовать исправить одной правкой, поэтому
// такой Edit — warn (логика гейта — в пакете main).
package vault

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	tconfig "github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/paths"
	"github.com/MaximShalankin/godpack/internal/sessions"
)

// DebugLog — шов для debug-лога main (пакет не импортирует main).
var DebugLog = func(format string, args ...any) {}

// --- схема ---

// Schema — машиночитаемый контракт заметок (templates/vault/vault_schema.json
// + проектные расширения). Неизвестные поля JSON игнорируются: схема
// эволюционирует без правки кода.
type Schema struct {
	Version       int             `json:"version"`
	Naming        string          `json:"naming"`
	ID            string          `json:"id"`
	Types         map[string]Type `json:"types"`
	CreatedFormat string          `json:"created_format"`
	SkipDirs      []string        `json:"skip_dirs"`
	// Легаси-секции: заметки индексируются, но контракт к ним не применяется
	// (фаза 4). Путь относительно vault/, совпадение по префиксу.
	LegacyDirs []string `json:"legacy_dirs"`
	State      struct {
		Path           string   `json:"path"`
		MaxLines       int      `json:"max_lines"`
		RequiredFields []string `json:"required_fields"`
	} `json:"state"`
}

type Type struct {
	Dir      string              `json:"dir"`
	Statuses []string            `json:"statuses"`
	Required []string            `json:"required"`
	Optional []string            `json:"optional"`
	Enums    map[string][]string `json:"enums"`
}

// LoadSchema читает <projectPath>/vault/00_System/vault_schema.json.
func LoadSchema(projectPath string) (*Schema, error) {
	p := filepath.Join(projectPath, "vault", "00_System", "vault_schema.json")
	raw, err := os.ReadFile(p)
	if err != nil {
		return nil, err
	}
	var s Schema
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, fmt.Errorf("%s: %w", p, err)
	}
	return &s, nil
}

// --- пути ---

// MaybeVaultPath — дешёвый префильтр + нормализация к абсолютному пути:
// заметка обязана содержать «/vault/», поэтому до сканирования реестра
// (EvalSymlinks на 80+ проектов) дело доходит только для кандидатов.
func MaybeVaultPath(p, cwd string) (string, bool) {
	if p == "" {
		return "", false
	}
	if !filepath.IsAbs(p) && cwd != "" {
		p = filepath.Join(cwd, p)
	}
	if !strings.Contains(filepath.ToSlash(p), "/vault/") {
		return "", false
	}
	return p, true
}

// OwnerForPath — проект реестра, чей <path>/vault содержит путь, его
// корень и относительный путь внутри vault/ (пусто — путь не в vault).
func OwnerForPath(cfg *tconfig.Config, p string) (project, root, rel string) {
	if p == "" {
		return "", "", ""
	}
	rp := paths.ResolveBestEffort(p)
	for name, info := range cfg.Sessions {
		if info == nil || info.Path == "" {
			continue
		}
		rs := sessions.ResolvePath(info.Path)
		if rs == "" {
			continue
		}
		base := filepath.Join(rs, "vault")
		if rp == base {
			return name, rs, ""
		}
		if strings.HasPrefix(rp, base+string(filepath.Separator)) {
			return name, rs, strings.TrimPrefix(rp, base+string(filepath.Separator))
		}
	}
	return "", "", ""
}

// SkipRel — путь, который не валидируется по типам: служебная папка схемы
// (00_System, 90_Archive) или системный файл README/STATE в любом месте
// vault/ (: они идут без frontmatter и не являются заметками —
// иначе проектные vault/README.md и корневой README давали ложные deny).
func SkipRel(schema *Schema, rel string) bool {
	first := rel
	if i := strings.IndexRune(rel, filepath.Separator); i >= 0 {
		first = rel[:i]
	}
	for _, d := range schema.SkipDirs {
		if first == d {
			return true
		}
	}
	switch strings.ToLower(filepath.Base(rel)) {
	case "readme.md", "state.md":
		return true
	}
	return false
}

// LegacyRel — путь в легаси-секции схемы: индексируется, но не
// валидируется. В отличие от skip_dirs, поддерживает вложенность.
func LegacyRel(schema *Schema, rel string) bool {
	clean := filepath.ToSlash(rel)
	for _, d := range schema.LegacyDirs {
		d = strings.Trim(strings.TrimSpace(filepath.ToSlash(d)), "/")
		if d == "" {
			continue
		}
		if clean == d || strings.HasPrefix(clean, d+"/") {
			return true
		}
	}
	return false
}

// --- валидация заметки ---

var slugRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

// ValidateNote проверяет заметку против схемы: имя (дата-тип-слаг),
// папку типа, фронтматтер, обязательные поля, словари status/enums.
// Пустой список — заметка валидна.
func ValidateNote(schema *Schema, rel, content string) []string {
	if LegacyRel(schema, rel) {
		return nil // легаси-секция: контракт не применяется
	}
	var problems []string
	base := filepath.Base(rel)
	stem := strings.TrimSuffix(base, filepath.Ext(base))

	_, typ, _, nameProblem := ParseNoteName(stem, schema)
	if nameProblem != "" {
		return []string{nameProblem} // без имени остальные проверки бессмысленны
	}

	if dir := schema.Types[typ].Dir; filepath.Clean(filepath.Dir(rel)) != filepath.Clean(dir) {
		problems = append(problems, fmt.Sprintf("тип %q обязан лежать в %s/ (сейчас %s)",
			typ, dir, filepath.Dir(rel)))
	}

	fm, err := ParseFrontmatter(content)
	if err != nil {
		return append(problems, err.Error())
	}
	if id, ok := fm["id"]; ok && id != stem {
		problems = append(problems, fmt.Sprintf("id %q не совпадает с именем файла %q", id, stem))
	}
	if t, ok := fm["type"]; ok && t != typ {
		problems = append(problems, fmt.Sprintf("type %q не совпадает с типом из имени файла (%q)", t, typ))
	}
	if c, ok := fm["created"]; ok {
		if _, err := time.Parse(dateLayout(schema.CreatedFormat), c); err != nil {
			problems = append(problems, fmt.Sprintf("created %q не по формату %s", c, schema.CreatedFormat))
		}
	}
	st := schema.Types[typ]
	if s, ok := fm["status"]; ok && len(st.Statuses) > 0 && !contains(st.Statuses, s) {
		problems = append(problems, fmt.Sprintf("status %q не из словаря типа %s: %s",
			s, typ, strings.Join(st.Statuses, ", ")))
	}
	for _, f := range st.Required {
		if strings.TrimSpace(fm[f]) == "" {
			problems = append(problems, fmt.Sprintf("нет обязательного поля %q", f))
		}
	}
	for f, allowed := range st.Enums {
		if v, ok := fm[f]; ok && v != "" && !contains(allowed, v) {
			problems = append(problems, fmt.Sprintf("%s %q не из словаря: %s", f, v, strings.Join(allowed, ", ")))
		}
	}
	return problems
}

// ParseNoteName разбирает имя вида {YYYYMMDD}-{type}-{slug}.md. Тип —
// самый длинный из объявленных в схеме, за которым идёт «-» (иначе один тип,
// будучи префиксом другого, «съедал» бы имя).
func ParseNoteName(stem string, schema *Schema) (date, typ, slug, problem string) {
	pattern := schema.Naming
	if pattern == "" {
		pattern = "{YYYYMMDD}-{type}-{slug}.md"
	}
	if len(stem) < 10 || !allDigits(stem[:8]) {
		return "", "", "", fmt.Sprintf("имя %q не по шаблону %s", stem+".md", pattern)
	}
	if _, err := time.Parse("20060102", stem[:8]); err != nil {
		return "", "", "", fmt.Sprintf("дата в имени %q неверна", stem[:8])
	}
	rest := stem[8:]
	if !strings.HasPrefix(rest, "-") {
		return "", "", "", fmt.Sprintf("имя %q не по шаблону %s", stem+".md", pattern)
	}
	rest = trimNoteTimeToken(rest[1:])
	for t := range schema.Types {
		if strings.HasPrefix(rest, t+"-") && len(t) > len(typ) {
			typ = t
		}
	}
	if typ == "" {
		return "", "", "", fmt.Sprintf("тип из имени %q не объявлен в vault_schema.json (types: %s)",
			stem+".md", strings.Join(typeNames(schema), ", "))
	}
	slug = rest[len(typ)+1:]
	if slug == "" || !slugRe.MatchString(slug) {
		return "", "", "", fmt.Sprintf("слаг %q не по конвенции (строчные латинские, цифры, дефис)", slug)
	}
	return stem[:8], typ, slug, ""
}

// trimNoteTimeToken снимает необязательный токен времени между датой и
// типом: {YYYYMMDD}-{HHMM}-{type}-{slug} (и HHMMSS). Такая конвенция
// сложилась де-факто (реальные проекты — 138+ заметок), и гейт не
// должен её отвергать: тип-из-цифр невозможен, поэтому 4/6 цифр после
// даты — всегда время, а не тип.
func trimNoteTimeToken(rest string) string {
	for _, n := range []int{4, 6} {
		if len(rest) >= n+1 && allDigits(rest[:n]) && rest[n] == '-' {
			return rest[n+1:]
		}
	}
	return rest
}

func dateLayout(format string) string {
	if format == "" {
		return "2006-01-02"
	}
	return strings.NewReplacer("YYYY", "2006", "MM", "01", "DD", "02").Replace(format)
}

// ParseFrontmatter — минимальный YAML-поднабор («ключ: значение» +
// списки «- элемент», значения — строки). Отдельный от inbox-парсера
// намеренно: у vault-схемы проектные поля и словари, типизировать их в коде
// нельзя. Кавычки снимаются.
func ParseFrontmatter(content string) (map[string]string, error) {
	lines := strings.Split(content, "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
		return nil, fmt.Errorf("нет фронтматтера: заметка обязана начинаться со строки ---")
	}
	fm := map[string]string{}
	curList := ""
	for i := 1; i < len(lines); i++ {
		trimmed := strings.TrimSpace(lines[i])
		if trimmed == "---" {
			return fm, nil
		}
		if trimmed == "" {
			continue
		}
		if strings.HasPrefix(trimmed, "- ") {
			if curList == "" {
				return nil, fmt.Errorf("фронтматтер, строка %d: элемент списка без ключа", i+1)
			}
			item := stripQuotes(strings.TrimSpace(strings.TrimPrefix(trimmed, "- ")))
			if prev := fm[curList]; prev != "" {
				fm[curList] = prev + ", " + item
			} else {
				fm[curList] = item
			}
			continue
		}
		key, val, found := strings.Cut(trimmed, ":")
		if !found {
			return nil, fmt.Errorf("фронтматтер, строка %d: ожидается «ключ: значение», получено %q", i+1, trimmed)
		}
		key = strings.ToLower(strings.TrimSpace(key))
		fm[key] = stripQuotes(strings.TrimSpace(val))
		curList = ""
		if fm[key] == "" {
			curList = key
		}
	}
	return nil, fmt.Errorf("фронтматтер не закрыт: нет второй строки ---")
}

func stripQuotes(s string) string {
	if len(s) >= 2 {
		if (s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'') {
			return s[1 : len(s)-1]
		}
	}
	return s
}

// --- wake (SessionStart) ---

// StateFile — где лежит STATE.md проекта: сначала конвенция шаблона
// (vault/00_System/), затем де-факто-практика экосистемы (корень проекта —
// несколько проектов и др.).
func StateFile(sessionPath string) string {
	for _, rel := range []string{
		filepath.Join("vault", "00_System", "STATE.md"),
		"STATE.md",
	} {
		p := filepath.Join(sessionPath, rel)
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return ""
}

// StateLine — строка wake-сводки из STATE.md проекта:
// «📓 STATE (updated): первый пункт «Сейчас»». Пусто — STATE нет, нечитаем
// или это пустой стаб (updated: YYYY-MM-DD без содержимого) — тишина.
func StateLine(sessionPath string) string {
	if sessionPath == "" {
		return ""
	}
	statePath := StateFile(sessionPath)
	if statePath == "" {
		return ""
	}
	data, err := os.ReadFile(statePath)
	if err != nil {
		return ""
	}
	updated, first := parseState(string(data))
	if updated == "YYYY-MM-DD" {
		updated = "" // незаполненный стаб
	}
	switch {
	case updated == "" && first == "":
		return ""
	case updated == "":
		return "📓 STATE: " + first
	case first == "":
		return "📓 STATE: обновлён " + updated
	default:
		return fmt.Sprintf("📓 STATE (%s): %s", updated, first)
	}
}

// parseState вытаскивает дату обновления и первый содержательный пункт
// блока «## Сейчас…» (в экосистеме встречаются «Сейчас» и «Сейчас активно»).
// Плейсхолдеры <…>, комментарии и цитаты пропускаются.
func parseState(content string) (updated, first string) {
	inNow := false
	for _, l := range strings.Split(content, "\n") {
		t := strings.TrimSpace(l)
		if strings.HasPrefix(strings.ToLower(t), "updated") {
			if _, v, found := strings.Cut(t, ":"); found {
				updated = strings.Trim(stripQuotes(strings.TrimSpace(v)), " ")
				continue
			}
		}
		if strings.HasPrefix(t, "## ") {
			title := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(t, "## ")))
			inNow = strings.HasPrefix(title, "сейчас")
			continue
		}
		if inNow && t != "" &&
			!strings.HasPrefix(t, "<") && !strings.HasPrefix(t, "<!--") && !strings.HasPrefix(t, ">") &&
			!strings.HasPrefix(t, "###") {
			first = stripMarkdown(strings.TrimPrefix(t, "-"))
			break
		}
	}
	return updated, truncate(strings.TrimSpace(first), 120)
}

// stripMarkdown убирает маркеры списка и выделения по краям строки
// («- **Пункт**» → «Пункт») — для человекочитаемой wake-строки.
func stripMarkdown(s string) string {
	s = strings.TrimSpace(s)
	s = strings.TrimLeft(s, "*_#• \t")
	s = strings.TrimSpace(s)
	s = strings.TrimRight(s, "*_ \t")
	return strings.TrimSpace(s)
}

func truncate(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "…"
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

func typeNames(schema *Schema) []string {
	names := make([]string, 0, len(schema.Types))
	for t := range schema.Types {
		names = append(names, t)
	}
	return names
}

func allDigits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// --- интеграция с vault-core (фаза C) ---

// CoreBin — путь к CLI ядра памяти (шим ~/bin или PATH); "" — не установлен.
// Принимаются оба имени пакета: vault-core и vault-agents (публичная
// поставка ставит шим vault-agents; CLI-контракт общий).
func CoreBin() string {
	for _, name := range []string{"vault-core", "vault-agents"} {
		if home, err := os.UserHomeDir(); err == nil {
			p := filepath.Join(home, "bin", name)
			if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
				return p
			}
		}
		if p, err := exec.LookPath(name); err == nil {
			return p
		}
	}
	return ""
}

// EnsureCore провижинит проект ядром памяти, если пакет установлен:
// `vault-core init` идемпотентен и добавляет .mcp.json (сервер vault) и
// rag-конфиг. Отсутствие пакета — не ошибка: память работает файлами,
// контракт держит гейт в этом же бинарнике.
func EnsureCore(workDir string) {
	bin := CoreBin()
	if bin == "" {
		return
	}
	// дешёвый префильтр: всё уже на месте — python не поднимаем
	if _, err := os.Stat(filepath.Join(workDir, "vault", "00_System", "vault.config.yaml")); err == nil {
		if data, err := os.ReadFile(filepath.Join(workDir, ".mcp.json")); err == nil &&
			strings.Contains(string(data), `"vault"`) {
			return
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "init", "--project", workDir)
	if out, err := cmd.CombinedOutput(); err != nil {
		DebugLog("vault: vault-core init failed: %v (%s)", err, strings.TrimSpace(string(out)))
	}
}
