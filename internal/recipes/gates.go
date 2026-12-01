// gates.go — гейты стадий. Детерминированный гейт —
// shell-команда из рецепта (exit 0 = зелёный), исполняется в каталоге
// проекта в момент `stage done` (CLI-процесс агента — агент сразу видит
// красный гейт в выводе команды и чинит). Человеческий гейт (human) —
// pending-результат + кнопки (провод run-gate-ask → out.notify.keyboard);
// решение приходит через `godpack run gate …` (TG-callback, web, руками).
//
// Результаты — append-only gate-results.jsonl в каталоге прогона.
// Попытка (attempt) — серия результатов гейта с последнего pass; кэп
// задаётся рецептом (caps.max_attempts, дефолт 3): исчерпаны → прогон
// закрывается failed (карточка — провод run-failed-card).
package recipes

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Статусы результата гейта.
const (
	GatePass    = "pass"
	GateFail    = "fail"
	GatePending = "pending"
)

// gateCheckTimeout — бюджет shell-чека гейта.
const gateCheckTimeout = 60 * time.Second

// GateResult — одна запись gate-results.jsonl.
type GateResult struct {
	TS      time.Time `json:"ts"`
	Gate    string    `json:"gate"`
	Stage   string    `json:"stage,omitempty"`
	Status  string    `json:"status"` // pass|fail|pending
	Attempt int       `json:"attempt"`
	Detail  string    `json:"detail,omitempty"`  // вывод чека / причина
	By      string    `json:"by,omitempty"`      // cli|tg|manual|web
	Summary string    `json:"summary,omitempty"` // human-pending: дайджест решения (С2)
	Items   []string  `json:"items,omitempty"`   // human-pending: пункты решения (С3)
	Item    string    `json:"item,omitempty"`    // резолюция: "1".."N" | "all" (С3)
}

// SummaryLimit — потолок дайджеста human-гейта (сообщение кнопки TG ≤4096).
const SummaryLimit = 3500

// MaxGateItems — потолок числа пунктов human-гейта. TG держит до 100
// inline-кнопок; сплит SendMessageWithKeyboard везёт разметку последней
// частью, пункты в конце сообщения остаются рядом с кнопками. 20 —
// анти-флуд (кап 10 срезал трёх на живом прогоне).
const MaxGateItems = 20

// ReadGateItems — пункты решения из файла (строка = пункт; пустые
// пропускаются; обрезка до 200 рун; ≤ MaxGateItems).
func ReadGateItems(project, rel string) []string {
	if strings.TrimSpace(rel) == "" {
		return nil
	}
	p := rel
	if !filepath.IsAbs(rel) {
		p = filepath.Join(project, rel)
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return nil
	}
	var out []string
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		r := []rune(line)
		if len(r) > 200 {
			line = string(r[:200]) + "…"
		}
		out = append(out, line)
		if len(out) >= MaxGateItems {
			break
		}
	}
	return out
}

// ItemVerdicts — какие пункты pending-гейта уже решены: item → вердикт.
// "all" заполняет все пункты. Считаются записи после последнего pending.
func ItemVerdicts(results []GateResult, gateID string) map[string]string {
	lastPending := -1
	for i := range results {
		if results[i].Gate == gateID && results[i].Status == GatePending {
			lastPending = i
		}
	}
	out := map[string]string{}
	if lastPending < 0 {
		return out
	}
	items := results[lastPending].Items
	for _, gr := range results[lastPending+1:] {
		if gr.Gate != gateID || gr.Item == "" {
			continue
		}
		if gr.Item == "all" {
			for n := range items {
				out[strconv.Itoa(n+1)] = gr.Status
			}
			continue
		}
		out[gr.Item] = gr.Status
	}
	return out
}

// ReadGateSummary — читает summary-файл (относительно каталога проекта),
// обрезает до SummaryLimit. Отсутствие/ошибка — пустая строка (кнопка без
// контекста лучше, чем упавший маркер).
func ReadGateSummary(project, rel string) string {
	if strings.TrimSpace(rel) == "" {
		return ""
	}
	p := rel
	if !filepath.IsAbs(rel) {
		p = filepath.Join(project, rel)
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	s := strings.TrimSpace(string(data))
	r := []rune(s)
	if len(r) > SummaryLimit {
		return string(r[:SummaryLimit]) + "\n…"
	}
	return s
}

// runGatePath — файл результатов гейтов прогона.
func runGatePath(recipe, runID string) string {
	return filepath.Join(RunDir(recipe, runID), "gate-results.jsonl")
}

// AppendGateResult дописывает результат (TS при нуле — now).
func AppendGateResult(recipe, runID string, gr GateResult, now time.Time) error {
	if gr.TS.IsZero() {
		gr.TS = now.UTC()
	}
	data, err := json.Marshal(gr)
	if err != nil {
		return err
	}
	dir := RunDir(recipe, runID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(runGatePath(recipe, runID),
		os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(append(data, '\n')); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// GateDelivery — подтверждение доставки сообщения human-гейта
// (раньше pending писался без связи с фактом доставки). Sidecar
// gate-delivery.jsonl рядом с gate-results.jsonl: append-only, чтобы не
// менять контракт последнего.
type GateDelivery struct {
	TS        time.Time `json:"ts"`
	Gate      string    `json:"gate"`
	Stage     string    `json:"stage,omitempty"`
	Run       string    `json:"run,omitempty"`
	ChatID    int64     `json:"chat_id,omitempty"`
	ThreadID  int64     `json:"thread_id,omitempty"`
	MessageID int64     `json:"message_id,omitempty"`
	OK        bool      `json:"ok"`
	Error     string    `json:"error,omitempty"`
}

// AppendGateDelivery дописывает результат доставки гейт-сообщения.
func AppendGateDelivery(recipe, runID string, d GateDelivery, now time.Time) error {
	if d.TS.IsZero() {
		d.TS = now.UTC()
	}
	data, err := json.Marshal(d)
	if err != nil {
		return err
	}
	dir := RunDir(recipe, runID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(dir, "gate-delivery.jsonl"),
		os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(append(data, '\n')); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// ReadGateResults — все результаты гейтов прогона по порядку.
func ReadGateResults(recipe, runID string) ([]GateResult, error) {
	data, err := os.ReadFile(runGatePath(recipe, runID))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []GateResult
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var gr GateResult
		if err := json.Unmarshal([]byte(line), &gr); err != nil {
			continue
		}
		out = append(out, gr)
	}
	return out, nil
}

// GateEpisode — состояние гейта в текущей «серии» (с его последнего pass).
type GateEpisode struct {
	Last    *GateResult // последний результат серии
	Attempt int         // число fail в серии (pending попыткой не считается)
}

// GateEpisodes — карты gateID → серия. pass закрывает серию и открывает
// следующую (гейт снова зелёный до первого нового результата); fail
// наращивает попытку, pending — только обновляет Last (ожидание ответа
// владельца попыткой не считается).
func GateEpisodes(results []GateResult) map[string]*GateEpisode {
	out := map[string]*GateEpisode{}
	for i := range results {
		gr := results[i]
		ep, ok := out[gr.Gate]
		if !ok {
			ep = &GateEpisode{}
			out[gr.Gate] = ep
		}
		switch {
		case gr.Item != "": // per-пунктная резолюция (С3): попыткой не считается
			ep.Last = &results[i]
		case gr.Status == GatePass:
			ep.Attempt = 0
			ep.Last = &results[i]
		case gr.Status == GateFail:
			ep.Attempt++
			ep.Last = &results[i]
		default: // pending
			ep.Last = &results[i]
		}
	}
	return out
}

// CheckGateCommand исполняет детерминированный гейт: sh -c <check> в
// каталоге проекта. pass = exit 0. Detail — хвост вывода (для карточки и
// агенту). Контекст — таймаут gateCheckTimeout.
func CheckGateCommand(ctx context.Context, check, projectDir string) GateResult {
	ctx, cancel := context.WithTimeout(ctx, gateCheckTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "sh", "-c", check)
	cmd.Dir = projectDir
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	err := cmd.Run()
	gr := GateResult{Status: GatePass, By: "cli"}
	if err != nil {
		gr.Status = GateFail
		if ctx.Err() == context.DeadlineExceeded {
			gr.Detail = fmt.Sprintf("таймаут %s", gateCheckTimeout)
		} else {
			gr.Detail = strings.TrimSpace(tail(string(buf.Bytes()), 400))
			if gr.Detail == "" {
				gr.Detail = err.Error()
			}
		}
	}
	return gr
}

func tail(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	return "…" + s[len(s)-n:]
}

// RunStageGates — гейты стадии из рецепта.
func (r Recipe) StageGates(stage string) []Gate {
	for _, st := range r.Stages {
		if st.Name == stage {
			return st.Gates
		}
	}
	return nil
}

// StageIndex — индекс стадии в рецепте (-1 — нет).
func (r Recipe) StageIndex(stage string) int {
	for i, st := range r.Stages {
		if st.Name == stage {
			return i
		}
	}
	return -1
}

// StageStates — по прогрессу: name → pending|active|done|skipped.
func StageStates(prog []Progress) map[string]string {
	m := map[string]string{}
	for _, p := range prog {
		if p.Type != ProgressStage {
			continue
		}
		switch p.Event {
		case "start":
			if m[p.Stage] == "" {
				m[p.Stage] = "active"
			}
		case "done":
			m[p.Stage] = "done"
		case "skip":
			m[p.Stage] = "skipped"
		}
	}
	return m
}

// OrderViolation — почему стадию нельзя закрывать/начинать сейчас.
// Требование: все предыдущие стадии done|skipped и у предыдущих стадий
// нет нерешённых гейтов (fail-серия или pending). Пустая строка = можно.
func OrderViolation(r Recipe, stage string, prog []Progress, gates []GateResult) string {
	idx := r.StageIndex(stage)
	if idx < 0 {
		return fmt.Sprintf("стадия %q отсутствует в рецепте", stage)
	}
	states := StageStates(prog)
	for i := 0; i < idx; i++ {
		prev := r.Stages[i].Name
		if states[prev] != "done" && states[prev] != "skipped" {
			return fmt.Sprintf("сначала закрой стадию %s (сейчас %s)", prev, stateOrPending(states[prev]))
		}
	}
	eps := GateEpisodes(gates)
	for i := 0; i < idx; i++ {
		for _, g := range r.Stages[i].Gates {
			if ep := eps[g.ID]; ep != nil && ep.Last != nil && ep.Last.Status != GatePass {
				return fmt.Sprintf("гейт %s (стадия %s) %s — сначала закрой его",
					g.ID, r.Stages[i].Name, gateStateWord(ep.Last.Status))
			}
		}
	}
	return ""
}

func stateOrPending(s string) string {
	if s == "" {
		return "pending"
	}
	return s
}

func gateStateWord(s string) string {
	switch s {
	case GatePending:
		return "ждёт решения владельца"
	case GateFail:
		return "красный"
	default:
		return s
	}
}

// HumanGateState — производное состояние human-гейта (С3):
// последний pending, его пункты, бинарная резолюция после него (старый
// формат) и per-пунктные вердикты.
type HumanGateState struct {
	HasPending bool
	Items      []string
	PlainRes   string // "" | pass | fail — бинарная резолюция после pending
	PlainBy    string
	Verdicts   map[string]string
}

// HumanGateState вычисляет состояние по журналу результатов.
func HumanGate(results []GateResult, gateID string) HumanGateState {
	st := HumanGateState{Verdicts: map[string]string{}}
	last := -1
	for i := range results {
		if results[i].Gate == gateID && results[i].Status == GatePending {
			last = i
		}
	}
	if last < 0 {
		return st
	}
	st.HasPending = true
	st.Items = results[last].Items
	for _, gr := range results[last+1:] {
		if gr.Gate != gateID {
			continue
		}
		if gr.Item == "" && (gr.Status == GatePass || gr.Status == GateFail) && st.PlainRes == "" {
			st.PlainRes, st.PlainBy = gr.Status, gr.By
		}
	}
	st.Verdicts = ItemVerdicts(results, gateID)
	// старый бинарный формат при пунктах = вердикт на все (совместимость)
	if st.PlainRes != "" && len(st.Items) > 0 {
		for n := range st.Items {
			st.Verdicts[strconv.Itoa(n+1)] = st.PlainRes
		}
	}
	return st
}
