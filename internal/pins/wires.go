package pins

import (
	"fmt"
	"math"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Wire — декларативный провод «событие → действие» (
// Ф0). Без выражений и циклов: match по полям, шаблоны подстановки.
type Wire struct {
	ID      string `json:"id"`
	Title   string `json:"title,omitempty"`
	Enabled bool   `json:"enabled"`
	// Builtin — провод ядра: определение задаётся кодом, в конфиге хранится
	// только enabled-оверрайд; редактирование/удаление через API запрещено
	//.
	Builtin       bool           `json:"builtin,omitempty"`
	From          string         `json:"from"`
	Match         map[string]any `json:"match,omitempty"`
	To            string         `json:"to"`
	Target        string         `json:"target,omitempty"` // провайдер выходного пина ("" = все)
	Payload       map[string]any `json:"payload,omitempty"`
	AllowOnReplay bool           `json:"allow_on_replay,omitempty"`
	// MaxPerMinute — лимит срабатываний провода в скользящем окне минуты
	// (0 = без лимита);, продвинутые политики.
	MaxPerMinute int `json:"max_per_minute,omitempty"`
}

var wireIDRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

// ValidateWire проверяет провод. При reg != nil дополнительно сверяет
// существование и направление пинов.
func ValidateWire(w Wire, reg *Registry) error {
	if !wireIDRe.MatchString(w.ID) {
		return fmt.Errorf("wire: неверный id %q", w.ID)
	}
	if !strings.HasPrefix(w.From, "in.") {
		return fmt.Errorf("wire %s: from должен быть in.*", w.ID)
	}
	if !strings.HasPrefix(w.To, "out.") {
		return fmt.Errorf("wire %s: to должен быть out.*", w.ID)
	}
	if w.MaxPerMinute < 0 {
		return fmt.Errorf("wire %s: max_per_minute < 0", w.ID)
	}
	for key, want := range w.Match {
		if err := validateMatchValue(want); err != nil {
			return fmt.Errorf("wire %s: match %q: %w", w.ID, key, err)
		}
	}
	if reg != nil {
		d, ok := reg.Lookup(w.From)
		if !ok || d.Kind != KindIn {
			return fmt.Errorf("wire %s: неизвестный вход %q", w.ID, w.From)
		}
		out, ok := reg.Lookup(w.To)
		if !ok || out.Kind != KindOut {
			return fmt.Errorf("wire %s: неизвестный выход %q", w.ID, w.To)
		}
	}
	return nil
}

// WireSet — набор проводов. Хранение пользовательских проводов —
// config.pins.wires; встроенные задаются кодом.
type WireSet struct {
	mu   sync.RWMutex
	reg  *Registry
	byID map[string]Wire
}

// NewWireSet создаёт набор; reg может быть nil (без проверки пинов).
func NewWireSet(reg *Registry) *WireSet {
	return &WireSet{reg: reg, byID: map[string]Wire{}}
}

// Add добавляет провод; дубликат — ошибка.
func (s *WireSet) Add(w Wire) error {
	if err := ValidateWire(w, s.reg); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.byID[w.ID]; ok {
		return fmt.Errorf("wire %s уже существует", w.ID)
	}
	s.byID[w.ID] = w
	return nil
}

// Upsert добавляет или заменяет провод.
func (s *WireSet) Upsert(w Wire) error {
	if err := ValidateWire(w, s.reg); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.byID[w.ID] = w
	return nil
}

// Remove удаляет провод.
func (s *WireSet) Remove(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.byID, id)
}

// Get возвращает провод по id.
func (s *WireSet) Get(id string) (Wire, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	w, ok := s.byID[id]
	return w, ok
}

// List возвращает провода, отсортированные по id.
func (s *WireSet) List() []Wire {
	s.mu.RLock()
	out := make([]Wire, 0, len(s.byID))
	for _, w := range s.byID {
		out = append(out, w)
	}
	s.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// WireEngine — чистый планировщик (без исполнения). Петли ограничены
// бюджетом Hops; replay по умолчанию не запускает побочные эффекты.
type WireEngine struct {
	maxHops int

	// Лимиты срабатываний проводов: скользящее окно
	// минуты; Plan — точка расхода, чтобы лимит действовал и без runtime.
	mu   sync.Mutex
	hits map[string][]time.Time
	now  func() time.Time
}

// NewWireEngine создаёт движок с бюджетом 8 шагов.
func NewWireEngine() *WireEngine {
	return &WireEngine{maxHops: 8, hits: map[string][]time.Time{}, now: time.Now}
}

// SetClock подменяет время (тесты).
func (e *WireEngine) SetClock(fn func() time.Time) {
	if fn != nil {
		e.now = fn
	}
}

// allow — лимит max_per_minute для провода; true — можно исполнять.
func (e *WireEngine) allow(w Wire) bool {
	if w.MaxPerMinute <= 0 {
		return true
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	now := e.now()
	cutoff := now.Add(-time.Minute)
	list := e.hits[w.ID]
	kept := list[:0]
	for _, t := range list {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	if len(kept) >= w.MaxPerMinute {
		e.hits[w.ID] = kept
		return false
	}
	e.hits[w.ID] = append(kept, now)
	return true
}

// SetMaxHops меняет бюджет цепочки.
func (e *WireEngine) SetMaxHops(n int) {
	if n > 0 {
		e.maxHops = n
	}
}

// PlanResult — что движок собирается вызвать.
type PlanResult struct {
	Calls   []Call
	Skipped []string // id проводов, пропущенных из-за replay
	Limited []string // id проводов, превысивших max_per_minute
}

// Plan сопоставляет событие с проводами и рендерит вызовы.
func (e *WireEngine) Plan(ev Event, wires []Wire, replay bool) (PlanResult, error) {
	var plan PlanResult
	if ev.Hops >= e.maxHops {
		return plan, fmt.Errorf("%w: hops=%d", ErrLoop, ev.Hops)
	}
	for _, w := range wires {
		if !w.Enabled || w.From != ev.Pin {
			continue
		}
		if !wireMatches(w, ev) {
			continue
		}
		if replay && !w.AllowOnReplay {
			plan.Skipped = append(plan.Skipped, w.ID)
			continue
		}
		if !e.allow(w) {
			plan.Limited = append(plan.Limited, w.ID)
			continue
		}
		payload, err := renderPayload(w, ev)
		if err != nil {
			return plan, err
		}
		plan.Calls = append(plan.Calls, Call{
			Pin:         w.To,
			V:           1,
			Target:      w.Target,
			Caller:      Principal{Kind: PrincipalOwner, ID: "wire:" + w.ID},
			Session:     ev.Session,
			Project:     ev.Project,
			Payload:     payload,
			TraceID:     ev.TraceID,
			CausationID: ev.ID,
			Hops:        ev.Hops + 1,
		})
	}
	return plan, nil
}

func wireMatches(w Wire, ev Event) bool {
	for key, want := range w.Match {
		got, exists := resolvePath(ev, key)
		if ops, isOps := want.(map[string]any); isOps && isMatchOps(ops) {
			if !matchOps(got, exists, ops) {
				return false
			}
			continue
		}
		if !exists {
			return false
		}
		if !valuesEqual(got, want) {
			return false
		}
	}
	return true
}

// isMatchOps — карта является набором операторов ($eq/$in/…), а не
// сравниваемым объектом.
func isMatchOps(m map[string]any) bool {
	for k := range m {
		if strings.HasPrefix(k, "$") {
			return true
		}
	}
	return false
}

func matchOps(got any, exists bool, ops map[string]any) bool {
	for op, arg := range ops {
		if op == "$exists" {
			want, ok := arg.(bool)
			if !ok || exists != want {
				return false
			}
			continue
		}
		if !exists {
			return false
		}
		switch op {
		case "$eq":
			if !valuesEqual(got, arg) {
				return false
			}
		case "$ne":
			if valuesEqual(got, arg) {
				return false
			}
		case "$in":
			list, ok := arg.([]any)
			if !ok || !anyEqual(got, list) {
				return false
			}
		case "$nin":
			list, ok := arg.([]any)
			if ok && anyEqual(got, list) {
				return false
			}
		case "$contains":
			s, ok := arg.(string)
			if !ok || !containsValue(got, s) {
				return false
			}
		case "$regex":
			pat, ok := arg.(string)
			if !ok {
				return false
			}
			s, ok := got.(string)
			if !ok {
				return false
			}
			re, err := regexp.Compile(pat)
			if err != nil || !re.MatchString(s) {
				return false
			}
		case "$gt", "$gte", "$lt", "$lte":
			if !compareValue(got, arg, op) {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func anyEqual(got any, list []any) bool {
	for _, v := range list {
		if valuesEqual(got, v) {
			return true
		}
	}
	return false
}

func containsValue(got any, sub string) bool {
	switch x := got.(type) {
	case string:
		return strings.Contains(x, sub)
	case []any:
		for _, v := range x {
			if s, ok := v.(string); ok && strings.Contains(s, sub) {
				return true
			}
		}
	}
	return false
}

func compareValue(got, arg any, op string) bool {
	if isNumber(got) && isNumber(arg) {
		a, b := toFloat(got), toFloat(arg)
		switch op {
		case "$gt":
			return a > b
		case "$gte":
			return a >= b
		case "$lt":
			return a < b
		case "$lte":
			return a <= b
		}
		return false
	}
	a, okA := got.(string)
	b, okB := arg.(string)
	if !okA || !okB {
		return false
	}
	switch op {
	case "$gt":
		return a > b
	case "$gte":
		return a >= b
	case "$lt":
		return a < b
	case "$lte":
		return a <= b
	}
	return false
}

// validateMatchValue проверяет операторную форму match: известные
// операторы, корректные типы операндов, компилируемый regexp.
func validateMatchValue(want any) error {
	m, ok := want.(map[string]any)
	if !ok || !isMatchOps(m) {
		return nil
	}
	for op, arg := range m {
		if !strings.HasPrefix(op, "$") {
			return fmt.Errorf("смешаны оператор и поле: %q", op)
		}
		switch op {
		case "$eq", "$ne":
			// любой скаляр/объект
		case "$in", "$nin":
			if _, ok := arg.([]any); !ok {
				return fmt.Errorf("%s: ожидался массив", op)
			}
		case "$exists":
			if _, ok := arg.(bool); !ok {
				return fmt.Errorf("%s: ожидался boolean", op)
			}
		case "$contains":
			if _, ok := arg.(string); !ok {
				return fmt.Errorf("%s: ожидалась строка", op)
			}
		case "$regex":
			pat, ok := arg.(string)
			if !ok {
				return fmt.Errorf("%s: ожидалась строка", op)
			}
			if _, err := regexp.Compile(pat); err != nil {
				return fmt.Errorf("%s: %v", op, err)
			}
		case "$gt", "$gte", "$lt", "$lte":
			if !isNumber(arg) {
				if _, ok := arg.(string); !ok {
					return fmt.Errorf("%s: ожидалось число или строка", op)
				}
			}
		default:
			return fmt.Errorf("неизвестный оператор %q", op)
		}
	}
	return nil
}

func valuesEqual(a, b any) bool {
	if isNumber(a) && isNumber(b) {
		return toFloat(a) == toFloat(b)
	}
	return reflect.DeepEqual(a, b)
}

var tmplRe = regexp.MustCompile(`\{\{\s*([a-zA-Z0-9_.-]+)\s*\}\}`)

func renderPayload(w Wire, ev Event) (map[string]any, error) {
	out := make(map[string]any, len(w.Payload))
	for key, value := range w.Payload {
		rendered, err := renderValue(value, ev)
		if err != nil {
			return nil, fmt.Errorf("wire %s: %w", w.ID, err)
		}
		out[key] = rendered
	}
	return out, nil
}

func renderValue(v any, ev Event) (any, error) {
	switch x := v.(type) {
	case string:
		return renderString(x, ev)
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, vv := range x {
			rv, err := renderValue(vv, ev)
			if err != nil {
				return nil, err
			}
			out[k] = rv
		}
		return out, nil
	case []any:
		out := make([]any, 0, len(x))
		for _, vv := range x {
			rv, err := renderValue(vv, ev)
			if err != nil {
				return nil, err
			}
			out = append(out, rv)
		}
		return out, nil
	default:
		return v, nil
	}
}

func renderString(s string, ev Event) (string, error) {
	var missing string
	out := tmplRe.ReplaceAllStringFunc(s, func(match string) string {
		key := strings.TrimSpace(tmplRe.FindStringSubmatch(match)[1])
		val, ok := resolvePath(ev, key)
		if !ok {
			missing = key
			return ""
		}
		return stringify(val)
	})
	if missing != "" {
		return "", fmt.Errorf("нет значения для {{%s}}", missing)
	}
	return out, nil
}

func stringify(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case time.Time:
		return x.Format(time.RFC3339)
	case float64:
		if x == math.Trunc(x) {
			return strconv.FormatInt(int64(x), 10)
		}
		return strconv.FormatFloat(x, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(x)
	default:
		return fmt.Sprint(x)
	}
}

// resolvePath достаёт значение из конверта или payload по точечному пути.
func resolvePath(ev Event, path string) (any, bool) {
	parts := strings.Split(path, ".")
	if len(parts) == 0 || parts[0] == "" {
		return nil, false
	}
	if parts[0] == "payload" {
		return resolveMap(ev.PayloadMap(), parts[1:])
	}
	switch parts[0] {
	case "id":
		return ev.ID, true
	case "pin":
		return ev.Pin, true
	case "v":
		return ev.V, true
	case "ts":
		return ev.TS, true
	case "session":
		return ev.Session, true
	case "project":
		return ev.Project, true
	case "harness":
		return ev.Harness, true
	case "source":
		return ev.Source, true
	case "trace_id":
		return ev.TraceID, true
	case "causation_id":
		return ev.CausationID, true
	case "revision":
		return ev.Revision, true
	}
	return resolveMap(ev.PayloadMap(), parts)
}

func resolveMap(m map[string]any, parts []string) (any, bool) {
	if m == nil {
		return nil, false
	}
	var cur any = m
	for _, p := range parts {
		mm, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		cur, ok = mm[p]
		if !ok {
			return nil, false
		}
	}
	return cur, true
}
