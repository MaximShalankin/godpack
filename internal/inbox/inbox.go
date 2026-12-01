// Package inbox — межпроектный протокол общения: парсер
// фронтматтера, валидатор контракта, slug-нормализация имён проектов,
// резолвер ссылок «проект:путь» и производная просроченность.
//
// Design decisions (см. «Дизайн»):
// - чистые функции: конфиг только читается, saveConfig запрещён (правило
// CLAUDE.md о защите ~/.godpack.json);
// - проверки двух уровней: deny (структурное нарушение — файл непригоден
// как сообщение; в Phase 1b PreToolUse блокирует запись) и warn (пригодно,
// но обратить внимание; уходит сообщением в топик);
// - статусы и поля — открытый словарь: неизвестное значение = warn или
// молчание, никогда не deny (расширяемость без смены протокола);
// - интеграция в хуки — в пакете main (hook gate), здесь только протокол.
package inbox

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	tconfig "github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/paths"
	"github.com/MaximShalankin/godpack/internal/sessions"
)

// --- уровни строгости и словари протокола ---

const (
	Deny = "deny" // структурное нарушение: файл непригоден как сообщение
	Warn = "warn" // пригодно, но обратить внимание
)

const (
	KindRequest = "request" // задача: требует действий от получателя
	KindInfo    = "info"    // только ссылаемая информация, действий нет
	KindReceipt = "receipt" // квитанция: закрытие запроса второй стороной
)

// baseStatuses — базовые статусы по kind («Статусы»).
// Словарь открытый: статус вне набора → warn, не deny.
var baseStatuses = map[string]map[string]bool{
	KindRequest: {"actual": true, "accepted": true, "in_progress": true, "resolved": true, "rejected": true, "cancelled": true},
	KindInfo:    {"actual": true, "stale": true, "superseded": true},
	// receipt статуса не имеет (сам факт — итог)
}

// statusRanks — порядок жизненного цикла: переход «вперёд» (включая
// пропуск шагов — быстрый запрос можно закрыть сразу из actual) допустим
// молча; «назад» или вбок — warn. Терминальные статусы имеют максимальный ранг.
var statusRanks = map[string]map[string]int{
	KindRequest: {"actual": 0, "accepted": 1, "in_progress": 2, "resolved": 3, "rejected": 3, "cancelled": 3},
	KindInfo:    {"actual": 0, "stale": 3, "superseded": 3},
}

// terminalStatuses — статусы, после которых запрос/инфо считается закрытым
// (для производной просроченности).
var terminalStatuses = map[string]bool{
	"resolved": true, "rejected": true, "cancelled": true,
	"stale": true, "superseded": true,
}

// foreignStatus — статус известен в жизненном цикле другого kind.
func foreignStatus(kind, status string) bool {
	for k, set := range baseStatuses {
		if k != kind && set[status] {
			return true
		}
	}
	return false
}

// --- структуры ---

// Check — одно замечание валидатора. Message — готовый текст для агента
// (deny → stderr к заблокированному вызову) или для топика (warn).
type Check struct {
	Severity string
	Code     string
	Message  string
}

// Frontmatter — распарсенный фронтматтер сообщения. Известные поля —
// типизированы, остальные — в Raw (расширяемость протокола без правок кода).
type Frontmatter struct {
	Proto        string
	Kind         string
	From         string
	To           string
	Date         string
	Status       string
	Due          string
	Origin       string
	Parent       string
	Reply        string
	SupersededBy string
	Refs         []string
	Raw          map[string]string
}

// Filename — распарсенное имя файла: 2026-09-21_from-godpack_slug.md
type Filename struct {
	Date     string
	FromSlug string
	MsgSlug  string
}

// --- имя файла и slug ---

var filenameRe = regexp.MustCompile(`^([0-9]{4}-[0-9]{2}-[0-9]{2})_from-([a-z0-9-]+)_([a-z0-9-]+)\.md$`)

// ParseFilename разбирает контрактное имя файла. Дата дополнительно
// проверяется на реальность (13-го месяца не бывает).
func ParseFilename(name string) (Filename, error) {
	m := filenameRe.FindStringSubmatch(name)
	if m == nil {
		return Filename{}, fmt.Errorf("имя файла не по шаблону YYYY-MM-DD_from-<проект>_<слаг>.md: %q", name)
	}
	if _, err := time.Parse("2006-01-02", m[1]); err != nil {
		return Filename{}, fmt.Errorf("дата в имени файла неверна: %q", m[1])
	}
	return Filename{Date: m[1], FromSlug: m[2], MsgSlug: m[3]}, nil
}

// ProjectSlug — короткая форма имени проекта для имени файла. Ключи реестра
// бывают длинными («home/user/projects/billing»); во фронтматтере —
// полное имя, в имени файла — только slug.
func ProjectSlug(name string) string {
	s := strings.ToLower(strings.TrimSpace(name))
	var b strings.Builder
	lastDash := false
	for _, r := range s {
		ok := (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9')
		if ok {
			b.WriteRune(r)
			lastDash = false
		} else if !lastDash {
			b.WriteByte('-')
			lastDash = true
		}
	}
	return strings.Trim(b.String(), "-")
}

// --- фронтматтер ---

// ParseFrontmatter разбирает минимальный YAML-поднабор: «ключ: значение»
// и списки «- элемент» (только строки). Библиотека YAML не тянется — проект
// без внешних зависимостей. Кавычки вокруг значений снимаются.
func ParseFrontmatter(content string) (Frontmatter, error) {
	lines := strings.Split(content, "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
		return Frontmatter{}, fmt.Errorf("файл должен начинаться с фронтматтера '---'")
	}
	fm := Frontmatter{Raw: map[string]string{}}
	curList := "" // ключ, ожидавший элементы списка («refs:» без значения)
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
				return Frontmatter{}, fmt.Errorf("фронтматтер, строка %d: элемент списка без ключа", i+1)
			}
			item := StripQuotes(strings.TrimSpace(strings.TrimPrefix(trimmed, "- ")))
			if curList == "refs" {
				fm.Refs = append(fm.Refs, item)
			}
			if prev := fm.Raw[curList]; prev != "" {
				fm.Raw[curList] = prev + ", " + item
			} else {
				fm.Raw[curList] = item
			}
			continue
		}
		key, val, found := strings.Cut(trimmed, ":")
		if !found {
			return Frontmatter{}, fmt.Errorf("фронтматтер, строка %d: ожидается «ключ: значение», получено %q", i+1, trimmed)
		}
		key = strings.ToLower(strings.TrimSpace(key))
		val = StripQuotes(strings.TrimSpace(val))
		fm.Raw[key] = val
		curList = ""
		switch key {
		case "proto":
			fm.Proto = val
		case "kind":
			fm.Kind = val
		case "from":
			fm.From = val
		case "to":
			fm.To = val
		case "date":
			fm.Date = val
		case "status":
			fm.Status = val
		case "due":
			fm.Due = val
		case "origin":
			fm.Origin = val
		case "parent":
			fm.Parent = val
		case "reply":
			fm.Reply = val
		case "superseded_by":
			fm.SupersededBy = val
		}
		if val == "" {
			curList = key // за пустым «ключ:» могут идти «- элементы»
		}
	}
	return Frontmatter{}, fmt.Errorf("фронтматтер не закрыт: нет второй строки '---'")
}

// StripQuotes снимает парные кавычки вокруг значения.
func StripQuotes(s string) string {
	if len(s) >= 2 {
		if (s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'') {
			return s[1 : len(s)-1]
		}
	}
	return s
}

// Body возвращает тело файла после закрывающего '---' (без фронтматтера).
func Body(content string) string {
	lines := strings.Split(content, "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
		return ""
	}
	for i := 1; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == "---" {
			return strings.Join(lines[i+1:], "\n")
		}
	}
	return ""
}

// --- ссылки «проект:путь» ---

// ParseProjectRef разбирает ссылку формата «проект:путь/внутри/проекта»
// (единый формат для refs/parent/reply/superseded_by).
func ParseProjectRef(ref string) (project, relPath string, err error) {
	ref = strings.TrimSpace(ref)
	project, relPath, found := strings.Cut(ref, ":")
	if !found {
		return "", "", fmt.Errorf("ссылка не в формате «проект:путь»: %q", ref)
	}
	project = strings.TrimSpace(project)
	relPath = strings.TrimSpace(relPath)
	if project == "" || relPath == "" {
		return "", "", fmt.Errorf("пустая часть ссылки: %q", ref)
	}
	// Ключи реестра бывают path-вида (home/user/projects/billing),
	// поэтому «/» в имени проекта допустим: резолв идёт по реестру, не по FS.
	if strings.ContainsAny(project, " \t") {
		return "", "", fmt.Errorf("имя проекта в ссылке содержит пробелы: %q", project)
	}
	if strings.HasPrefix(relPath, "/") || relPath == ".." || strings.Contains(relPath, "../") || strings.HasPrefix(relPath, "../") {
		return "", "", fmt.Errorf("путь в ссылке должен быть относительным и без «..»: %q", relPath)
	}
	return project, relPath, nil
}

// ResolveKnownProject — канонический ключ реестра по имени: точное совпадение
// или уникальный короткий алиас (последний сегмент ключа). "" — не найден
// или алиас неоднозначен.
func ResolveKnownProject(known map[string]bool, name string) string {
	name = strings.TrimSpace(name)
	if name == "" || known == nil {
		return ""
	}
	if known[name] {
		return name
	}
	match := ""
	for k := range known {
		if filepath.Base(k) != name {
			continue
		}
		if match != "" && match != k {
			return "" // два проекта с одинаковым коротким именем
		}
		match = k
	}
	return match
}

// ResolveProjectRefPath превращает ссылку «проект:путь» в абсолютный путь
// через реестр. Только чтение конфига (правило CLAUDE.md).
func ResolveProjectRefPath(cfg *tconfig.Config, ref string) (string, error) {
	project, relPath, err := ParseProjectRef(ref)
	if err != nil {
		return "", err
	}
	info, ok := cfg.Sessions[project]
	if !ok || info == nil {
		// короткий алиас уникального path-ключа (finance → Users/…/finance)
		if canon := ResolveKnownProject(KnownProjects(cfg), project); canon != "" {
			info = cfg.Sessions[canon]
			ok = info != nil
		}
	}
	if !ok || info == nil {
		return "", fmt.Errorf("проект %q не найден в реестре", project)
	}
	return filepath.Join(info.Path, relPath), nil
}

// CanonicalProjectForPath — канонический ключ реестра для пути (cwd пишущей
// сессии). В отличие от sessions.FindByCwd (возвращает short-имя), здесь нужен
// полный ключ — он же значение from/to во фронтматтере. Точность — exact match,
// затем longest prefix (cwd может быть подкаталогом проекта). Только чтение.
func CanonicalProjectForPath(cfg *tconfig.Config, dir string) (string, bool) {
	resolvedDir := sessions.ResolvePath(dir)
	var exact []string
	var bestName string
	bestLen := -1
	for name, info := range cfg.Sessions {
		if info == nil || info.Path == "" {
			continue
		}
		resolved := sessions.ResolvePath(info.Path)
		if resolved == "" {
			continue
		}
		if resolved == resolvedDir {
			exact = append(exact, name)
			continue
		}
		if strings.HasPrefix(resolvedDir, resolved+string(filepath.Separator)) && len(resolved) > bestLen {
			bestName, bestLen = name, len(resolved)
		}
	}
	if len(exact) > 0 {
		//: на общем path канонический проект — сессия БЕЗ
		// recipe-маркера; детерминизм — сортировкой (никаких «первый из
		// map-итерации»). S1: tie-break вынесен в
		// sessions.PickNonRecipe — общий с FindByCwd.
		return sessions.PickNonRecipe(exact, cfg), true
	}
	return bestName, bestName != ""
}

// --- валидация ---

// ValidationInput — контекст одной проверки. Поля-свидетели (ExpectedFrom,
// TargetProject, KnownProjects) заполняются вызывающим (hook gate);
// пустое значение = свидетель недоступен, проверка пропускается (например,
// сессия вне реестра — warn-only, не блокируем чужие проекты, камень п.4).
type ValidationInput struct {
	Filename      string
	Content       string
	ExpectedFrom  string          // проект по cwd пишущей сессии; анти-подмена from
	TargetProject string          // проект-владелец папки назначения
	KnownProjects map[string]bool // ключи реестра; nil = реестр недоступен
}

// Validate — главная проверка контракта. Возвращает распарсенный фронтматтер
// и список замечаний (deny + warn); вызывающий фильтрует по Severity. Порядок:
// структура (deny) → свидетели (deny) → ссылки (deny) → мягкие замечания (warn).
func Validate(in ValidationInput) (Frontmatter, []Check) {
	var checks []Check

	fn, err := ParseFilename(in.Filename)
	if err != nil {
		msg := err.Error()
		// подсказка: какой slug ожидается для from (частые грабли: _, CamelCase)
		if fmTry, ferr := ParseFrontmatter(in.Content); ferr == nil && fmTry.From != "" {
			msg += fmt.Sprintf(" — для from=%q ожидается имя YYYY-MM-DD_from-%s_<слаг>.md",
				fmTry.From, ProjectSlug(fmTry.From))
		}
		return Frontmatter{}, append(checks, Check{Deny, "FILENAME", msg})
	}
	fm, err := ParseFrontmatter(in.Content)
	if err != nil {
		return fm, append(checks, Check{Deny, "FRONTMATTER", err.Error()})
	}

	// kind — как читать файл; неизвестный = структурное нарушение (единообразие)
	switch fm.Kind {
	case KindRequest, KindInfo, KindReceipt:
	default:
		checks = append(checks, Check{Deny, "KIND",
			fmt.Sprintf("kind %q неизвестен (request | info | receipt)", fm.Kind)})
	}

	// обязательные поля по kind
	missing := []string{}
	for _, f := range []string{"from", "to", "date"} {
		if fm.Raw[f] == "" {
			missing = append(missing, f)
		}
	}
	if fm.Kind != KindReceipt && fm.Raw["status"] == "" {
		missing = append(missing, "status")
	}
	if len(missing) > 0 {
		checks = append(checks, Check{Deny, "FIELD_REQUIRED",
			fmt.Sprintf("отсутствуют обязательные поля: %s", strings.Join(missing, ", "))})
	}

	// машиночитаемые даты — часть контракта
	if fm.Date != "" {
		if _, err := time.Parse("2006-01-02", fm.Date); err != nil {
			checks = append(checks, Check{Deny, "DATE_INVALID",
				fmt.Sprintf("date не в формате YYYY-MM-DD: %q", fm.Date)})
		}
	}
	if fm.Due != "" {
		if _, err := time.Parse("2006-01-02", fm.Due); err != nil {
			checks = append(checks, Check{Deny, "DATE_INVALID",
				fmt.Sprintf("due не в формате YYYY-MM-DD: %q", fm.Due)})
		}
	}

	// имя файла ↔ from: slug в имени обязан совпадать
	if fm.From != "" && ProjectSlug(fm.From) != fn.FromSlug {
		checks = append(checks, Check{Deny, "FILENAME_FROM_MISMATCH",
			fmt.Sprintf("slug в имени файла (%q) не соответствует from=%q (ожидалось %q)",
				fn.FromSlug, fm.From, ProjectSlug(fm.From))})
	}

	// свидетели: анти-подмена from, получатель существует и совпадает с папкой.
	// Короткий алиас уникального path-ключа (finance → Users/…/finance)
	// резолвится до канонического имени; анти-подмена от этого не страдает —
	// алиас однозначен, иначе ResolveKnownProject вернёт "".
	fromCanon := fm.From
	if c := ResolveKnownProject(in.KnownProjects, fm.From); c != "" {
		fromCanon = c
	}
	toCanon := fm.To
	if in.KnownProjects != nil && fm.To != "" {
		if c := ResolveKnownProject(in.KnownProjects, fm.To); c != "" {
			toCanon = c
		} else {
			checks = append(checks, Check{Deny, "TO_UNKNOWN",
				fmt.Sprintf("проект-получатель to=%q не найден в реестре", fm.To)})
		}
	}
	if in.ExpectedFrom != "" && fromCanon != in.ExpectedFrom {
		checks = append(checks, Check{Deny, "FROM_MISMATCH",
			fmt.Sprintf("from=%q не совпадает с проектом пишущей сессии (%q) — писать от имени другого проекта нельзя",
				fm.From, in.ExpectedFrom)})
	}
	if in.TargetProject != "" && toCanon != in.TargetProject {
		checks = append(checks, Check{Deny, "TO_MISMATCH",
			fmt.Sprintf("to=%q не совпадает с проектом-владельцем папки назначения (%q)", fm.To, in.TargetProject)})
	}

	// ссылки: формат — deny (перекрёстные ссылки — ключевая сущность протокола),
	// неизвестный проект в refs — warn (реестр мог измениться)
	refFields := []struct {
		field string
		value string
	}{
		{"parent", fm.Parent},
		{"reply", fm.Reply},
		{"superseded_by", fm.SupersededBy},
	}
	for _, r := range fm.Refs {
		refFields = append(refFields, struct{ field, value string }{"refs", r})
	}
	for _, rf := range refFields {
		if rf.value == "" {
			continue
		}
		project, _, err := ParseProjectRef(rf.value)
		if err != nil {
			checks = append(checks, Check{Deny, "REF_FORMAT",
				fmt.Sprintf("%s: %v", rf.field, err)})
			continue
		}
		if in.KnownProjects != nil && ResolveKnownProject(in.KnownProjects, project) == "" {
			checks = append(checks, Check{Warn, "REF_PROJECT_UNKNOWN",
				fmt.Sprintf("%s ссылается на проект %q вне реестра", rf.field, project)})
		}
	}

	// --- мягкие замечания (расширяемость: неизвестное — не ошибка) ---

	if fm.Proto == "" {
		checks = append(checks, Check{Warn, "PROTO_MISSING",
			"во фронтматтере нет proto — добавь «proto: 1»"})
	} else if fm.Proto != "1" {
		checks = append(checks, Check{Warn, "PROTO_VERSION",
			fmt.Sprintf("неизвестная версия протокола proto=%s (валидатор понимает 1)", fm.Proto)})
	}
	if fm.Status != "" && fm.Kind != "" {
		if base := baseStatuses[fm.Kind]; base != nil && !base[fm.Status] {
			checks = append(checks, Check{Warn, "STATUS_UNKNOWN",
				fmt.Sprintf("статус %q вне базового набора kind=%s (допустимо, но проверь замысел)", fm.Status, fm.Kind)})
		}
	}
	if fm.Kind == KindReceipt && !strings.HasPrefix(fn.MsgSlug, "re-") {
		checks = append(checks, Check{Warn, "RECEIPT_SLUG",
			"слаг квитанции принято начинать с «re-» (re-<слаг исходного сообщения>)"})
	}
	if fm.Kind == KindRequest && fm.Due == "" && strings.Contains(Body(in.Content), "## Что требуется") {
		checks = append(checks, Check{Warn, "NO_DUE",
			"в запросе есть раздел «Что требуется», но нет due — добавь дедлайн или убери раздел"})
	}

	return fm, checks
}

// TransitionChecks — контроль смены статуса (PostToolUse-ветка). Блокировать
// поздно (запись уже есть) — максимум warn. Самопереход и статусы вне
// известных жизненных циклов — молча допустимы (расширяемость); статус,
// известный, но из цикла ДРУГОГО kind (info ← «accepted» из request),
// — warn: это почти наверняка ошибка, а не расширение (D5, контейнерная
// приёмка W4).
func TransitionChecks(kind, fromStatus, toStatus string) []Check {
	if fromStatus == toStatus || fromStatus == "" || toStatus == "" {
		return nil
	}
	base := baseStatuses[kind]
	if base == nil || !base[fromStatus] || !base[toStatus] {
		// статус из чужого цикла — предупредить; совсем неизвестный —
		// пропустить (расширяемый словарь). Предупреждаем и при уже
		// «чужом» исходном статусе (D-6, fixtest3): иначе warn звучит
		// только на первом шаге порчи, а дальше молчит.
		if base != nil && foreignStatus(kind, toStatus) &&
			(base[fromStatus] || foreignStatus(kind, fromStatus)) {
			return []Check{{
				Severity: Warn,
				Code:     "STATUS_FOREIGN",
				Message:  fmt.Sprintf("статус %q не из жизненного цикла kind=%s (это статус другого kind) — почти наверняка ошибка", toStatus, kind),
			}}
		}
		return nil
	}
	ranks := statusRanks[kind]
	if ranks[toStatus] > ranks[fromStatus] {
		return nil // вперёд, пусть и с пропуском шагов
	}
	return []Check{{
		Severity: Warn,
		Code:     "STATUS_TRANSITION",
		Message: fmt.Sprintf("переход статуса %s → %s назад/вбок по жизненному циклу kind=%s (допустимо, но проверь замысел)",
			fromStatus, toStatus, kind),
	}}
}

// Overdue — производная просроченность: due прошёл, а статус
// не терминальный. Просроченность НИКОГДА не записывается как статус — один
// источник истины. Квитанции бессрочны.
func Overdue(fm Frontmatter, now time.Time) bool {
	if fm.Due == "" || fm.Kind == KindReceipt {
		return false
	}
	if terminalStatuses[fm.Status] {
		return false
	}
	due, err := time.ParseInLocation("2006-01-02", fm.Due, time.Local)
	if err != nil {
		return false
	}
	return now.After(due.AddDate(0, 0, 1)) // сам due-день ещё не просрочен
}

// --- хелперы для вызывающего (hook gate) ---

// HasDeny — есть ли среди замечаний хотя бы одно deny.
func HasDeny(checks []Check) bool {
	for _, c := range checks {
		if c.Severity == Deny {
			return true
		}
	}
	return false
}

// JoinMessages склеивает сообщения одного уровня строгости в одну строку
// (deny → stderr к заблокированному вызову; warn → сообщение в топик).
func JoinMessages(checks []Check, severity string) string {
	var parts []string
	for _, c := range checks {
		if c.Severity == severity {
			parts = append(parts, c.Message)
		}
	}
	return strings.Join(parts, "; ")
}

// MaybeInboxPath — дешёвый префильтр + нормализация к абсолютному пути:
// запись в inbox обязана содержать «/inbox/» в пути, поэтому до сканирования
// реестра (EvalSymlinks на 80+ проектов) дело доходит только для реальных
// кандидатов.
func MaybeInboxPath(p, cwd string) (string, bool) {
	if p == "" {
		return "", false
	}
	if !filepath.IsAbs(p) && cwd != "" {
		p = filepath.Join(cwd, p)
	}
	if !strings.Contains(filepath.ToSlash(p), "/inbox/") {
		return "", false
	}
	return p, true
}

// ResolvePathBestEffort разворачивает симлинки по длинному существующему
// предку: файл назначения при Write ещё не существует, EvalSymlinks на нём
// падает (урок из теста Phase 1a: fallback без разворота ломает сравнение).
// Реализация общая с vault-гейтом — internal/paths.
func ResolvePathBestEffort(p string) string {
	return paths.ResolveBestEffort(p)
}

// OwnerForPath — канонический ключ проекта, чей <path>/inbox содержит
// путь (или пустая строка). Archive-подпапка покрывается префиксом.
func OwnerForPath(cfg *tconfig.Config, p string) string {
	if p == "" {
		return ""
	}
	rp := ResolvePathBestEffort(p)
	var owners []string
	for name, info := range cfg.Sessions {
		if info == nil || info.Path == "" {
			continue
		}
		rs := sessions.ResolvePath(info.Path)
		if rs == "" {
			continue
		}
		inboxDir := filepath.Join(rs, "inbox")
		if rp == inboxDir || strings.HasPrefix(rp, inboxDir+string(filepath.Separator)) {
			owners = append(owners, name)
		}
	}
	if len(owners) == 0 {
		return ""
	}
	//: владелец inbox — каноническая сессия пути (без recipe-маркера),
	// детерминированно.
	return sessions.PickNonRecipe(owners, cfg)
}

// KnownProjects — множество ключей реестра для валидации.
func KnownProjects(cfg *tconfig.Config) map[string]bool {
	m := make(map[string]bool, len(cfg.Sessions))
	for name := range cfg.Sessions {
		m[name] = true
	}
	return m
}

// WriterProject — канонический ключ проекта пишущей сессии (пусто, если
// cwd вне реестра — тогда анти-подмена from невозможна и проверка пропускается,
// камень п.4).
func WriterProject(cfg *tconfig.Config, cwd string) string {
	name, _ := CanonicalProjectForPath(cfg, cwd)
	return name
}

// ReadHead — первые n байт файла (для сводок: фронтматтер в начале).
// Нечитаемый файл → ошибка.
func ReadHead(path string, n int) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	buf := make([]byte, n)
	read, _ := f.Read(buf)
	return buf[:read], nil
}
