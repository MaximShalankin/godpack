// budget.go — проводка дневных бюджетов токенов (A): трекер
// internal/budget живёт в usage-воркере listener'а; здесь — исполнение
// решений (уведомление в топик/личку, аудит eventlog, degrade через
// withConfigUpdate) и строки остатка для /tokens и `godpack tokens`.
//
// Политика и счётчики — в internal/budget; block и gateway-счётчики —
// 196B. Direct-бэкенды получают только post-hoc warn/degrade (см.
// docs/usage.md).
package main

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/MaximShalankin/godpack/internal/budget"
	"github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/eventlog"
	"github.com/MaximShalankin/godpack/internal/usage"
)

// budgetTracker — единственный экземпляр listener'а; создаётся в
// startUsageWorker до старта цикла (backfill дня — до первых Add).
var budgetTracker *budget.Tracker

// startBudgetTracker поднимает трекер бюджетов. Конфиг читается через
// currentConfig на каждой проверке — live-reload подхватывается.
// После NewTracker — Recheck: кап, превышенный пока listener лежал,
// уведомляет сразу, а не с первой новой записи (196B-fix).
func startBudgetTracker() {
	cfgFn := func() config.BudgetsConfig {
		if cfg := currentConfig(); cfg != nil {
			return cfg.Budgets
		}
		return config.BudgetsConfig{}
	}
	budget.WarnOnConfigIssues(cfgFn(), logDebug)
	tr := budget.NewTracker(cfgFn, usage.Dir(), time.Now)
	tr.Logf = logDebug
	budgetTracker = tr
	if decisions := tr.Recheck(); len(decisions) > 0 {
		if cfg := currentConfig(); cfg != nil {
			for _, d := range decisions {
				budgetExecute(cfg, d)
			}
		}
	}
}

// budgetAfterAppend вызывается usage-воркером после реальной дозаписи
// дневных записей (design 196A: точка проверки — после дописывания).
func budgetAfterAppend(recs []usage.Record) {
	if budgetTracker == nil || len(recs) == 0 {
		return
	}
	decisions := budgetTracker.Add(recs...)
	cfg := currentConfig()
	if cfg == nil && len(decisions) == 0 {
		return
	}
	if cfg != nil {
		for _, d := range decisions {
			budgetExecute(cfg, d)
		}
		budgetRestoreReminders(cfg)
	}
}

// budgetRestoreReminders — напоминания о неоткаченных degrade (196B-fix):
// по записям прошлых дней, чьи сессии до сих пор на дешёвом backend'е,
// одно уведомление владельцу. Авто-restore НЕ делается.
//
// stillOn: если запись несёт Sessions (сессии, реально
// переключённые degrade), напоминаем только когда ХОТЯ БЫ ОДНА из них до
// сих пор на ToBackend — предсуществующая «чужая» сессия на том backend'е
// ложного напоминания не даёт. Записи без Sessions (legacy-state) —
// прежний приблизительный предикат.
func budgetRestoreReminders(cfg *Config) {
	if budgetTracker == nil {
		return
	}
	effectiveBackend := func(info *SessionInfo) string {
		if info.Backend == "" {
			return cfg.DefaultBackend
		}
		return info.Backend
	}
	stillOn := func(r budget.DegradeRecord) bool {
		if len(r.Sessions) > 0 {
			for _, name := range r.Sessions {
				info := cfg.Sessions[name]
				if info != nil && effectiveBackend(info) == r.ToBackend {
					return true
				}
			}
			return false
		}
		switch r.Scope {
		case budget.ScopeProject:
			info := cfg.Sessions[r.Key]
			return info != nil && info.Backend == r.ToBackend
		case budget.ScopeBackend:
			for _, info := range cfg.Sessions {
				if info == nil {
					continue
				}
				if effectiveBackend(info) == r.ToBackend {
					return true
				}
			}
		}
		return false
	}
	for _, r := range budgetTracker.RestoreReminders(stillOn) {
		text := fmt.Sprintf("♻️ Бюджет: вчера degrade %s %s → backend %s, до сих пор на нём. Restore: /backend или budgets в конфиге godpack.",
			r.Scope, r.Key, r.ToBackend)
		if err := sendNotify(cfg, cfg.ChatID, 0, text); err != nil {
			logDebug("budget: restore notify %s %s: %v", r.Scope, r.Key, err)
		}
		logDebug("budget: restore reminder %s %s → %s", r.Scope, r.Key, r.ToBackend)
	}
}

// budgetExecute исполняет одно решение: degrade (если нужен) →
// уведомление → аудит. Ошибки не валят воркер: бюджет — мягкий контур.
func budgetExecute(cfg *Config, d budget.Decision) {
	var changed []string
	if d.Kind == budget.KindDegrade {
		changed = budgetApplyDegrade(d)
		//: запись о degrade — в точке исполнения, с именами
		// реально переключённых сессий (их знает исполнитель, не трекер).
		//: переключать было нечего (changed пуст) → записи нет:
		// запись без Sessions на следующий день шла бы по приблизительному
		// stillOn и давала ложное restore-напоминание.
		if budgetTracker != nil && len(changed) > 0 {
			budgetTracker.RecordDegrade(d.Scope, d.Key, d.DegradeTo, changed)
		}
	}
	text := budgetDecisionText(cfg, d, changed)
	chatID, threadID := budgetNotifyTarget(cfg, d)
	if err := sendNotify(cfg, chatID, threadID, text); err != nil {
		logDebug("budget: notify %s %s:%s: %v", d.Kind, d.Scope, d.Key, err)
	}
	budgetAudit(cfg, d)
	logDebug("budget: %s %s:%s total=%d cap=%d changed=%v", d.Kind, d.Scope, d.Key, d.Total, d.Cap, changed)
}

// budgetNotifyTarget — адресация уведомления (design 196A): топик
// проекта, если он есть; иначе личка владельца. Backend/fleet-скоупы
// всегда идут владельцу — единого проекта у них нет.
func budgetNotifyTarget(cfg *Config, d budget.Decision) (chatID, threadID int64) {
	if d.Scope == budget.ScopeProject {
		if info := cfg.Sessions[d.Key]; info != nil && info.TopicID != 0 {
			return cfg.GroupID, info.TopicID
		}
	}
	return cfg.ChatID, 0
}

// budgetDecisionText — текст уведомления. Для degrade явно сказано, что
// перезапуск не форсируется (design 196A).
func budgetDecisionText(cfg *Config, d budget.Decision, changed []string) string {
	scopeName := d.Key
	switch d.Scope {
	case budget.ScopeProject:
		scopeName = "проект " + d.Key
	case budget.ScopeBackend:
		scopeName = "backend " + d.Key
	case budget.ScopeFleet:
		scopeName = "флот (все проекты)"
	}
	used, capStr := usage.HumanTokens(d.Total), usage.HumanTokens(d.Cap)
	if d.Kind == budget.KindDegrade {
		var b strings.Builder
		fmt.Fprintf(&b, "🔻 Бюджет: %s израсходовал %s из %s токенов за сегодня.", scopeName, used, capStr)
		if len(changed) > 0 {
			fmt.Fprintf(&b, "\nBackend переключён на %s: %s.", d.DegradeTo, budgetSessionList(changed))
		} else {
			fmt.Fprintf(&b, "\nПереключать нечего: сессии скоупа уже на %s (или их нет).", d.DegradeTo)
		}
		b.WriteString("\nПереключение вступает в силу при рестарте сессии или новом контексте — принудительного перезапуска нет.")
		return b.String()
	}
	if d.Reason != "" {
		return fmt.Sprintf("⚠️ Бюджет: %s израсходовал %s из %s токенов за сегодня (кап превышен).\n%s.",
			scopeName, used, capStr, d.Reason)
	}
	return fmt.Sprintf("⚠️ Бюджет: %s израсходовал %s из %s токенов за сегодня (кап превышен).\n"+
		"Действие: warn (один раз в день на скоуп). Настройка: budgets в конфиге godpack, смена backend — /backend.",
		scopeName, used, capStr)
}

// budgetSessionList — до 5 имён, дальше «и ещё N».
func budgetSessionList(names []string) string {
	if len(names) <= 5 {
		return strings.Join(names, ", ")
	}
	return fmt.Sprintf("%s и ещё %d", strings.Join(names[:5], ", "), len(names)-5)
}

// budgetApplyDegrade переключает backend сессий скоупа на DegradeTo
// через withConfigUpdate. Перезапуск сессий НЕ форсируется (design
// 196A). Возвращает имена реально изменённых сессий (отсортированные);
// если менять нечего, конфиг не переписывается.
func budgetApplyDegrade(d budget.Decision) []string {
	if d.DegradeTo == "" {
		return nil
	}
	cfg := currentConfig()
	if cfg == nil {
		return nil
	}
	var candidates []string
	for name, info := range cfg.Sessions {
		if info == nil || !budgetSessionInScope(cfg, name, info, d) {
			continue
		}
		if info.Backend != d.DegradeTo {
			candidates = append(candidates, name)
		}
	}
	if len(candidates) == 0 {
		return nil
	}
	sort.Strings(candidates)
	changed := map[string]bool{}
	err := withConfigUpdate(func(c *Config) error {
		for _, name := range candidates {
			info := c.Sessions[name]
			if info == nil || info.Backend == d.DegradeTo {
				continue
			}
			if !budgetSessionInScope(c, name, info, d) {
				continue
			}
			info.Backend = d.DegradeTo
			changed[name] = true
		}
		return nil
	})
	if err != nil {
		logDebug("budget: degrade config update: %v", err)
		return nil
	}
	out := make([]string, 0, len(changed))
	for name := range changed {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// budgetSessionInScope — входит ли сессия в скоуп решения. Для backend
// учитывается эффективный backend (пустой Backend = default_backend) —
// так же, как usage-учёт приписывает записи backend'у.
func budgetSessionInScope(cfg *Config, name string, info *SessionInfo, d budget.Decision) bool {
	switch d.Scope {
	case budget.ScopeProject:
		return name == d.Key
	case budget.ScopeBackend:
		backend := info.Backend
		if backend == "" {
			backend = cfg.DefaultBackend
		}
		return backend == d.Key
	case budget.ScopeFleet:
		return true
	}
	return false
}

// budgetAudit — персистентный аудит решения: verdict=warn|
// degrade, скоуп и суммы — в имени действия (ActionFields не несёт
// произвольных meta).
func budgetAudit(cfg *Config, d budget.Decision) {
	lg, err := eventlog.Default()
	if err != nil {
		logDebug("budget: audit log: %v", err)
		return
	}
	session := ""
	if d.Scope == budget.ScopeProject && cfg.Sessions[d.Key] != nil {
		session = d.Key
	}
	action := fmt.Sprintf("budget:%s %s:%s %s/%s", d.Kind, d.Scope, d.Key,
		usage.HumanTokens(d.Total), usage.HumanTokens(d.Cap))
	if d.Reason != "" {
		action += " — " + d.Reason
	}
	if _, err := lg.AppendAction(eventlog.Source("budget"), session, eventlog.ActionFields{
		Action:  action,
		OK:      true,
		Verdict: d.Kind,
		Actor:   eventlog.SystemActor("budget"),
	}); err != nil {
		logDebug("budget: audit append: %v", err)
	}
}

// budgetStatuses — состояние капов для отображения (/tokens, CLI, JSON).
// Капы дневные, поэтому при окне != today считаем по сегодняшним файлам
// отдельно. nil — бюджеты выключены или не настроены.
func budgetStatuses(cfg *Config, window string, items []usage.Aggregate) []budget.Status {
	if cfg == nil || !cfg.Budgets.Enabled {
		return nil
	}
	if window != "today" {
		rep, err := usage.BuildReport(usage.Dir(), "today", time.Now())
		if err != nil {
			return nil
		}
		items = rep.Items
	}
	return budget.Evaluate(cfg.Budgets, items)
}

// budgetStatusBlock — текстовый блок остатков бюджета; пустая строка —
// бюджеты выключены или не настроены.
func budgetStatusBlock(cfg *Config, window string, items []usage.Aggregate) string {
	return budget.FormatStatuses(budgetStatuses(cfg, window, items))
}
