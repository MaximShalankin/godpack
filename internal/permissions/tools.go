package permissions

// tools.go — политика инструментов агента: allow/deny/warn
// глобусы по имени tool (`mcp__<server>__<tool>`), вычисление вердикта
// для PreToolUse-гейта. Дефолт не меняется: пустая секция = всё разрешено.

import (
	"strings"

	"github.com/MaximShalankin/godpack/internal/config"
)

// ToolDecision — вердикт по инструменту.
type ToolDecision struct {
	Allowed bool
	Warn    bool // разрешено, но уведомить владельца
	Reason  string
	Source  string // default | project | session
	Matched bool   // сработало ли хоть одно правило (для аудита «по политике»)
}

// AllowTool оценивает вызов инструмента для проекта/сессии.
// Наследование child→mother — через projectPolicy (/P3).
// Порядок: session deny → project deny → session allow-лист →
// project allow-лист → warn-списки; пустые секции = allow (default).
func (p *Policy) AllowTool(project, session, tool string) ToolDecision {
	proj, base, ok := p.projectPolicy(project)
	if !ok || toolRulesEmpty(proj.Tools) && sessionRulesEmpty(proj, session, base) {
		return ToolDecision{Allowed: true, Source: "default"}
	}

	sessRules, _ := sessionToolRules(proj, session, base)

	// deny побеждает всё; сессия приоритетнее проекта.
	if matchAny(sessRules.Deny, tool) {
		return ToolDecision{Reason: "tool в deny сессии", Source: "session", Matched: true}
	}
	if matchAny(proj.Tools.Deny, tool) {
		return ToolDecision{Reason: "tool в deny проекта", Source: "project", Matched: true}
	}

	// allow-лист: непустой список сессии перекрывает проектный; если оба
	// пусты — ограничения нет.
	allow := sessRules.Allow
	allowSource := "session"
	if len(allow) == 0 {
		allow, allowSource = proj.Tools.Allow, "project"
	}
	if len(allow) > 0 && !matchAny(allow, tool) {
		return ToolDecision{Reason: "tool вне allow-листа", Source: allowSource, Matched: true}
	}

	// warn — разрешено с уведомлением.
	if matchAny(sessRules.Warn, tool) {
		return ToolDecision{Allowed: true, Warn: true, Reason: "tool в warn сессии", Source: "session", Matched: true}
	}
	if matchAny(proj.Tools.Warn, tool) {
		return ToolDecision{Allowed: true, Warn: true, Reason: "tool в warn проекта", Source: "project", Matched: true}
	}
	return ToolDecision{Allowed: true, Source: "policy"}
}

func toolRulesEmpty(t config.ToolPermissions) bool {
	return len(t.Allow)+len(t.Deny)+len(t.Warn) == 0
}

func sessionRulesEmpty(proj config.ProjectPermissions, session, base string) bool {
	r, _ := sessionToolRules(proj, session, base)
	return toolRulesEmpty(r)
}

// sessionToolRules — правила сессии с наследованием child→mother
// (base != "" → смотрим и базовую сессию).
func sessionToolRules(proj config.ProjectPermissions, session, base string) (config.ToolPermissions, bool) {
	if sp, ok := proj.Sessions[session]; ok {
		return sp.Tools, true
	}
	if base != "" {
		if sp, ok := proj.Sessions[base]; ok {
			return sp.Tools, true
		}
	}
	return config.ToolPermissions{}, false
}

// matchAny — простые глобусы: `*` матчит любой суффикс/префикс/середину.
// Намеренно без path.Match: в именах tools нет разделителей, классы
// символов и экранирование не нужны и не должны трактоваться особо.
func matchAny(globs []string, tool string) bool {
	for _, g := range globs {
		if toolGlobMatch(g, tool) {
			return true
		}
	}
	return false
}

func toolGlobMatch(glob, s string) bool {
	glob = strings.TrimSpace(glob)
	if glob == "" {
		return false
	}
	if glob == "*" {
		return true
	}
	parts := strings.Split(glob, "*")
	// нет звёзд — точное совпадение
	if len(parts) == 1 {
		return glob == s
	}
	pos := 0
	for i, part := range parts {
		if part == "" {
			continue
		}
		idx := strings.Index(s[pos:], part)
		if idx < 0 {
			return false
		}
		// первый сегмент без ведущей * обязан совпасть с началом строки
		if i == 0 && idx != 0 {
			return false
		}
		pos += idx + len(part)
	}
	// последний сегмент без хвостовой * обязан дойти до конца строки
	last := parts[len(parts)-1]
	if last != "" && !strings.HasSuffix(s, last) {
		return false
	}
	return true
}
