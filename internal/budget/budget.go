// Package budget — дневные бюджеты токенов (A): мягкие капы
// (warn/degrade) поверх учёта internal/usage. Политика — конфиг
// `budgets` (config.BudgetsConfig); здесь — разрешение скоупа, дневные
// счётчики и решения. Проводка (уведомления, аудит, смена backend) —
// в main (cmd/godpack/budget.go).
//
// Семантика (196B-fix, §Ревизия 196B):
// - скоупы: projects.<name>, backends.<name>, defaults (флот, сумма
// всех записей дня) — проверяются ВСЕ независимо, каждая политика
// по своему счётчику; решение по самому строгому превысившему
// (degrade > warn). Приоритет project>backend>fleet остаётся только
// для порядка в выдаче; day_tokens<=0 = «на этом скоупе капа нет»,
// вышестоящие скоупы продолжают действовать;
// - день — календарный, локальное время; счётчики ведутся по мере
// записей воркера, при старте — один backfill из дневного файла и
// Recheck по уже насчитанному;
// - warn — один раз в день на скоуп; degrade — один раз за день на
// скоуп; degrade на превышенный backend и fleet-degrade запрещены
// (обходятся warn'ом с причиной);
// - маркеры персистентны (<usage dir>/budget_state.json), чтобы
// рестарт listener'а не пересылал уведомления.
//
// Жёсткий block и счётчики на gateway — 196B; OpenCode вне учёта
// (ограничение 0.1 docs/usage.md).
package budget

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/usage"
)

// Скоупы политики.
const (
	ScopeProject = "project"
	ScopeBackend = "backend"
	ScopeFleet   = "fleet"
	// fleetKey — ключ флот-скоупа (defaults): сумма всех записей дня.
	fleetKey = "all"
)

// Виды решений.
const (
	KindWarn    = "warn"
	KindDegrade = "degrade"

	// stateVersion — версия схемы budget_state.json (-стиль);
	// чтение файла без v считается валидным (старая схема 196A).
	stateVersion = 1
)

// Decision — сработавшее правило бюджета; исполнение (уведомление,
// аудит, смена backend) — на вызывающей стороне.
type Decision struct {
	Kind      string `json:"kind"`  // warn | degrade
	Scope     string `json:"scope"` // project | backend | fleet
	Key       string `json:"key"`   // имя проекта/backend'а; "all" для fleet
	Total     int64  `json:"total"` // израсходовано за день на момент срабатывания
	Cap       int64  `json:"cap"`
	DegradeTo string `json:"degrade_to,omitempty"`
	// Reason — почему degrade заменён на warn (loop-guard, fleet-degrade);
	// попадает в уведомление и аудит.
	Reason string `json:"reason,omitempty"`
}

// applicablePolicies — все политики, применимые к паре (project, backend)
// (196B-fix): project-кап (если настроен), backend-кап, fleet-кап. Каждая
// проверяется независимо по своему счётчику.
func applicablePolicies(cfg config.BudgetsConfig, project, backend string) []scopePolicy {
	var out []scopePolicy
	if sc, exists := cfg.Projects[project]; exists && sc.DayTokens > 0 {
		out = append(out, scopePolicy{ScopeProject, project, sc})
	}
	if sc, exists := cfg.Backends[backend]; exists && sc.DayTokens > 0 {
		out = append(out, scopePolicy{ScopeBackend, backend, sc})
	}
	if cfg.Defaults.DayTokens > 0 {
		out = append(out, scopePolicy{ScopeFleet, fleetKey, cfg.Defaults})
	}
	return out
}

type scopePolicy struct {
	scope string
	key   string
	sc    config.BudgetScope
}

// WarnOnConfigIssues — предупреждения при загрузке конфига (196B-fix):
// day_tokens<=0 больше НЕ освобождает от вышестоящих капов, а
// fleet-degrade трактуется как warn. Вызывать на старте enforcement-точки.
func WarnOnConfigIssues(cfg config.BudgetsConfig, logf func(format string, args ...any)) {
	if !cfg.Enabled || logf == nil {
		return
	}
	for _, name := range sortedKeys(cfg.Projects) {
		if cfg.Projects[name].DayTokens <= 0 {
			logf("budget: projects.%s day_tokens<=0 — поведение изменилось (196B-fix): вышестоящие капы (backend/fleet) продолжают действовать", name)
		}
	}
	for _, name := range sortedKeys(cfg.Backends) {
		if cfg.Backends[name].DayTokens <= 0 {
			logf("budget: backends.%s day_tokens<=0 — поведение изменилось (196B-fix): вышестоящие капы (fleet) продолжают действовать", name)
		}
	}
	if cfg.Defaults.DayTokens > 0 && cfg.Defaults.Action == KindDegrade {
		logf("budget: defaults action=degrade запрещён (флот) — трактуется как warn")
	}
}

// Tracker — дневные счётчики и маркеры срабатываний. Один на listener;
// вызывается только из usage-воркера (однопоточно), мьютекса нет.
type Tracker struct {
	cfgFn func() config.BudgetsConfig
	dir   string // каталог usage-файлов (state + backfill)
	now   func() time.Time
	// Logf — необязательный лог (backfill-ошибки и т.п.); nil = молча.
	Logf func(format string, args ...any)

	day           string // текущий календарный день (локальный), YYYY-MM-DD
	projectTotals map[string]int64
	backendTotals map[string]int64
	fleetTotal    int64
	// warned — маркер «warn уже был» (день+скоуп); значение (total из
	// 196A-сетки +20%) сохранено для совместимости чтения старого state,
	// но семантика 196B-fix — только факт наличия ключа.
	warned   map[string]int64
	degraded map[string]bool // маркер "scope:key" → degrade уже сработал
	// degrades — история degrade-решений (для restore-уведомлений после
	// ролла дня); НЕ сбрасывается rollDay, но прунится (pruneDegrades):
	// напомнённые записи и записи старше degradeKeepDays дней выбрасываются
	// при persist — state не растёт бесконечно.
	degrades []DegradeRecord
}

// DegradeRecord — свершившийся degrade (196B-fix): персистится в state,
// чтобы после ролла дня напомнить владельцу о неоткаченном переключении.
// Sessions — имена сессий, реально переключённых этим
// degrade; их знает исполнитель (cmd/godpack/budget.go), поэтому запись
// создаётся RecordDegrade в точке исполнения, а не mark(). Записи без
// Sessions (legacy-state) трактуются вызывающим как прежний приблизительный
// stillOn («есть хоть одна сессия на ToBackend»).
type DegradeRecord struct {
	Day       string    `json:"day"` // день срабатывания, YYYY-MM-DD
	Scope     string    `json:"scope"`
	Key       string    `json:"key"` // проект или backend
	ToBackend string    `json:"to_backend"`
	At        time.Time `json:"at"`
	Reminded  bool      `json:"reminded,omitempty"`
	Sessions  []string  `json:"sessions,omitempty"`
}

// degradeKeepDays — сколько дней живёт запись degrade без напоминания
// : напоминания не теряются раньше недели, дальше запись
// считается устаревшей и выбрасывается при прунинге.
const degradeKeepDays = 7

// trackerState — персистентные маркеры (день+скоуп), чтобы рестарт
// listener'а не пересылал уведомления. Счётчики не хранятся: они
// восстанавливаются backfill'ом из дневного файла. V — версия схемы
// (stateVersion); файл без v (196A) читается как есть.
type trackerState struct {
	V        int              `json:"v,omitempty"`
	Day      string           `json:"day"`
	Warned   map[string]int64 `json:"warned,omitempty"`
	Degraded map[string]bool  `json:"degraded,omitempty"`
	Degrades []DegradeRecord  `json:"degrades,omitempty"`
}

// NewTracker создаёт трекер и делает backfill текущего дня из дневного
// файла dir/YYYY-MM-DD.jsonl (один раз; дальше счётчики ведутся по мере
// Add). Маркеры восстанавливаются из dir/budget_state.json, если он за
// сегодня. cfgFn вызывается на каждой проверке — live-reload конфига
// подхватывается без пересоздания трекера.
func NewTracker(cfgFn func() config.BudgetsConfig, dir string, now func() time.Time) *Tracker {
	if now == nil {
		now = time.Now
	}
	t := &Tracker{
		cfgFn:         cfgFn,
		dir:           dir,
		now:           now,
		projectTotals: map[string]int64{},
		backendTotals: map[string]int64{},
		warned:        map[string]int64{},
		degraded:      map[string]bool{},
	}
	t.day = now().Local().Format("2006-01-02")
	t.loadState()
	t.backfill()
	return t
}

// Recheck проверяет все настроенные капы по уже насчитанным счётчикам
// (196B-fix: после backfill — уведомить сразу, не дожидаясь следующей
// записи). Возвращает решения по той же сетке строгости, что и Add.
func (t *Tracker) Recheck() []Decision {
	if t == nil || t.cfgFn == nil {
		return nil
	}
	cfg := t.cfgFn()
	if !cfg.Enabled {
		return nil
	}
	var policies []scopePolicy
	for _, name := range sortedKeys(cfg.Projects) {
		if cfg.Projects[name].DayTokens > 0 {
			policies = append(policies, scopePolicy{ScopeProject, name, cfg.Projects[name]})
		}
	}
	for _, name := range sortedKeys(cfg.Backends) {
		if cfg.Backends[name].DayTokens > 0 {
			policies = append(policies, scopePolicy{ScopeBackend, name, cfg.Backends[name]})
		}
	}
	if cfg.Defaults.DayTokens > 0 {
		policies = append(policies, scopePolicy{ScopeFleet, fleetKey, cfg.Defaults})
	}
	var out []Decision
	for _, p := range policies {
		if d := t.check(cfg, p); d != nil {
			out = append(out, *d)
		}
	}
	return t.resolve(out)
}

// Add учитывает свежедозаписанные воркером записи и возвращает решения.
// Записи чужих дней (поздний Stop-скан дописал вчерашний файл) не
// считаются — они ушли в файл и бюджет своего дня. Учёт ведётся всегда
// (даже при выключенных бюджетах — включение mid-day видит полные
// суммы), проверка политики — только при budgets.enabled.
func (t *Tracker) Add(recs ...usage.Record) []Decision {
	if t == nil {
		return nil
	}
	t.rollDay()
	today := t.day
	touched := map[[2]string]bool{}
	for _, rec := range recs {
		ts := rec.TS
		if ts.IsZero() {
			ts = t.now()
		}
		if ts.Local().Format("2006-01-02") != today {
			continue
		}
		total := rec.Total()
		if total <= 0 {
			continue
		}
		t.projectTotals[rec.Project] += total
		t.backendTotals[rec.Backend] += total
		t.fleetTotal += total
		touched[[2]string{rec.Project, rec.Backend}] = true
	}
	if len(touched) == 0 || t.cfgFn == nil {
		return nil
	}
	cfg := t.cfgFn()
	if !cfg.Enabled {
		return nil
	}
	pairs := make([][2]string, 0, len(touched))
	for p := range touched {
		pairs = append(pairs, p)
	}
	sort.Slice(pairs, func(i, j int) bool {
		if pairs[i][0] != pairs[j][0] {
			return pairs[i][0] < pairs[j][0]
		}
		return pairs[i][1] < pairs[j][1]
	})
	var out []Decision
	checked := map[string]bool{}
	for _, p := range pairs {
		for _, pol := range applicablePolicies(cfg, p[0], p[1]) {
			mkey := pol.scope + ":" + pol.key
			if checked[mkey] {
				continue
			}
			checked[mkey] = true
			if d := t.check(cfg, pol); d != nil {
				out = append(out, *d)
			}
		}
	}
	return t.resolve(out)
}

// resolve применяет сетку строгости к кандидатам и проставляет маркеры
// ТОЛЬКО пережившим решениям (: подавленный strictest warn не
// должен сжигать дневной маркер без уведомления); persist — один раз на
// пакет, если было что писать.
func (t *Tracker) resolve(candidates []Decision) []Decision {
	out := strictest(candidates)
	for _, d := range out {
		t.mark(d)
	}
	if len(out) > 0 {
		t.persist()
	}
	return out
}

// strictest оставляет только самые строгие решения (196B-fix):
// если среди превысивших скоупов есть degrade — warn'ы отбрасываются.
func strictest(ds []Decision) []Decision {
	for _, d := range ds {
		if d.Kind == KindDegrade {
			var out []Decision
			for _, d := range ds {
				if d.Kind == KindDegrade {
					out = append(out, d)
				}
			}
			return out
		}
	}
	return ds
}

// Totals возвращает текущие дневные счётчики скоупа (для диагностики и
// тестов): project/backend — по имени, fleet — общая сумма.
func (t *Tracker) Totals(scope, key string) int64 {
	if t == nil {
		return 0
	}
	return t.counterFor(scope, key)
}

func (t *Tracker) counterFor(scope, key string) int64 {
	switch scope {
	case ScopeProject:
		return t.projectTotals[key]
	case ScopeBackend:
		return t.backendTotals[key]
	case ScopeFleet:
		return t.fleetTotal
	}
	return 0
}

// check сверяет счётчик скоупа с капом и выдаёт кандидат-решение по
// маркерам (196B-fix): warn — один раз в день на скоуп; degrade — один
// раз за день, но не на fleet и не на превышенный цельевой backend
// (тогда warn с причиной). Degrade без degrade_to работает как warn.
//
// Чистая: маркеры только читаются, мутации и persist нет —
// иначе warn, подавленный strictest(), сжигал дневной маркер, так и не
// доставив уведомление. Мутация — mark(), после фильтра.
func (t *Tracker) check(cfg config.BudgetsConfig, p scopePolicy) *Decision {
	scope, key, sc := p.scope, p.key, p.sc
	total := t.counterFor(scope, key)
	if total < sc.DayTokens {
		return nil
	}
	mkey := scope + ":" + key
	action := sc.Action
	if action == "" {
		action = KindWarn
	}
	if action == KindDegrade {
		if scope == ScopeFleet {
			// Fleet-degrade запрещён (молот по всем проектам) — warn.
			if _, ok := t.warned[mkey]; ok {
				return nil
			}
			return &Decision{Kind: KindWarn, Scope: scope, Key: key, Total: total, Cap: sc.DayTokens,
				DegradeTo: sc.DegradeTo, Reason: "fleet-degrade запрещён — трактуется как warn"}
		}
		if sc.DegradeTo != "" {
			// Loop-guard: цель деградации сама превышена по своему
			// backend-капу — деградировать нельзя, warn с причиной.
			if capTo, exists := cfg.Backends[sc.DegradeTo]; exists && capTo.DayTokens > 0 && t.backendTotals[sc.DegradeTo] >= capTo.DayTokens {
				if _, ok := t.warned[mkey]; ok {
					return nil
				}
				return &Decision{Kind: KindWarn, Scope: scope, Key: key, Total: total, Cap: sc.DayTokens,
					DegradeTo: sc.DegradeTo, Reason: "degrade отклонён: backend " + sc.DegradeTo + " сам превышен"}
			}
			if t.degraded[mkey] {
				return nil
			}
			return &Decision{Kind: KindDegrade, Scope: scope, Key: key, Total: total, Cap: sc.DayTokens, DegradeTo: sc.DegradeTo}
		}
	}
	if _, ok := t.warned[mkey]; ok {
		return nil
	}
	return &Decision{Kind: KindWarn, Scope: scope, Key: key, Total: total, Cap: sc.DayTokens}
}

// mark проставляет маркеры решения, пережившего strictest():
// warn → warned (значение-total сохранено для совместимости чтения
// старого 196A-state, семантика — только факт ключа); degrade → только
// флаг degraded. Сам DegradeRecord создаётся в точке исполнения
// (RecordDegrade): список реально переключённых сессий знает
// исполнитель, а не трекер. Persist — один раз на пакет у вызывающего
// (resolve).
func (t *Tracker) mark(d Decision) {
	mkey := d.Scope + ":" + d.Key
	if d.Kind == KindDegrade {
		t.degraded[mkey] = true
		return
	}
	t.warned[mkey] = d.Total
}

// RecordDegrade фиксирует исполненный degrade: вызывается
// исполнителем решения, который знает, какие сессии реально переключены.
// Записи без sessions (legacy-state) читаются как прежде. Persist — сразу:
// resolve() уже отписал маркеры до вызова исполнителя.
func (t *Tracker) RecordDegrade(scope, key, toBackend string, sessions []string) {
	if t == nil {
		return
	}
	t.degrades = append(t.degrades, DegradeRecord{
		Day: t.day, Scope: scope, Key: key, ToBackend: toBackend, At: t.now(),
		Sessions: sessions,
	})
	t.persist()
}

// RestoreReminders возвращает degrade-записи прошлых дней, для которых
// предикат stillOn (проект/сессии до сих пор на дешёвом backend'е)
// истинен, и помечает их напомнёнными (персистентно). Один вызов в день
// на запись после rollDay — по одному уведомлению на запись.
func (t *Tracker) RestoreReminders(stillOn func(DegradeRecord) bool) []DegradeRecord {
	if t == nil {
		return nil
	}
	var out []DegradeRecord
	for i := range t.degrades {
		r := &t.degrades[i]
		if r.Day >= t.day || r.Reminded || stillOn == nil || !stillOn(*r) {
			continue
		}
		r.Reminded = true
		out = append(out, *r)
	}
	if len(out) > 0 {
		t.persist()
	}
	return out
}

// rollDay сбрасывает счётчики и маркеры при смене календарного дня.
// История degrades НЕ сбрасывается: по ней после ролла выдаются
// restore-напоминания (RestoreReminders). Backfill нового дня не нужен:
// его файл начинается с нуля, и все его записи проходят через Add
// (писатель дневного файла — только воркер).
func (t *Tracker) rollDay() {
	today := t.now().Local().Format("2006-01-02")
	if t.day == today {
		return
	}
	t.day = today
	t.projectTotals = map[string]int64{}
	t.backendTotals = map[string]int64{}
	t.fleetTotal = 0
	t.warned = map[string]int64{}
	t.degraded = map[string]bool{}
}

// backfill суммирует дневной файл при старте (design: «при старте
// listener'а — один backfill-суммариз текущего дня»).
func (t *Tracker) backfill() {
	now := t.now().Local()
	midnight := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	aggs, err := usage.AggregateBetween(t.dir, midnight, now)
	if err != nil {
		t.logf("budget: backfill %s: %v", t.day, err)
		return
	}
	for _, a := range aggs {
		total := a.Total()
		t.projectTotals[a.Project] += total
		t.backendTotals[a.Backend] += total
		t.fleetTotal += total
	}
	if t.fleetTotal > 0 {
		t.logf("budget: backfill %s: fleet=%d по %d агрегатам", t.day, t.fleetTotal, len(aggs))
	}
}

func (t *Tracker) statePath() string {
	return filepath.Join(t.dir, "budget_state.json")
}

func (t *Tracker) loadState() {
	data, err := os.ReadFile(t.statePath())
	if err != nil {
		return
	}
	var st trackerState
	if json.Unmarshal(data, &st) != nil {
		return
	}
	//: дневной гейт валиден только для дневных маркеров
	// (warned/degraded); degrades — кросс-дневная история для
	// restore-напоминаний, читается всегда (иначе рестарт после
	// полуночи терял напоминание о вчерашнем degrade).
	if st.Day == t.day {
		for k, v := range st.Warned {
			t.warned[k] = v
		}
		for k, v := range st.Degraded {
			t.degraded[k] = v
		}
	}
	t.degrades = append(t.degrades, st.Degrades...)
}

// pruneDegrades отбрасывает записи degrade, отработавшие своё:
// напомнённые (напоминание доставлено, «один раз на запись» выполнено) и
// старше degradeKeepDays дней (непришедшее напоминание живёт минимум
// неделю, дальше — устаревший шум). Вызывается из persist: точка одна,
// покрывает и рестарт (rollDay после NewTracker не срабатывает — t.day
// уже сегодняшний). Строковое сравнение дат корректно для YYYY-MM-DD.
func (t *Tracker) pruneDegrades() {
	cutoff := t.now().Local().AddDate(0, 0, -degradeKeepDays).Format("2006-01-02")
	kept := t.degrades[:0]
	for _, r := range t.degrades {
		if r.Reminded || r.Day < cutoff {
			continue
		}
		kept = append(kept, r)
	}
	t.degrades = kept
}

// persist пишет маркеры атомарно (tmp+rename, 0600). Ошибки только в
// лог: несохранённый маркер = лишнее уведомление после рестарта, не
// потеря данных. Перед сериализацией прунит историю degrades
// — state не растёт бесконечно.
func (t *Tracker) persist() {
	t.pruneDegrades()
	st := trackerState{V: stateVersion, Day: t.day, Warned: t.warned, Degraded: t.degraded, Degrades: t.degrades}
	data, err := json.Marshal(st)
	if err != nil {
		return
	}
	if err := os.MkdirAll(t.dir, 0o700); err != nil {
		t.logf("budget: mkdir state: %v", err)
		return
	}
	tmp := t.statePath() + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		t.logf("budget: write state: %v", err)
		return
	}
	if err := os.Rename(tmp, t.statePath()); err != nil {
		t.logf("budget: rename state: %v", err)
	}
}

func (t *Tracker) logf(format string, args ...any) {
	if t.Logf != nil {
		t.Logf(format, args...)
	}
}

// Status — состояние одного настроенного капа (для godpack tokens и
// Telegram /tokens). Показываются ВСЕ скоупы с cap>0 независимо от
// приоритета: приоритет определяет enforcement, но владельцу полезно
// видеть каждый настроенный кап.
type Status struct {
	Scope     string `json:"scope"`
	Key       string `json:"key"` // имя проекта/backend'а; "all" для fleet
	Cap       int64  `json:"cap"`
	Used      int64  `json:"used"`
	Remaining int64  `json:"remaining"` // < 0 — превышение
	Action    string `json:"action"`
	DegradeTo string `json:"degrade_to,omitempty"`
}

// Evaluate считает состояние всех настроенных капов по агрегатам
// project×backend (обычно окно today — капы дневные). Чистая функция
// без состояния: CLI/web считают из тех же дневных файлов, что и отчёт.
func Evaluate(cfg config.BudgetsConfig, items []usage.Aggregate) []Status {
	if !cfg.Enabled {
		return nil
	}
	used := func(match func(a usage.Aggregate) bool) int64 {
		var total int64
		for _, a := range items {
			if match(a) {
				total += a.Total()
			}
		}
		return total
	}
	var out []Status
	add := func(scope, key string, sc config.BudgetScope, total int64) {
		if sc.DayTokens <= 0 {
			return
		}
		action := sc.Action
		if action == "" {
			action = KindWarn
		}
		out = append(out, Status{
			Scope: scope, Key: key, Cap: sc.DayTokens, Used: total,
			Remaining: sc.DayTokens - total, Action: action, DegradeTo: sc.DegradeTo,
		})
	}
	for _, name := range sortedKeys(cfg.Projects) {
		name := name
		add(ScopeProject, name, cfg.Projects[name], used(func(a usage.Aggregate) bool { return a.Project == name }))
	}
	for _, name := range sortedKeys(cfg.Backends) {
		name := name
		add(ScopeBackend, name, cfg.Backends[name], used(func(a usage.Aggregate) bool { return a.Backend == name }))
	}
	if cfg.Defaults.DayTokens > 0 {
		add(ScopeFleet, fleetKey, cfg.Defaults, used(func(usage.Aggregate) bool { return true }))
	}
	return out
}

// FormatStatuses — человекочитаемый блок остатков бюджета (CLI/Telegram).
// Пустой вход → пустая строка.
func FormatStatuses(statuses []Status) string {
	if len(statuses) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("💰 бюджеты (сегодня):")
	for _, s := range statuses {
		fmt.Fprintf(&b, "\n• %s %s: %s / %s", s.Scope, s.Key,
			usage.HumanTokens(s.Used), usage.HumanTokens(s.Cap))
		if s.Remaining >= 0 {
			fmt.Fprintf(&b, " · остаток %s", usage.HumanTokens(s.Remaining))
		} else {
			fmt.Fprintf(&b, " · превышен на %s", usage.HumanTokens(-s.Remaining))
		}
		b.WriteString(" · " + s.Action)
		if s.Action == KindDegrade && s.DegradeTo != "" {
			b.WriteString("→" + s.DegradeTo)
		}
	}
	return b.String()
}

func sortedKeys(m map[string]config.BudgetScope) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
