// inbox.go — хук-гейт межпроектного протокола (Phase 1b):
// оценка Pre/PostToolUse-событий и применение решения (deny → stderr +
// os.Exit(2), warn/notify → сообщение в топик). Сам протокол (парсинг,
// валидация, ссылки) живёт в internal/inbox.
//
// Архитектура ветки (расщепление):
// - AssessInboxHookEvent — чистая оценка события (читает файлы/конфиг, НЕ
// шлёт сообщений и не завершает процесс) → полностью покрыта юнит-тестами;
// вызывается всегда, независимо от Telegram-адресации сессии;
// - применение решения — единый pre-tool pipeline (pretool_pipeline.go):
// deny → stderr + exit 2 ДО записи tool-событий, warn/notify —
// в топик пишущего проекта, только при topicID != 0.
//
// Строгость («Строгость»):
// - Write: полная валидация, deny структурных + warn мягких замечаний;
// - Edit: deny структурных, warn подавлены — иначе каждое изменение статуса
// повторяло бы один и те же замечания по файлу (NO_DUE и пр.);
// переходы статусов и напоминание о квитанции — в PostToolUse, они
// change-driven по своей природе;
// - Bash: эвристика без ложных блоков (rm — deny; cp/mv с назначением в
// inbox и читаемым источником — валидация источника; остальное — warn).
//
// Ветка строго аддитивна: пути вне inbox/ и инструменты без inbox-упоминаний
// не меняют поведение существующих хуков (камень п.3).

package hooks

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	tconfig "github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/contracts"
	"github.com/MaximShalankin/godpack/internal/inbox"
)

// inboxHookDecision — решение по одному хук-событию.
type inboxHookDecision struct {
	Deny   string // непусто → блокировать вызов (exit 2, текст агенту)
	Warn   string // непусто → предупреждение в топик пишущего проекта
	Notify string // непусто → информационное сообщение в топик (квитанция)
}

// assessInboxGate — адаптер inbox-гейта к pre-tool pipeline (
// §2): чистая оценка → gateVerdict. Семантика allow/warn/deny не меняется.
func assessInboxGate(cfg *tconfig.Config, hd *HookData, _ string) *gateVerdict {
	d := AssessInboxHookEvent(cfg, hd)
	if d == nil {
		return nil
	}
	v := &gateVerdict{Gate: "inbox", Verdict: "allow", Reason: d.Warn, Notice: d.Notify}
	switch {
	case d.Deny != "":
		v.Verdict, v.Reason, v.Notice = "deny", d.Deny, ""
	case d.Warn != "":
		v.Verdict = "warn"
	}
	if v.Verdict == "allow" && v.Notice == "" {
		return nil
	}
	return v
}

// AssessInboxHookEvent — главная оценка. nil = событие не касается протокола.
// Чистая проверка: не зависит от GroupID/топика — доставка
// уведомлений (и её гейтинг) живёт в pipeline (deliverGateNotices).
func AssessInboxHookEvent(cfg *tconfig.Config, hd *HookData) *inboxHookDecision {
	if cfg == nil || hd == nil {
		return nil
	}
	switch hd.HookEventName {
	case "PreToolUse":
		return inboxAssessPreToolUse(cfg, hd)
	case "PostToolUse":
		return inboxAssessPostToolUse(cfg, hd)
	}
	return nil
}

// hookToolTargetPath — целевой файл из tool_input (Write/Edit); общий
// разбор для inbox- и vault-гейтов.
func hookToolTargetPath(hd *HookData) (string, bool) {
	switch hd.ToolName {
	case "Write", "Edit":
		if s, _ := hd.ToolInput.Raw["file_path"].(string); s != "" {
			return s, true
		}
	}
	return "", false // NotebookEdit (.ipynb) и остальные — не сообщения протокола
}

// hookContentAfterToolCall — содержимое, которое окажется в файле после
// вызова: Write даёт content целиком; Edit симулируется заменой old→new на
// дисковом файле (при повторах old_string замена затронет все вхождения —
// на структурную валидацию фронтматтера это не влияет, точный итог всё равно
// перепроверяется; билет камень п.5).
func hookContentAfterToolCall(hd *HookData, path string) (string, bool) {
	switch hd.ToolName {
	case "Write":
		if c, _ := hd.ToolInput.Raw["content"].(string); c != "" {
			return c, true
		}
	case "Edit":
		old, _ := hd.ToolInput.Raw["old_string"].(string)
		new, _ := hd.ToolInput.Raw["new_string"].(string)
		if old == "" {
			return "", false
		}
		disk, err := os.ReadFile(path)
		if err != nil || !strings.Contains(string(disk), old) {
			return "", false
		}
		return strings.ReplaceAll(string(disk), old, new), true
	}
	return "", false
}

func inboxAssessPreToolUse(cfg *tconfig.Config, hd *HookData) *inboxHookDecision {
	if hd.ToolName == "Bash" {
		return inboxAssessBash(cfg, hd)
	}
	path, ok := hookToolTargetPath(hd)
	if !ok {
		return nil
	}
	absPath, ok := inbox.MaybeInboxPath(path, hd.Cwd)
	if !ok {
		return nil
	}
	project := inbox.OwnerForPath(cfg, absPath)
	if project == "" {
		return nil // папка не принадлежит ни одному проекту реестра
	}
	content, ok := hookContentAfterToolCall(hd, absPath)
	if !ok {
		return nil // содержимое недоступно — PostToolUse доложит по итогу
	}
	// Анти-подмена from действует на кросс-проектные записи (в чужой inbox) и
	// на создание нового файла у себя (нельзя сфабриковать «входящее»).
	// Редактирование СВОЕГО inbox — поддержка полученных сообщений (from там
	// чужой по определению: смена статуса, архивные правки) — без проверки.
	//: идентичность писателя — pane-резолвер (точная сессия и при
	// общем path), fallback — канонический по cwd.
	writer, _, _ := resolveSession(cfg, hd.Cwd)
	if writer == "" {
		writer = inbox.WriterProject(cfg, hd.Cwd)
	}
	expectedFrom := writer
	if project == writer && hd.ToolName == "Edit" {
		expectedFrom = ""
	}
	denyText, warnText := inboxValidateCombined(cfg, absPath, content, expectedFrom, project)
	if denyText != "" {
		return &inboxHookDecision{Deny: fmt.Sprintf(
			"inbox-контракт (vault-core check): запись %s заблокирована: %s — исправь файл и повтори",
			absPath, denyText)}
	}
	// warn — только для Write (см. комментарий секции про Edit-подавление)
	if hd.ToolName == "Write" && warnText != "" {
		return &inboxHookDecision{Warn: fmt.Sprintf("⚠️ inbox: %s", warnText)}
	}
	return nil
}

// inboxValidateCombined — объединённая валидация записи в inbox
// : структурная часть (имя файла, фронтматтер, поля, словари
// kind/status) — у vault-core (`check --kind inbox`, единственный
// источник правил); реестро-зависимые проверки (анти-подмена from,
// известность to/refs) остаются за godpack — vault-core реестра не знает.
// Фолбэк-контракт: валидатор недоступен → встроенные проверки целиком
// (прежний источник правил) + отметка в debug-логе.
func inboxValidateCombined(cfg *tconfig.Config, absPath, content, expectedFrom, project string) (deny, warn string) {
	_, statErr := os.Stat(absPath)
	v := contracts.Check("inbox", absPath, []byte(content), os.IsNotExist(statErr))
	_, checks := inbox.Validate(inbox.ValidationInput{
		Filename:      filepath.Base(absPath),
		Content:       content,
		ExpectedFrom:  expectedFrom,
		TargetProject: project,
		KnownProjects: inbox.KnownProjects(cfg),
	})
	if !v.Fallback {
		checks = filterRegistryChecks(checks) // структурные — уже покрыты vault-core
	} else {
		logDebug("inbox: vault-core недоступен (%s) — встроенная валидация целиком", v.Reason)
	}
	var denyParts []string
	denyParts = append(denyParts, v.Deny...)
	if d := inbox.JoinMessages(checks, inbox.Deny); d != "" {
		denyParts = append(denyParts, d)
	}
	var warnParts []string
	if w := inbox.JoinMessages(checks, inbox.Warn); w != "" {
		warnParts = append(warnParts, w)
	}
	warnParts = append(warnParts, v.Warn...)
	return strings.Join(denyParts, "; "), strings.Join(warnParts, "; ")
}

// registryCheckCodes — реестро-зависимые проверки inbox.Validate
// (анти-подмена from, известность проектов to/refs): они остаются за
// godpack — vault-core реестра сессий не знает. Прочие коды (структура)
// покрыты `vault-core check` и из набора убираются, чтобы не дублировать.
var registryCheckCodes = map[string]bool{
	"FILENAME_FROM_MISMATCH": true,
	"FROM_MISMATCH":          true,
	"TO_UNKNOWN":             true,
	"TO_MISMATCH":            true,
	"REF_FORMAT":             true,
	"REF_PROJECT_UNKNOWN":    true,
}

func filterRegistryChecks(checks []inbox.Check) []inbox.Check {
	out := checks[:0]
	for _, c := range checks {
		if registryCheckCodes[c.Code] {
			out = append(out, c)
		}
	}
	return out
}

var inboxStatusLineRe = regexp.MustCompile(`(?mi)^[ \t]*status:[ \t]*([A-Za-z0-9_-]+)`)

// inboxStatusFromString достаёт значение status из строки/фрагмента
// (old_string/new_string Edit'а), пусто — если строки status там нет.
func inboxStatusFromString(s string) string {
	m := inboxStatusLineRe.FindStringSubmatch(s)
	if m == nil {
		return ""
	}
	return m[1]
}

func inboxAssessPostToolUse(cfg *tconfig.Config, hd *HookData) *inboxHookDecision {
	if hd.ToolName != "Write" && hd.ToolName != "Edit" {
		return nil
	}
	path, ok := hookToolTargetPath(hd)
	if !ok {
		return nil
	}
	absPath, ok := inbox.MaybeInboxPath(path, hd.Cwd)
	if !ok {
		return nil
	}
	if inbox.OwnerForPath(cfg, absPath) == "" {
		return nil
	}
	disk, err := os.ReadFile(absPath)
	if err != nil {
		return nil
	}
	fm, perr := inbox.ParseFrontmatter(string(disk))
	if perr != nil {
		return &inboxHookDecision{Warn: fmt.Sprintf(
			"⚠️ inbox: %s лёг с битым фронтматтером (%v) — почини по контракту",
			filepath.Base(absPath), perr)}
	}
	if hd.ToolName != "Edit" {
		return nil
	}
	old, _ := hd.ToolInput.Raw["old_string"].(string)
	new, _ := hd.ToolInput.Raw["new_string"].(string)
	oldSt, newSt := inboxStatusFromString(old), inboxStatusFromString(new)
	var d inboxHookDecision
	for _, c := range inbox.TransitionChecks(fm.Kind, oldSt, newSt) {
		if d.Warn == "" {
			d.Warn = fmt.Sprintf("⚠️ inbox (%s): %s", filepath.Base(absPath), c.Message)
		}
	}
	// Напоминание о квитанции при закрытии запроса (квитанция — тоже сообщение
	// протокола, её проверит этот же хук у получателя).
	if newSt == "resolved" || newSt == "rejected" || newSt == "cancelled" {
		if fm.From != "" {
			d.Notify = fmt.Sprintf("📬 inbox: статус %s → %s — положи квитанцию в inbox проекта %s",
				filepath.Base(absPath), newSt, fm.From)
		}
	}
	if d.Warn == "" && d.Notify == "" {
		return nil
	}
	return &d
}

// --- Bash-эвристика («Риски»: без ложных блоков) ---

// hookBashTokens — наивные shell-токены: split по пробелам, снятие кавычек и
// хвостовой пунктуации. Для эвристики достаточно; точный парсинг shell —
// rabbit hole, ложный deny хуже пропущенного warn.
func hookBashTokens(cmd string) []string {
	fields := strings.Fields(cmd)
	tokens := make([]string, 0, len(fields))
	for _, f := range fields {
		f = strings.Trim(f, "`\"'")
		f = strings.TrimRight(f, ";,()&|>")
		f = strings.TrimLeft(f, ">$(<")
		if f != "" {
			tokens = append(tokens, f)
		}
	}
	return tokens
}

func inboxAssessBash(cfg *tconfig.Config, hd *HookData) *inboxHookDecision {
	cmd, _ := hd.ToolInput.Raw["command"].(string)
	if cmd == "" || !strings.Contains(cmd, "inbox") {
		return nil
	}
	lower := strings.ToLower(cmd)
	tokens := hookBashTokens(cmd)

	// Пути-кандидаты: токены, резолвящиеся в чей-то inbox (относительные — от cwd)
	var lastCandPath, lastOwner string
	for _, t := range tokens {
		if !strings.Contains(t, "inbox") {
			continue
		}
		p := t
		if !filepath.IsAbs(p) && hd.Cwd != "" {
			p = filepath.Join(hd.Cwd, p)
		}
		if owner := inbox.OwnerForPath(cfg, p); owner != "" {
			lastCandPath, lastOwner = p, owner
		}
	}
	if lastCandPath == "" {
		return nil
	}

	// 1) Удаление inbox-файлов — deny, только если цель rm резолвится в
	// inbox (: rm /tmp/x при упоминании inbox рядом — не повод
	// блокировать всю команду).
	var removed []string
	for _, t := range removalTargets(cmd) {
		p := t
		if !filepath.IsAbs(p) && hd.Cwd != "" {
			p = filepath.Join(hd.Cwd, p)
		}
		if inbox.OwnerForPath(cfg, p) != "" {
			removed = append(removed, p)
		}
	}
	if len(removed) > 0 {
		return &inboxHookDecision{Deny: fmt.Sprintf(
			"inbox-контракт: удаление inbox-файлов запрещено (архивируй в inbox/archive/, имя сохраняется для ссылок): %s",
			strings.Join(removed, ", "))}
	}

	// 2) cp/mv с назначением в inbox: источник читаем → валидируем его
	// содержимое под именем назначения (это и есть контрактный путь записи
	// tmp+mv из скилла interproj). Перемещение ВНУТРИ одного inbox
	// (архивация) содержимого не меняет — пропускаем. Источник не читаем → warn.
	first := strings.Fields(lower)[0]
	if first == "cp" || first == "mv" {
		fields := strings.Fields(cmd)
		if len(fields) >= 2 {
			src := fields[len(fields)-2]
			if !filepath.IsAbs(src) && hd.Cwd != "" {
				src = filepath.Join(hd.Cwd, src)
			}
			if first == "mv" && inbox.OwnerForPath(cfg, src) == lastOwner {
				return nil // чистое перемещение внутри одного inbox (архивация)
			}
			if srcData, err := os.ReadFile(src); err == nil {
				//: та же объединённая валидация (vault-core +
				// реестр), что и у Write/Edit — контрактный путь tmp+mv.
				denyText, _ := inboxValidateCombined(cfg, lastCandPath,
					string(srcData), inbox.WriterProject(cfg, hd.Cwd), lastOwner)
				if denyText != "" {
					return &inboxHookDecision{Deny: fmt.Sprintf(
						"inbox-контракт (vault-core check): mv/cp в %s заблокирован: %s — исправь файл и повтори",
						lastCandPath, denyText)}
				}
				return nil
			}
		}
		return &inboxHookDecision{Warn: fmt.Sprintf(
			"⚠️ inbox: mv/cp в inbox (%s) мимо проверки содержимого — сверь файл с контрактом",
			filepath.Base(lastCandPath))}
	}

	// 3) Всё остальное с inbox-упоминанием (echo >, heredoc, tee, …) — warn:
	// содержимое из shell-команды уверенно не извлекается, блокировать нельзя.
	return &inboxHookDecision{Warn: fmt.Sprintf(
		"⚠️ inbox: запись в inbox через Bash (%s) не провалидирована — используй Write или tmp+mv, сверь контракт",
		lastCandPath)}
}
