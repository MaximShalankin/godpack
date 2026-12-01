// tickets_gate.go — хук-гейт записи тикетов (порция 2):
// */tickets/ticket-*.md в проектах реестра → `vault-core check
// --kind ticket [--new]`. Встроенных проверок у тикетов не было —
// поэтому при недоступном валидаторе (фолбэк-контракт) просто
// пропускаем (предупреждение в debug-лог, не в топик — иначе 97
// проектов без vault-core спамили бы топики на каждую правку).
//
// Строго аддитивно: пути вне tickets/ и файлы вне серии ticket-NNN
// (backlog-записи вне контракта спеки) не затрагиваются.

package hooks

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	tconfig "github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/contracts"
)

var ticketFileRe = regexp.MustCompile(`^ticket-\d+.*\.md$`)

// ticketsCheck — шов для тестов (подмена вердикта vault-core).
var ticketsCheck = contracts.Check

// projectVaultChecker returns the relative path of a project-owned vault
// validator when present. Such projects keep their own status enums, and
// godpack's vault-core contract must not block writes they consider valid
// (/: plans, check_vault.sh).
func projectVaultChecker(cfg *tconfig.Config, project string) string {
	info := cfg.Sessions[project]
	if info == nil || info.Path == "" {
		return ""
	}
	for _, rel := range []string{"scripts/check_vault.sh", "check_vault.sh"} {
		if st, err := os.Stat(filepath.Join(info.Path, rel)); err == nil && !st.IsDir() {
			return rel
		}
	}
	return ""
}

// AssessTicketsHookEvent — оценка PreToolUse для tickets/ (экспорт —
// для тестов из main через hooks_shim, как AssessInboxHookEvent).
// nil — событие не касается контракта.
func AssessTicketsHookEvent(cfg *tconfig.Config, hd *HookData) *inboxHookDecision {
	if hd.HookEventName != "PreToolUse" {
		return nil
	}
	path, ok := hookToolTargetPath(hd)
	if !ok {
		return nil
	}
	absPath := path
	if !filepath.IsAbs(absPath) && hd.Cwd != "" {
		absPath = filepath.Join(hd.Cwd, absPath)
	}
	if !strings.Contains(filepath.ToSlash(absPath), "/tickets/") {
		return nil
	}
	if !ticketFileRe.MatchString(strings.ToLower(filepath.Base(absPath))) {
		return nil // tooling-backlog.md и пр. — вне контракта (спека)
	}
	project := contracts.ProjectForPath(cfg, absPath, "tickets")
	if project == "" {
		return nil // папка не принадлежит проекту реестра
	}
	content, ok := hookContentAfterToolCall(hd, absPath)
	if !ok {
		return nil // содержимое недоступно — пропускаем
	}
	_, statErr := os.Stat(absPath)
	isNew := os.IsNotExist(statErr)
	v := ticketsCheck("ticket", absPath, []byte(content), isNew)
	if v.Fallback {
		logDebug("tickets: валидатор недоступен (%s), запись пропущена без проверки", v.Reason)
		return nil
	}
	if len(v.Deny) > 0 {
		// Приоритет проектного валидатора: у plans и др. свой
		// check_vault.sh со своим enum статусов; vault-core не должен
		// блокировать запись, которую принимает проект.
		if checker := projectVaultChecker(cfg, project); checker != "" {
			logDebug("tickets: vault-core deny понижен (%s в приоритете): %s",
				checker, strings.Join(v.Deny, "; "))
			if hd.ToolName == "Write" {
				return &inboxHookDecision{Warn: fmt.Sprintf(
					"⚠️ tickets (%s): vault-core: %s. Проектный валидатор %s в приоритете — запись разрешена, прогони его сам",
					filepath.Base(absPath), strings.Join(v.Deny, "; "), checker)}
			}
			return nil
		}
		return &inboxHookDecision{Deny: fmt.Sprintf(
			"контракт тикетов (vault-core check): запись %s заблокирована: %s — исправь файл и повтори",
			absPath, strings.Join(v.Deny, "; "))}
	}
	// Warn — только для Write (как у inbox: иначе каждая правка статуса
	// повторяла бы одни и те же замечания).
	if hd.ToolName == "Write" && len(v.Warn) > 0 {
		return &inboxHookDecision{Warn: fmt.Sprintf("⚠️ tickets (%s): %s",
			filepath.Base(absPath), strings.Join(v.Warn, "; "))}
	}
	return nil
}

// assessTicketsGate — адаптер tickets-гейта к pre-tool pipeline
// : чистая оценка → gateVerdict; применение
// (аудит/deny/notify) — единый pipeline.
func assessTicketsGate(cfg *tconfig.Config, hd *HookData, _ string) *gateVerdict {
	d := AssessTicketsHookEvent(cfg, hd)
	if d == nil {
		return nil
	}
	v := &gateVerdict{Gate: "tickets", Verdict: "warn", Reason: d.Warn}
	if d.Deny != "" {
		v.Verdict, v.Reason = "deny", d.Deny
	}
	return v
}
