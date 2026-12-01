package main

// budget_test.go —A: e2e-путь «воркер дозаписал usage →
// решение бюджета → уведомление/аудит/degrade» на изолированном HOME.
// Критерии тикета: кап → warn с уведомлением и аудитом; degrade меняет
// backend с аудитом; без капов поведение неизменно.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/MaximShalankin/godpack/internal/budget"
	"github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/eventlog"
	"github.com/MaximShalankin/godpack/internal/usage"
)

// budgetTestLine — assistant-строка транскрипта с СЕГОДНЯШНИМ timestamp:
// бюджет считает календарный день, вчерашние строки вне скоупа.
func budgetTestLine(id, model string, total int64) string {
	ts := time.Now().UTC().Format(time.RFC3339)
	return `{"type":"assistant","timestamp":"` + ts + `","cwd":"/p","message":{"id":"` + id +
		`","model":"` + model + `","content":[{"type":"text"}],"usage":{"input_tokens":` + itoa(total) +
		`,"cache_read_input_tokens":0,"cache_creation_input_tokens":0,"output_tokens":0}}}` + "\n"
}

type budgetSentMsg struct {
	chatID   int64
	threadID int64
	text     string
}

// stubBudgetNotify подменяет транспорт Telegram и возвращает журнал
// отправленных уведомлений.
func stubBudgetNotify(t *testing.T) *[]budgetSentMsg {
	t.Helper()
	var sent []budgetSentMsg
	old := notifyTelegramSend
	notifyTelegramSend = func(_ *Config, chatID, threadID int64, text string) (int64, error) {
		sent = append(sent, budgetSentMsg{chatID, threadID, text})
		return int64(len(sent)), nil
	}
	t.Cleanup(func() { notifyTelegramSend = old })
	return &sent
}

// setupBudgetTest — изоляция HOME, конфиг (строится по изолированному
// home) в store и на диске (degrade идёт через withConfigUpdate → Load
// с диска), свежий трекер.
func setupBudgetTest(t *testing.T, build func(home string) *Config) string {
	t.Helper()
	home := isolateHome(t)
	old := configStore.Snapshot()
	t.Cleanup(func() { configStore.Replace(old); budgetTracker = nil })
	cfg := build(home)
	if err := saveConfigAtomic(cfg); err != nil {
		t.Fatal(err)
	}
	configStore.Replace(cfg)
	markConfigMod()
	startBudgetTracker()
	return home
}

// readBudgetAudit читает события аудита (type=action, source=budget)
// журнала сессии.
func readBudgetAudit(t *testing.T, home, session string) []map[string]any {
	t.Helper()
	path := filepath.Join(home, ".godpack-logs", "events", eventlog.SID(session)+".jsonl")
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		t.Fatal(err)
	}
	var out []map[string]any
	for _, line := range strings.Split(string(data), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var ev struct {
			Source string         `json:"source"`
			Type   string         `json:"type"`
			Meta   map[string]any `json:"meta"`
		}
		if json.Unmarshal([]byte(line), &ev) != nil {
			continue
		}
		if ev.Source == "budget" && ev.Type == "action" {
			out = append(out, ev.Meta)
		}
	}
	return out
}

func TestBudgetWarnThroughWorker(t *testing.T) {
	home := setupBudgetTest(t, func(home string) *Config {
		return &Config{
			Enabled: true,
			ChatID:  555,
			GroupID: 777,
			Sessions: map[string]*SessionInfo{
				"budget-proj": {Path: filepath.Join(home, "budget-proj"), Backend: "glm", TopicID: 42},
			},
			Budgets: config.BudgetsConfig{
				Enabled:  true,
				Projects: map[string]config.BudgetScope{"budget-proj": {DayTokens: 1000, Action: "warn"}},
			},
		}
	})
	sent := stubBudgetNotify(t)

	transcript := filepath.Join(home, "session.jsonl")
	if err := os.WriteFile(transcript, []byte(budgetTestLine("m1", "glm", 600)+budgetTestLine("m2", "glm", 450)), 0o600); err != nil {
		t.Fatal(err)
	}
	w := &usageWorker{pending: map[string]usage.QueueItem{}}
	w.processItem(usage.QueueItem{Session: "budget-proj", CWD: filepath.Join(home, "budget-proj"), Transcript: transcript})

	// Уведомление — в топик проекта (group+topic из сессии).
	if len(*sent) != 1 {
		t.Fatalf("уведомлений: %d (%+v)", len(*sent), *sent)
	}
	msg := (*sent)[0]
	if msg.chatID != 777 || msg.threadID != 42 {
		t.Fatalf("адресация: chat=%d thread=%d", msg.chatID, msg.threadID)
	}
	if !strings.Contains(msg.text, "проект budget-proj") || !strings.Contains(msg.text, "warn") ||
		!strings.Contains(msg.text, "1.1k") {
		t.Fatalf("текст уведомления:\n%s", msg.text)
	}

	// Аудит: verdict=warn в журнале сессии, actor system:budget.
	audit := readBudgetAudit(t, home, "budget-proj")
	if len(audit) != 1 || audit[0]["verdict"] != "warn" || audit[0]["ok"] != true {
		t.Fatalf("аудит: %+v", audit)
	}
	if audit[0]["actor"] != "system:budget" {
		t.Fatalf("actor=%v, want system:budget", audit[0]["actor"])
	}

	// Маркер дня+скоупа персистирован.
	state, err := os.ReadFile(filepath.Join(usage.Dir(), "budget_state.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(state), "project:budget-proj") {
		t.Fatalf("state: %s", state)
	}

	// Повторная дозапись ниже +20% сверх капа — без новых уведомлений.
	f, err := os.OpenFile(transcript, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(budgetTestLine("m3", "glm", 100)); err != nil {
		t.Fatal(err)
	}
	f.Close()
	w.processItem(usage.QueueItem{Session: "budget-proj", CWD: filepath.Join(home, "budget-proj"), Transcript: transcript})
	if len(*sent) != 1 {
		t.Fatalf("warn обязан быть один раз до +20%%: %d", len(*sent))
	}
}

func TestBudgetDegradeThroughWorker(t *testing.T) {
	home := setupBudgetTest(t, func(home string) *Config {
		return &Config{
			Enabled: true,
			ChatID:  555,
			Sessions: map[string]*SessionInfo{
				"child-a": {Path: filepath.Join(home, "a"), Backend: "ds", TopicID: 10},
				"child-b": {Path: filepath.Join(home, "b"), Backend: "ds"},
				"other":   {Path: filepath.Join(home, "c"), Backend: "glm"},
			},
			Budgets: config.BudgetsConfig{
				Enabled:  true,
				Backends: map[string]config.BudgetScope{"ds": {DayTokens: 1000, Action: "degrade", DegradeTo: "glm"}},
			},
		}
	})
	sent := stubBudgetNotify(t)

	transcript := filepath.Join(home, "session.jsonl")
	if err := os.WriteFile(transcript, []byte(budgetTestLine("m1", "deepseek", 1500)), 0o600); err != nil {
		t.Fatal(err)
	}
	w := &usageWorker{pending: map[string]usage.QueueItem{}}
	w.processItem(usage.QueueItem{Session: "child-a", CWD: filepath.Join(home, "a"), Transcript: transcript})

	// Конфиг на диске: сессии backend ds переключены на glm, чужая не тронута.
	onDisk, err := loadConfigQuiet()
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"child-a": "glm", "child-b": "glm", "other": "glm"} {
		if got := onDisk.Sessions[name].Backend; got != want {
			t.Fatalf("sessions.%s.backend=%q, ожидалось %q", name, got, want)
		}
	}

	// Уведомление — владельцу в личку (backend-скоуп без единого проекта),
	// со списком сессий и оговоркой про рестарт.
	if len(*sent) != 1 {
		t.Fatalf("уведомлений: %d (%+v)", len(*sent), *sent)
	}
	msg := (*sent)[0]
	if msg.chatID != 555 || msg.threadID != 0 {
		t.Fatalf("адресация: chat=%d thread=%d", msg.chatID, msg.threadID)
	}
	for _, want := range []string{"backend ds", "child-a", "child-b", "glm", "рестарте сессии"} {
		if !strings.Contains(msg.text, want) {
			t.Fatalf("текст без %q:\n%s", want, msg.text)
		}
	}

	// Аудит degrade — в системном журнале (скоуп без единой сессии).
	audit := readBudgetAudit(t, home, eventlog.SystemSession)
	if len(audit) != 1 || audit[0]["verdict"] != "degrade" {
		t.Fatalf("аудит: %+v", audit)
	}
	if audit[0]["actor"] != "system:budget" {
		t.Fatalf("actor=%v, want system:budget", audit[0]["actor"])
	}

	// Повторное превышение в тот же день — degrade один раз.
	f, err := os.OpenFile(transcript, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(budgetTestLine("m2", "deepseek", 900)); err != nil {
		t.Fatal(err)
	}
	f.Close()
	w.processItem(usage.QueueItem{Session: "child-a", CWD: filepath.Join(home, "a"), Transcript: transcript})
	if len(*sent) != 1 {
		t.Fatalf("degrade обязан быть один раз за день: %d", len(*sent))
	}
	if audit := readBudgetAudit(t, home, eventlog.SystemSession); len(audit) != 1 {
		t.Fatalf("аудит после повтора: %+v", audit)
	}
}

func TestBudgetDisabledKeepsBehavior(t *testing.T) {
	home := setupBudgetTest(t, func(home string) *Config {
		return &Config{
			Enabled: true,
			ChatID:  555,
			Sessions: map[string]*SessionInfo{
				"plain": {Path: filepath.Join(home, "plain"), Backend: "glm"},
			},
			// budgets не заданы — дефолт, поведение неизменно.
		}
	})
	sent := stubBudgetNotify(t)

	transcript := filepath.Join(home, "session.jsonl")
	if err := os.WriteFile(transcript, []byte(budgetTestLine("m1", "glm", 10_000_000)), 0o600); err != nil {
		t.Fatal(err)
	}
	w := &usageWorker{pending: map[string]usage.QueueItem{}}
	w.processItem(usage.QueueItem{Session: "plain", CWD: filepath.Join(home, "plain"), Transcript: transcript})

	if len(*sent) != 0 {
		t.Fatalf("без budgets уведомлений нет: %+v", *sent)
	}
	if _, err := os.Stat(filepath.Join(usage.Dir(), "budget_state.json")); !os.IsNotExist(err) {
		t.Fatalf("state-файл без budgets не создаётся: %v", err)
	}
	// Учёт при этом работает как раньше.
	aggs, err := usage.AggregateBetween(usage.Dir(), time.Time{}, time.Now())
	if err != nil || len(aggs) != 1 || aggs[0].Calls != 1 {
		t.Fatalf("usage: %+v err=%v", aggs, err)
	}
}

func TestBudgetStatusesWindowUsesToday(t *testing.T) {
	isolateHome(t)
	cfg := &Config{
		Budgets: config.BudgetsConfig{
			Enabled:  true,
			Projects: map[string]config.BudgetScope{"p": {DayTokens: 1000}},
		},
	}
	// Сегодня 500, восемь дней назад — 7000: окно 7d их видит, бюджет — нет.
	now := time.Now()
	if err := usage.Append(usage.Record{TS: now, Project: "p", Backend: "glm", In: 500}); err != nil {
		t.Fatal(err)
	}
	old := usage.Record{TS: now.AddDate(0, 0, -8), Project: "p", Backend: "glm", In: 7000}
	if err := usage.Append(old); err != nil {
		t.Fatal(err)
	}
	rep, err := usage.BuildReport(usage.Dir(), "7d", now)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Totals.In != 500 {
		t.Fatalf("окно 7d: %+v", rep.Totals)
	}
	st := budgetStatuses(cfg, "7d", rep.Items)
	if len(st) != 1 || st[0].Used != 500 || st[0].Remaining != 500 {
		t.Fatalf("статусы по сегодняшнему дню: %+v", st)
	}
	block := budgetStatusBlock(cfg, "7d", rep.Items)
	if !strings.Contains(block, "остаток 500") {
		t.Fatalf("блок:\n%s", block)
	}
	if budgetStatusBlock(&Config{}, "today", nil) != "" {
		t.Fatal("выключенные бюджеты — пустой блок")
	}
}

// ---: точный restore backend-скоупа ---

// setupRestoreReminder — конфиг, трекер с вчерашней degrade-записью
// (перезапись через state, как после рестарта listener'а) и подменённый
// транспорт. Возвращает конфиг и журнал отправленных напоминаний.
func setupRestoreReminder(t *testing.T, sessions map[string]*SessionInfo, rec budget.DegradeRecord) (*Config, *[]budgetSentMsg) {
	t.Helper()
	isolateHome(t)
	t.Cleanup(func() { budgetTracker = nil })
	cfg := &Config{Enabled: true, ChatID: 555, Sessions: sessions}
	sent := stubBudgetNotify(t)
	cfgFn := func() config.BudgetsConfig { return cfg.Budgets }
	yesterday := time.Now().AddDate(0, 0, -1)
	tr1 := budget.NewTracker(cfgFn, usage.Dir(), func() time.Time { return yesterday })
	tr1.RecordDegrade(rec.Scope, rec.Key, rec.ToBackend, rec.Sessions)
	// «Рестарт» уже сегодня: запись поднята из state.
	budgetTracker = budget.NewTracker(cfgFn, usage.Dir(), time.Now)
	return cfg, sent
}

func TestBudgetRestoreReminderExactSessions(t *testing.T) {
	// Сессия из записи (child-a) уже откачена обратно на ds; «чужая»
	// сессия other давно на glm — ложного напоминания быть не должно
	// (прежний приблизительный stillOn его бы дал).
	t.Run("restored, foreign on cheap — no reminder", func(t *testing.T) {
		cfg, sent := setupRestoreReminder(t, map[string]*SessionInfo{
			"child-a": {Path: "/a", Backend: "ds"},
			"other":   {Path: "/c", Backend: "glm"},
		}, budget.DegradeRecord{Scope: budget.ScopeBackend, Key: "ds", ToBackend: "glm", Sessions: []string{"child-a"}})
		budgetRestoreReminders(cfg)
		if len(*sent) != 0 {
			t.Fatalf("ложное напоминание по «чужой» сессии: %+v", *sent)
		}
	})

	// Сессия из записи до сих пор на glm — напоминание приходит.
	t.Run("record session still on cheap — reminder", func(t *testing.T) {
		cfg, sent := setupRestoreReminder(t, map[string]*SessionInfo{
			"child-a": {Path: "/a", Backend: "glm"},
			"other":   {Path: "/c", Backend: "glm"},
		}, budget.DegradeRecord{Scope: budget.ScopeBackend, Key: "ds", ToBackend: "glm", Sessions: []string{"child-a"}})
		budgetRestoreReminders(cfg)
		if len(*sent) != 1 || !strings.Contains((*sent)[0].text, "backend ds") {
			t.Fatalf("напоминание: %+v", *sent)
		}
	})
}

// Legacy-запись без Sessions — прежний приблизительный stillOn: есть
// сессия на ToBackend → напоминание.
func TestBudgetRestoreReminderLegacyRecord(t *testing.T) {
	cfg, sent := setupRestoreReminder(t, map[string]*SessionInfo{
		"other": {Path: "/c", Backend: "glm"},
	}, budget.DegradeRecord{Scope: budget.ScopeBackend, Key: "ds", ToBackend: "glm"})
	budgetRestoreReminders(cfg)
	if len(*sent) != 1 {
		t.Fatalf("напоминание по legacy-записи: %+v", *sent)
	}
}

// TestBudgetDecisionTextFleet — текст флот-скоупа и degrade без изменений.
func TestBudgetDecisionTextFleet(t *testing.T) {
	cfg := &Config{ChatID: 1}
	text := budgetDecisionText(cfg, budget.Decision{
		Kind: budget.KindWarn, Scope: budget.ScopeFleet, Key: "all", Total: 2000, Cap: 1000,
	}, nil)
	if !strings.Contains(text, "флот") {
		t.Fatalf("fleet текст:\n%s", text)
	}
	deg := budgetDecisionText(cfg, budget.Decision{
		Kind: budget.KindDegrade, Scope: budget.ScopeBackend, Key: "ds", Total: 2000, Cap: 1000, DegradeTo: "glm",
	}, nil)
	if !strings.Contains(deg, "Переключать нечего") {
		t.Fatalf("degrade без изменений:\n%s", deg)
	}
	if chat, thread := budgetNotifyTarget(cfg, budget.Decision{Scope: budget.ScopeFleet, Key: "all"}); chat != 1 || thread != 0 {
		t.Fatalf("fleet-уведомление — владельцу: %d/%d", chat, thread)
	}
}

// : degrade, которому нечего переключать (ни одной сессии на
// исходном backend), НЕ должен оставлять DegradeRecord — иначе запись
// без Sessions на следующий день давала ложное restore-напоминание по
// приблизительному stillOn.
func TestBudgetDegradeWithoutCandidatesLeavesNoRecord(t *testing.T) {
	home := setupBudgetTest(t, func(home string) *Config {
		return &Config{
			Enabled: true, ChatID: 555,
			Sessions: map[string]*SessionInfo{
				"child-a": {Path: filepath.Join(home, "a"), Backend: "ds", TopicID: 10},
			},
			Budgets: config.BudgetsConfig{Enabled: true},
		}
	})
	stubBudgetNotify(t)

	// Degrade backend'а, на котором нет ни одной сессии.
	budgetExecute(configStore.Snapshot(), budget.Decision{
		Kind: budget.KindDegrade, Scope: budget.ScopeBackend, Key: "gpu",
		Total: 2000, Cap: 1000, DegradeTo: "glm",
	})

	data, err := os.ReadFile(filepath.Join(home, ".godpack-logs", "usage", "budget_state.json"))
	if os.IsNotExist(err) {
		return // записей не было — persist не вызывался, тоже ок
	}
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), `"degrades"`) {
		t.Fatalf("degrade без кандидатов оставил запись: %s", data)
	}
}
