package budget

// budget_test.go —A/196B-fix: все скоупы независимо (самый
// строгий превысивший), day_tokens<=0 не освобождает от вышестоящих,
// warn один раз в день на скоуп, degrade-маркер и loop-guard,
// fleet-degrade → warn, Recheck после backfill, restore-напоминания,
// персистентность маркеров (v схемы), rollover, Evaluate/FormatStatuses.

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/usage"
)

var budgetDay = time.Date(2026, 11, 26, 12, 0, 0, 0, time.Local)

func rec(project, backend string, total int64) usage.Record {
	return usage.Record{TS: budgetDay, Project: project, Backend: backend, In: total}
}

func cfgFn(c config.BudgetsConfig) func() config.BudgetsConfig {
	return func() config.BudgetsConfig { return c }
}

func newTestTracker(t *testing.T, c config.BudgetsConfig, dir string) *Tracker {
	t.Helper()
	return NewTracker(cfgFn(c), dir, func() time.Time { return budgetDay })
}

func TestAllScopesCheckedIndependently(t *testing.T) {
	dir := t.TempDir()
	cfg := config.BudgetsConfig{
		Enabled:  true,
		Defaults: config.BudgetScope{DayTokens: 100, Action: "warn"},
		Backends: map[string]config.BudgetScope{"ds": {DayTokens: 200, Action: "warn"}},
		Projects: map[string]config.BudgetScope{"big": {DayTokens: 300, Action: "warn"}},
	}
	tr := newTestTracker(t, cfg, dir)

	// 196B-fix: проектный кап НЕ затеняет backend/fleet — превышены все
	// три скоупа, по одному warn на каждый.
	ds := tr.Add(rec("big", "ds", 300))
	if len(ds) != 3 {
		t.Fatalf("все применимые скоупы: %+v", ds)
	}
	for i, want := range []string{ScopeProject + ":big", ScopeBackend + ":ds", ScopeFleet + ":all"} {
		if got := ds[i].Scope + ":" + ds[i].Key; got != want || ds[i].Kind != KindWarn {
			t.Fatalf("скоуп %d: %+v (ждали %s)", i, ds[i], want)
		}
	}

	// Маркеры «раз в день на скоуп» стоят: новые записи тех же скоупов
	// молчат, пока счётчики растут.
	if ds = tr.Add(rec("other", "ds", 10)); len(ds) != 0 {
		t.Fatalf("повторные срабатывания тех же скоупов: %+v", ds)
	}
	if got := tr.Totals(ScopeFleet, "all"); got != 310 {
		t.Fatalf("fleet total=%d", got)
	}
}

func TestFleetScopeForPairWithoutOwnCaps(t *testing.T) {
	dir := t.TempDir()
	cfg := config.BudgetsConfig{
		Enabled:  true,
		Defaults: config.BudgetScope{DayTokens: 100, Action: "warn"},
	}
	tr := newTestTracker(t, cfg, dir)
	ds := tr.Add(rec("third", "glm", 5))
	if len(ds) != 0 {
		t.Fatalf("до капа решений нет: %+v", ds)
	}
	ds = tr.Add(rec("third", "glm", 95))
	if len(ds) != 1 || ds[0].Scope != ScopeFleet || ds[0].Key != "all" || ds[0].Total != 100 {
		t.Fatalf("fleet scope: %+v", ds)
	}
}

func TestDegradeStrictestWins(t *testing.T) {
	dir := t.TempDir()
	cfg := config.BudgetsConfig{
		Enabled:  true,
		Defaults: config.BudgetScope{DayTokens: 100},
		Backends: map[string]config.BudgetScope{"ds": {DayTokens: 50, Action: "degrade", DegradeTo: "cheap"}},
		Projects: map[string]config.BudgetScope{"big": {DayTokens: 1000, Action: "warn"}},
	}
	tr := newTestTracker(t, cfg, dir)
	// Превышены project (warn), backend (degrade) и fleet (warn) —
	// решение по самому строгому: только degrade.
	ds := tr.Add(rec("big", "ds", 1000))
	if len(ds) != 1 || ds[0].Kind != KindDegrade || ds[0].Scope != ScopeBackend || ds[0].DegradeTo != "cheap" {
		t.Fatalf("degrade > warn: %+v", ds)
	}
}

// : warn, подавленный degrade в том же Add, НЕ сжигает дневной
// маркер — уведомление обязано дойти позже (check чистый, маркеры
// ставятся только пережившим strictest решениям).
func TestWarnSuppressedByDegradeIsNotConsumed(t *testing.T) {
	dir := t.TempDir()
	cfg := config.BudgetsConfig{
		Enabled:  true,
		Backends: map[string]config.BudgetScope{"ds": {DayTokens: 50, Action: "degrade", DegradeTo: "cheap"}},
		Projects: map[string]config.BudgetScope{"big": {DayTokens: 100, Action: "warn"}},
	}
	tr := newTestTracker(t, cfg, dir)

	// Один Add: project warn + backend degrade — выдаётся только degrade.
	ds := tr.Add(rec("big", "ds", 200))
	if len(ds) != 1 || ds[0].Kind != KindDegrade || ds[0].Scope != ScopeBackend {
		t.Fatalf("strictest: %+v", ds)
	}
	// Маркер подавленного warn НЕ проставлен (ни в памяти, ни в state).
	if _, ok := tr.warned["project:big"]; ok {
		t.Fatalf("warn-маркер сгорел без уведомления: warned=%v", tr.warned)
	}
	data, err := os.ReadFile(filepath.Join(dir, "budget_state.json"))
	if err != nil {
		t.Fatal(err)
	}
	var st trackerState
	if err := json.Unmarshal(data, &st); err != nil {
		t.Fatal(err)
	}
	if _, ok := st.Warned["project:big"]; ok {
		t.Fatalf("warn-маркер персистнут без уведомления: %s", data)
	}
	if !st.Degraded["backend:ds"] {
		t.Fatalf("degrade-маркер обязан стоять: %s", data)
	}

	// Следующий Add: degrade уже отмаркирован и молчит, warn выходит.
	ds = tr.Add(rec("big", "ds", 10))
	if len(ds) != 1 || ds[0].Kind != KindWarn || ds[0].Scope != ScopeProject || ds[0].Key != "big" || ds[0].Total != 210 {
		t.Fatalf("подавленный warn обязан дойти: %+v", ds)
	}
	// И дальше — молчок (маркер теперь стоит).
	if ds = tr.Add(rec("big", "ds", 10)); len(ds) != 0 {
		t.Fatalf("повтор warn: %+v", ds)
	}
}

func TestZeroCapDoesNotExemptFromUpperScopes(t *testing.T) {
	dir := t.TempDir()
	cfg := config.BudgetsConfig{
		Enabled:  true,
		Defaults: config.BudgetScope{DayTokens: 100},
		Projects: map[string]config.BudgetScope{"free": {DayTokens: 0}},
	}
	tr := newTestTracker(t, cfg, dir)
	// 196B-fix: day_tokens<=0 = «на этом скоупе капа нет», но fleet-кап
	// продолжает действовать (196A ошибочно освобождал).
	ds := tr.Add(rec("free", "glm", 1_000_000))
	if len(ds) != 1 || ds[0].Scope != ScopeFleet || ds[0].Total != 1_000_000 {
		t.Fatalf("0 не освобождает от fleet: %+v", ds)
	}
}

func TestWarnOncePerDayPerScope(t *testing.T) {
	dir := t.TempDir()
	cfg := config.BudgetsConfig{
		Enabled:  true,
		Projects: map[string]config.BudgetScope{"p": {DayTokens: 1000, Action: "warn"}},
	}
	tr := newTestTracker(t, cfg, dir)

	if ds := tr.Add(rec("p", "glm", 999)); len(ds) != 0 {
		t.Fatalf("до капа решений нет: %+v", ds)
	}
	ds := tr.Add(rec("p", "glm", 1))
	if len(ds) != 1 || ds[0].Kind != KindWarn || ds[0].Total != 1000 || ds[0].Cap != 1000 {
		t.Fatalf("первый warn: %+v", ds)
	}
	// 196B-fix: лестницы +20% больше нет — один warn в день на скоуп.
	if ds = tr.Add(rec("p", "glm", 500)); len(ds) != 0 {
		t.Fatalf("повтор warn в тот же день: %+v", ds)
	}
}

func TestDegradeOncePerDayAndScope(t *testing.T) {
	dir := t.TempDir()
	cfg := config.BudgetsConfig{
		Enabled:  true,
		Backends: map[string]config.BudgetScope{"ds": {DayTokens: 100, Action: "degrade", DegradeTo: "glm"}},
	}
	tr := newTestTracker(t, cfg, dir)
	ds := tr.Add(rec("a", "ds", 150))
	if len(ds) != 1 || ds[0].Kind != KindDegrade || ds[0].DegradeTo != "glm" || ds[0].Scope != ScopeBackend {
		t.Fatalf("degrade: %+v", ds)
	}
	// Повторное превышение в тот же день — без новых решений.
	if ds = tr.Add(rec("b", "ds", 500)); len(ds) != 0 {
		t.Fatalf("degrade обязан сработать один раз: %+v", ds)
	}
}

func TestDegradeWithoutTargetFallsBackToWarn(t *testing.T) {
	dir := t.TempDir()
	cfg := config.BudgetsConfig{
		Enabled:  true,
		Backends: map[string]config.BudgetScope{"ds": {DayTokens: 100, Action: "degrade"}},
	}
	tr := newTestTracker(t, cfg, dir)
	ds := tr.Add(rec("a", "ds", 150))
	if len(ds) != 1 || ds[0].Kind != KindWarn {
		t.Fatalf("degrade без degrade_to = warn: %+v", ds)
	}
}

func TestMarkersPersistAcrossRestart(t *testing.T) {
	dir := t.TempDir()
	cfg := config.BudgetsConfig{
		Enabled:  true,
		Projects: map[string]config.BudgetScope{"p": {DayTokens: 1000}},
	}
	// Рабочий цикл: воркер пишет записи в дневной файл И кормит трекер.
	writeAndAdd := func(tr *Tracker, r usage.Record) []Decision {
		t.Helper()
		if err := usage.AppendTo(dir, r); err != nil {
			t.Fatal(err)
		}
		return tr.Add(r)
	}
	tr1 := newTestTracker(t, cfg, dir)
	if ds := writeAndAdd(tr1, rec("p", "glm", 1000)); len(ds) != 1 {
		t.Fatalf("warn до рестарта: %+v", ds)
	}

	// «Рестарт listener'а»: новый трекер, backfill из файла + маркеры из state.
	tr2 := newTestTracker(t, cfg, dir)
	if got := tr2.Totals(ScopeProject, "p"); got != 1000 {
		t.Fatalf("backfill total=%d", got)
	}
	if ds := writeAndAdd(tr2, rec("p", "glm", 50)); len(ds) != 0 {
		t.Fatalf("маркер обязан пережить рестарт: %+v", ds)
	}
	// 196B-fix: повтора «+20%» больше нет — warn один раз в день.
	if ds := writeAndAdd(tr2, rec("p", "glm", 150)); len(ds) != 0 {
		t.Fatalf("повтор warn после рестарта: %+v", ds)
	}
}

func TestDayRolloverResets(t *testing.T) {
	dir := t.TempDir()
	nowVal := budgetDay
	cfg := config.BudgetsConfig{
		Enabled:  true,
		Projects: map[string]config.BudgetScope{"p": {DayTokens: 100}},
	}
	tr := NewTracker(cfgFn(cfg), dir, func() time.Time { return nowVal })
	if ds := tr.Add(rec("p", "glm", 150)); len(ds) != 1 {
		t.Fatalf("warn день 1: %+v", ds)
	}
	nowVal = budgetDay.AddDate(0, 0, 1)
	next := rec("p", "glm", 30)
	next.TS = nowVal
	if ds := tr.Add(next); len(ds) != 0 {
		t.Fatalf("новый день — счётчики с нуля: %+v", ds)
	}
	if got := tr.Totals(ScopeProject, "p"); got != 30 {
		t.Fatalf("rollover total=%d", got)
	}
	// Маркеры тоже сброшены: повторное превышение в новый день — новый warn.
	big := rec("p", "glm", 100)
	big.TS = nowVal
	if ds := tr.Add(big); len(ds) != 1 {
		t.Fatalf("warn в новый день: %+v", ds)
	}
}

func TestForeignDayRecordsNotCounted(t *testing.T) {
	dir := t.TempDir()
	cfg := config.BudgetsConfig{
		Enabled:  true,
		Projects: map[string]config.BudgetScope{"p": {DayTokens: 100}},
	}
	tr := newTestTracker(t, cfg, dir)
	old := rec("p", "glm", 500)
	old.TS = budgetDay.AddDate(0, 0, -1) // поздний Stop-скан пишет вчерашний файл
	if ds := tr.Add(old); len(ds) != 0 {
		t.Fatalf("вчерашние записи вне сегодняшнего бюджета: %+v", ds)
	}
	if got := tr.Totals(ScopeProject, "p"); got != 0 {
		t.Fatalf("total=%d", got)
	}
}

func TestDisabledCountsButDoesNotAct(t *testing.T) {
	dir := t.TempDir()
	enabled := false
	cfg := config.BudgetsConfig{
		Projects: map[string]config.BudgetScope{"p": {DayTokens: 100}},
	}
	tr := NewTracker(func() config.BudgetsConfig {
		cfg.Enabled = enabled
		return cfg
	}, dir, func() time.Time { return budgetDay })

	if ds := tr.Add(rec("p", "glm", 500)); len(ds) != 0 {
		t.Fatalf("выключено — решений нет: %+v", ds)
	}
	if got := tr.Totals(ScopeProject, "p"); got != 500 {
		t.Fatalf("выключено — учёт продолжается: %d", got)
	}
	// Включение mid-day видит полные суммы: следующая запись сразу warn.
	enabled = true
	ds := tr.Add(rec("p", "glm", 1))
	if len(ds) != 1 || ds[0].Total != 501 {
		t.Fatalf("enable mid-day: %+v", ds)
	}
}

func TestBackfillFromDayFile(t *testing.T) {
	dir := t.TempDir()
	for _, r := range []usage.Record{rec("a", "ds", 100), rec("a", "ds", 50), rec("b", "glm", 7)} {
		if err := usage.AppendTo(dir, r); err != nil {
			t.Fatal(err)
		}
	}
	// Запись вчерашнего дня в backfill сегодняшнего не попадает.
	old := rec("a", "ds", 9999)
	old.TS = budgetDay.AddDate(0, 0, -1)
	if err := usage.AppendTo(dir, old); err != nil {
		t.Fatal(err)
	}
	cfg := config.BudgetsConfig{
		Enabled:  true,
		Projects: map[string]config.BudgetScope{"a": {DayTokens: 1000}},
	}
	tr := newTestTracker(t, cfg, dir)
	if got := tr.Totals(ScopeProject, "a"); got != 150 {
		t.Fatalf("project backfill=%d", got)
	}
	if got := tr.Totals(ScopeBackend, "ds"); got != 150 {
		t.Fatalf("backend backfill=%d", got)
	}
	if got := tr.Totals(ScopeFleet, "all"); got != 157 {
		t.Fatalf("fleet backfill=%d", got)
	}
	// Кап 1000, backfill 150: добиваем до превышения одной записью.
	ds := tr.Add(rec("a", "ds", 900))
	if len(ds) != 1 || ds[0].Total != 1050 {
		t.Fatalf("warn поверх backfill: %+v", ds)
	}
}

func TestEvaluateAndFormatStatuses(t *testing.T) {
	cfg := config.BudgetsConfig{
		Enabled:  true,
		Defaults: config.BudgetScope{DayTokens: 10_000},
		Backends: map[string]config.BudgetScope{"ds": {DayTokens: 500, Action: "degrade", DegradeTo: "glm"}},
		Projects: map[string]config.BudgetScope{"a": {DayTokens: 1000}},
	}
	items := []usage.Aggregate{
		{Project: "a", Backend: "ds", In: 100, Out: 50},
		{Project: "b", Backend: "glm", In: 200},
	}
	st := Evaluate(cfg, items)
	if len(st) != 3 {
		t.Fatalf("statuses=%+v", st)
	}
	// Порядок: проекты, backend'ы, флот.
	if st[0].Scope != ScopeProject || st[0].Key != "a" || st[0].Used != 150 || st[0].Remaining != 850 || st[0].Action != "warn" {
		t.Fatalf("project status: %+v", st[0])
	}
	if st[1].Scope != ScopeBackend || st[1].Used != 150 || st[1].Action != "degrade" || st[1].DegradeTo != "glm" {
		t.Fatalf("backend status: %+v", st[1])
	}
	if st[2].Scope != ScopeFleet || st[2].Used != 350 || st[2].Remaining != 9650 {
		t.Fatalf("fleet status: %+v", st[2])
	}

	text := FormatStatuses(st)
	for _, want := range []string{"бюджеты", "project a", "150", "остаток 850", "degrade→glm"} {
		if !strings.Contains(text, want) {
			t.Fatalf("формат без %q:\n%s", want, text)
		}
	}

	// Превышение: отрицательный остаток печатается как «превышен на».
	over := FormatStatuses([]Status{{Scope: ScopeProject, Key: "x", Cap: 100, Used: 250, Remaining: -150, Action: "warn"}})
	if !strings.Contains(over, "превышен на 150") {
		t.Fatalf("превышение:\n%s", over)
	}

	if Evaluate(config.BudgetsConfig{Enabled: false}, items) != nil {
		t.Fatal("выключенные бюджеты — пустой Evaluate")
	}
	if FormatStatuses(nil) != "" {
		t.Fatal("пустой статус — пустая строка")
	}
}

// --- 196B-fix ---

func TestDegradeToExceededBackendRejected(t *testing.T) {
	dir := t.TempDir()
	cfg := config.BudgetsConfig{
		Enabled: true,
		Backends: map[string]config.BudgetScope{
			"ds":  {DayTokens: 100, Action: "degrade", DegradeTo: "glm"},
			"glm": {DayTokens: 50, Action: "warn"},
		},
	}
	tr := newTestTracker(t, cfg, dir)
	// glm уже превышен (60 > 50) — обычный warn по своему капу.
	if ds := tr.Add(rec("a", "glm", 60)); len(ds) != 1 || ds[0].Kind != KindWarn {
		t.Fatalf("glm warn: %+v", ds)
	}
	ds := tr.Add(rec("b", "ds", 150))
	if len(ds) != 1 || ds[0].Kind != KindWarn || ds[0].DegradeTo != "glm" || ds[0].Reason == "" {
		t.Fatalf("degrade на превышенный backend обязан отклоняться: %+v", ds)
	}
	if !strings.Contains(ds[0].Reason, "glm") {
		t.Fatalf("причина без имени цели: %q", ds[0].Reason)
	}
}

func TestFleetDegradeTreatedAsWarn(t *testing.T) {
	dir := t.TempDir()
	cfg := config.BudgetsConfig{
		Enabled:  true,
		Defaults: config.BudgetScope{DayTokens: 100, Action: "degrade", DegradeTo: "cheap"},
	}
	tr := newTestTracker(t, cfg, dir)
	ds := tr.Add(rec("a", "glm", 150))
	if len(ds) != 1 || ds[0].Kind != KindWarn || ds[0].Reason == "" {
		t.Fatalf("fleet-degrade = warn: %+v", ds)
	}
}

func TestRecheckAfterBackfill(t *testing.T) {
	dir := t.TempDir()
	// Кап превышен в дневном файле ещё до старта трекера (listener лежал).
	if err := usage.AppendTo(dir, rec("a", "ds", 150)); err != nil {
		t.Fatal(err)
	}
	cfg := config.BudgetsConfig{
		Enabled:  true,
		Projects: map[string]config.BudgetScope{"a": {DayTokens: 100}},
	}
	tr := newTestTracker(t, cfg, dir)
	ds := tr.Recheck()
	if len(ds) != 1 || ds[0].Kind != KindWarn || ds[0].Scope != ScopeProject || ds[0].Total != 150 {
		t.Fatalf("Recheck после backfill: %+v", ds)
	}
	// Повторный Recheck в тот же день молчит (маркер).
	if ds = tr.Recheck(); len(ds) != 0 {
		t.Fatalf("повтор Recheck: %+v", ds)
	}
	// Recheck без превышения — пусто.
	tr2 := newTestTracker(t, config.BudgetsConfig{
		Enabled:  true,
		Projects: map[string]config.BudgetScope{"a": {DayTokens: 1000}},
	}, dir)
	if ds := tr2.Recheck(); len(ds) != 0 {
		t.Fatalf("Recheck без превышения: %+v", ds)
	}
}

func TestRestoreReminderAfterDayRoll(t *testing.T) {
	dir := t.TempDir()
	nowVal := budgetDay
	cfg := config.BudgetsConfig{
		Enabled: true,
		Backends: map[string]config.BudgetScope{
			"ds": {DayTokens: 100, Action: "degrade", DegradeTo: "cheap"},
		},
	}
	tr := NewTracker(cfgFn(cfg), dir, func() time.Time { return nowVal })
	if ds := tr.Add(rec("a", "ds", 150)); len(ds) != 1 || ds[0].Kind != KindDegrade {
		t.Fatalf("degrade: %+v", ds)
	}
	//: запись о degrade создаёт исполнитель, не mark().
	tr.RecordDegrade(ScopeBackend, "ds", "cheap", []string{"a"})
	// Тот же день: напоминаний нет.
	if rs := tr.RestoreReminders(func(DegradeRecord) bool { return true }); len(rs) != 0 {
		t.Fatalf("напоминание в день срабатывания: %+v", rs)
	}
	// Новый день, проект до сих пор на cheap — одно напоминание, один раз.
	nowVal = budgetDay.AddDate(0, 0, 1)
	next := rec("a", "cheap", 10)
	next.TS = nowVal
	tr.Add(next)
	rs := tr.RestoreReminders(func(DegradeRecord) bool { return true })
	if len(rs) != 1 || rs[0].ToBackend != "cheap" || rs[0].Key != "ds" {
		t.Fatalf("restore reminder: %+v", rs)
	}
	if rs := tr.RestoreReminders(func(DegradeRecord) bool { return true }); len(rs) != 0 {
		t.Fatalf("второе напоминание: %+v", rs)
	}
	// Restore сделан — предикат false, напоминания нет.
	nowVal = budgetDay.AddDate(0, 0, 2)
	next2 := rec("a", "cheap", 10)
	next2.TS = nowVal
	tr.Add(next2)
	if rs := tr.RestoreReminders(func(DegradeRecord) bool { return false }); len(rs) != 0 {
		t.Fatalf("напоминание после restore: %+v", rs)
	}
}

// : рестарт listener'а на следующий день не должен терять
// кросс-дневную историю degrades (restore-напоминание обязано дойти).
func TestRestoreReminderSurvivesRestartNextDay(t *testing.T) {
	dir := t.TempDir()
	nowVal := budgetDay
	cfg := config.BudgetsConfig{
		Enabled: true,
		Backends: map[string]config.BudgetScope{
			"ds": {DayTokens: 100, Action: "degrade", DegradeTo: "cheap"},
		},
	}
	tr := NewTracker(cfgFn(cfg), dir, func() time.Time { return nowVal })
	if ds := tr.Add(rec("a", "ds", 150)); len(ds) != 1 || ds[0].Kind != KindDegrade {
		t.Fatalf("degrade: %+v", ds)
	}
	//: запись о degrade создаёт исполнитель, не mark().
	tr.RecordDegrade(ScopeBackend, "ds", "cheap", []string{"a"})
	// Рестарт уже на следующий день: top-level day в state — вчерашний.
	nowVal = budgetDay.AddDate(0, 0, 1)
	tr2 := NewTracker(cfgFn(cfg), dir, func() time.Time { return nowVal })
	rs := tr2.RestoreReminders(func(DegradeRecord) bool { return true })
	if len(rs) != 1 || rs[0].ToBackend != "cheap" {
		t.Fatalf("напоминание после рестарта на следующий день: %+v", rs)
	}
	// Персистед reminded: ещё один рестарт — повторного напоминания нет.
	tr3 := NewTracker(cfgFn(cfg), dir, func() time.Time { return nowVal })
	if rs := tr3.RestoreReminders(func(DegradeRecord) bool { return true }); len(rs) != 0 {
		t.Fatalf("второе напоминание после рестарта: %+v", rs)
	}
}

// : запись о degrade создаётся исполнителем (RecordDegrade) и
// несёт имена реально переключённых сессий; mark() запись не создаёт.
func TestRecordDegradeWithSessions(t *testing.T) {
	dir := t.TempDir()
	cfg := config.BudgetsConfig{
		Enabled: true,
		Backends: map[string]config.BudgetScope{
			"ds": {DayTokens: 100, Action: "degrade", DegradeTo: "cheap"},
		},
	}
	tr := newTestTracker(t, cfg, dir)
	if ds := tr.Add(rec("a", "ds", 150)); len(ds) != 1 || ds[0].Kind != KindDegrade {
		t.Fatalf("degrade: %+v", ds)
	}
	if len(tr.degrades) != 0 {
		t.Fatalf("запись до исполнения (mark не записывает): %+v", tr.degrades)
	}
	tr.RecordDegrade(ScopeBackend, "ds", "cheap", []string{"child-a", "child-b"})
	if len(tr.degrades) != 1 || len(tr.degrades[0].Sessions) != 2 || tr.degrades[0].Sessions[0] != "child-a" {
		t.Fatalf("запись с сессиями: %+v", tr.degrades)
	}
	// Персистится и переживает рестарт.
	tr2 := newTestTracker(t, cfg, dir)
	if len(tr2.degrades) != 1 || len(tr2.degrades[0].Sessions) != 2 {
		t.Fatalf("после рестарта: %+v", tr2.degrades)
	}
}

// : прунинг при persist — напомнённые записи и записи старше
// degradeKeepDays дней выбрасываются; непришедшее напоминание живёт
// минимум неделю (раньше недели не теряется).
func TestDegradePruning(t *testing.T) {
	dir := t.TempDir()
	nowVal := budgetDay
	cfg := config.BudgetsConfig{Enabled: true}
	tr := NewTracker(cfgFn(cfg), dir, func() time.Time { return nowVal })
	day := budgetDay.Format("2006-01-02")
	tr.degrades = []DegradeRecord{
		{Day: day, Scope: ScopeBackend, Key: "ds", ToBackend: "cheap", Reminded: true},                                // напомнён → прун
		{Day: day, Scope: ScopeBackend, Key: "glm", ToBackend: "cheap"},                                               // свежий, не напомнён → жив
		{Day: budgetDay.AddDate(0, 0, -8).Format("2006-01-02"), Scope: ScopeProject, Key: "old", ToBackend: "cheap"},  // старше недели → прун
		{Day: budgetDay.AddDate(0, 0, -7).Format("2006-01-02"), Scope: ScopeProject, Key: "week", ToBackend: "cheap"}, // ровно неделя → жив
	}
	tr.persist()
	kept := map[string]bool{}
	for _, r := range tr.degrades {
		kept[r.Key] = true
	}
	if len(kept) != 2 || !kept["glm"] || !kept["week"] {
		t.Fatalf("прунинг: %+v", kept)
	}
	// На диске то же: state не растёт.
	tr2 := NewTracker(cfgFn(cfg), dir, func() time.Time { return nowVal })
	if len(tr2.degrades) != 2 {
		t.Fatalf("персист прунинга: %+v", tr2.degrades)
	}
}

// : legacy-state (degrades без поля sessions) читается и даёт
// напоминание (приблизительный stillOn — за вызывающим, см. cmd/godpack).
func TestLegacyDegradeStateLoads(t *testing.T) {
	dir := t.TempDir()
	oldState := `{"day":"` + budgetDay.Format("2006-01-02") +
		`","degrades":[{"day":"2026-11-25","scope":"backend","key":"ds","to_backend":"cheap","at":"2026-11-25T12:00:00Z"}]}`
	if err := os.WriteFile(filepath.Join(dir, "budget_state.json"), []byte(oldState), 0o600); err != nil {
		t.Fatal(err)
	}
	tr := newTestTracker(t, config.BudgetsConfig{Enabled: true}, dir)
	if len(tr.degrades) != 1 || tr.degrades[0].Sessions != nil {
		t.Fatalf("legacy degrade: %+v", tr.degrades)
	}
	rs := tr.RestoreReminders(func(DegradeRecord) bool { return true })
	if len(rs) != 1 || rs[0].Key != "ds" {
		t.Fatalf("напоминание по legacy-записи: %+v", rs)
	}
}

func TestStateHasVersionAndOldStateLoads(t *testing.T) {
	dir := t.TempDir()
	cfg := config.BudgetsConfig{
		Enabled:  true,
		Projects: map[string]config.BudgetScope{"p": {DayTokens: 100}},
	}
	tr := newTestTracker(t, cfg, dir)
	if ds := tr.Add(rec("p", "glm", 150)); len(ds) != 1 {
		t.Fatalf("warn: %+v", ds)
	}
	data, err := os.ReadFile(filepath.Join(dir, "budget_state.json"))
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]any
	if json.Unmarshal(data, &raw) != nil {
		t.Fatal("state не json")
	}
	if v, ok := raw["v"].(float64); !ok || int(v) != 1 {
		t.Fatalf("state без v=1: %s", data)
	}

	// Старый state 196A (без v, сетка warn) читается: маркер работает.
	oldDir := t.TempDir()
	oldState := `{"day":"2026-11-26","warned":{"project:p":150}}`
	if err := os.WriteFile(filepath.Join(oldDir, "budget_state.json"), []byte(oldState), 0o600); err != nil {
		t.Fatal(err)
	}
	tr2 := newTestTracker(t, cfg, oldDir)
	if ds := tr2.Add(rec("p", "glm", 50)); len(ds) != 0 {
		t.Fatalf("старый маркер warn не прочитан: %+v", ds)
	}
}

func TestWarnOnConfigIssues(t *testing.T) {
	var lines []string
	logf := func(format string, args ...any) { lines = append(lines, fmt.Sprintf(format, args...)) }
	WarnOnConfigIssues(config.BudgetsConfig{
		Enabled:  true,
		Defaults: config.BudgetScope{DayTokens: 100, Action: "degrade"},
		Projects: map[string]config.BudgetScope{"free": {DayTokens: 0}},
		Backends: map[string]config.BudgetScope{"ds": {}},
	}, logf)
	joined := strings.Join(lines, "\n")
	for _, want := range []string{"projects.free", "backends.ds", "defaults action=degrade"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("нет предупреждения про %s:\n%s", want, joined)
		}
	}
	// Выключено — молчит.
	lines = nil
	WarnOnConfigIssues(config.BudgetsConfig{Projects: map[string]config.BudgetScope{"x": {}}}, logf)
	if len(lines) != 0 {
		t.Fatalf("выключено, но предупреждает: %v", lines)
	}
}
