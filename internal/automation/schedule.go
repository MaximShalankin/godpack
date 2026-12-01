package automation

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	tconfig "github.com/MaximShalankin/godpack/internal/config"
)

// OutcomeEmoji maps a state outcome to the card glyph.
var OutcomeEmoji = map[string]string{
	OutcomeExecuted:     "✅",
	OutcomeError:        "❌",
	OutcomeSkippedLate:  "⏭",
	OutcomeSkippedPeak:  "⏭",
	OutcomeDeferredBusy: "⏳",
	OutcomeDeferredPeak: "⏳",
}

// Find — lookup по имени в переданном конфиге.
func Find(cfg *tconfig.Config, name string) *tconfig.Automation {
	for i := range cfg.Automations {
		if cfg.Automations[i].Name == name {
			return &cfg.Automations[i]
		}
	}
	return nil
}

// FormatSchedule renders "daily 09:00" / "mon,wed,fri 18:30" for
// messages and /schedule.
func FormatSchedule(a tconfig.Automation) string {
	at := a.Trigger.At
	if len(a.Trigger.Days) == 0 {
		return "daily " + at
	}
	return strings.Join(a.Trigger.Days, ",") + " " + at
}

// NextRun finds the next future window (до 8 дней вперёд).
func NextRun(a tconfig.Automation, now time.Time) time.Time {
	atMin, err := parseHHMM(a.Trigger.At)
	if err != nil {
		return time.Time{}
	}
	for d := 0; d < 8; d++ {
		day := now.AddDate(0, 0, d)
		if !DayApplies(a, day.Weekday()) {
			continue
		}
		t := time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, now.Location()).
			Add(time.Duration(atMin) * time.Minute)
		if t.After(now) {
			return t
		}
	}
	return time.Time{}
}

// FormatDayRel renders a run time relative to now («сегодня 09:00»).
func FormatDayRel(t time.Time, now time.Time) string {
	day := func(x time.Time) string { return x.Format("02.01") }
	switch day(t) {
	case day(now):
		return "сегодня " + t.Format("15:04")
	case day(now.AddDate(0, 0, 1)):
		return "завтра " + t.Format("15:04")
	default:
		return t.Format("02.01 15:04")
	}
}

// FormatCard renders the /schedule card for one automation.
func FormatCard(cfg *tconfig.Config, a tconfig.Automation, st State, now time.Time) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "⏰ [%s] %s — %s → %s %s", ScopeLabel(a), a.Name, FormatSchedule(a), a.Action.Type, a.Action.Session)
	backend := a.Action.Backend
	if backend == "" {
		backend = cfg.DefaultBackend
	}
	var flags []string
	if backend != "" {
		flags = append(flags, "backend: "+backend)
	}
	if a.Action.AvoidPeak {
		flags = append(flags, "avoid_peak")
	}
	if a.Action.MaxLateMin > 0 {
		flags = append(flags, fmt.Sprintf("max_late %dм", a.Action.MaxLateMin))
	}
	if len(flags) > 0 {
		fmt.Fprintf(&sb, "\n   %s", strings.Join(flags, " · "))
	}
	if st.LastDue != 0 {
		emoji := OutcomeEmoji[st.LastOutcome]
		fmt.Fprintf(&sb, "\n   последний: %s %s %s",
			time.Unix(st.LastDue, 0).Format("02.01 15:04"), emoji, st.LastOutcome)
	} else {
		sb.WriteString("\n   последний: —")
	}
	if next := NextRun(a, now); !next.IsZero() && a.Enabled {
		fmt.Fprintf(&sb, "\n   следующий: %s", FormatDayRel(next, now))
	}
	if !a.Enabled {
		sb.WriteString("\n   ⏸ выключена")
	}
	return sb.String()
}

// EditField applies a single-field edit with per-field validation.
func EditField(c *tconfig.Config, name, field, value string) error {
	a := Find(c, name)
	if a == nil {
		return fmt.Errorf("автоматика %q не найдена", name)
	}
	switch field {
	case "time":
		if _, err := parseHHMM(value); err != nil {
			return err
		}
		a.Trigger.At = value
	case "days":
		if value == "daily" {
			a.Trigger.Days = nil
			break
		}
		var days []string
		if value == "weekdays" {
			days = []string{"mon", "tue", "wed", "thu", "fri"}
		} else {
			for _, d := range strings.Split(value, ",") {
				if _, ok := dayNames[d]; !ok {
					return fmt.Errorf("неизвестный день %q", d)
				}
				days = append(days, d)
			}
		}
		a.Trigger.Days = days
	case "backend":
		if value != "" && value != "-" {
			//: адрес может быть градацией "qwen/flash".
			if !tconfig.BackendKnown(c, value) {
				return fmt.Errorf("backend %q не в backends", value)
			}
			a.Action.Backend = value
		} else {
			a.Action.Backend = ""
		}
	case "workdir":
		if !filepath.IsAbs(value) {
			return fmt.Errorf("workdir должен быть абсолютным путём")
		}
		a.Action.Workdir = value
	case "avoid_peak":
		switch value {
		case "on", "true", "1":
			a.Action.AvoidPeak = true
		case "off", "false", "0":
			a.Action.AvoidPeak = false
		default:
			return fmt.Errorf("avoid_peak: on|off")
		}
	case "max_late":
		n, err := strconv.Atoi(value)
		if err != nil || n < 0 {
			return fmt.Errorf("max_late: неотрицательное число минут")
		}
		a.Action.MaxLateMin = n
	default:
		return fmt.Errorf("неизвестное поле %q (time|days|backend|workdir|avoid_peak|max_late)", field)
	}
	return nil
}

// ParseJSON parses, strictly validates and returns automations from JSON
// (единый путь: текстовое сообщение, /schedule add {…}, .json документ —
// ; та же схема у инбокса). Upsert в конфиг делает
// вызывающий (main, через withConfigUpdate).
//
// Строгость «в стиле pydantic»: неизвестные поля — ошибка (ловит опечатки
// вроде "work_dir"), каждая автоматика прогоняется через Problems с
// понятными текстами. Возвращает (валидные автоматики, проблемы по каждой,
// фатальную ошибку разбора). Импорт всегда включает автоматику (enabled=true)
// — выключение кнопкой.
func ParseJSON(cfg *tconfig.Config, data []byte) (valid []tconfig.Automation, problems []string, fatal error) {
	parse := func(dst interface{}) error {
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.DisallowUnknownFields()
		return dec.Decode(dst)
	}

	var list []tconfig.Automation
	if err := parse(&list); err != nil {
		var single tconfig.Automation
		if err2 := parse(&single); err2 != nil {
			return nil, nil, fmt.Errorf("не JSON автоматики: %v\n(нужен объект или массив с полями name/trigger/action; неизвестные поля — ошибка)", err2)
		}
		list = []tconfig.Automation{single}
	}
	if len(list) == 0 {
		return nil, nil, fmt.Errorf("пустой список автоматик")
	}

	home, _ := os.UserHomeDir()
	seenInBatch := map[string]bool{}
	for i := range list {
		a := list[i]
		label := a.Name
		if label == "" {
			label = fmt.Sprintf("#%d", i+1)
		}
		// ~ в workdir не разворачивается tmux'ом — делаем это здесь.
		if strings.HasPrefix(a.Action.Workdir, "~/") {
			a.Action.Workdir = filepath.Join(home, a.Action.Workdir[2:])
		}
		//: scope явный, но для старых JSON без него
		// выводим project из action.session; personal остаётся personal.
		a.Scope = strings.ToLower(strings.TrimSpace(a.Scope))
		a.Project = strings.TrimSpace(a.Project)
		switch a.Scope {
		case "":
			if a.Action.Session != "" {
				a.Scope = tconfig.AutomationScopeProject
				if a.Project == "" {
					a.Project = a.Action.Session
				}
			} else {
				a.Scope = tconfig.AutomationScopePersonal
			}
		case tconfig.AutomationScopeProject:
			if a.Project == "" && a.Action.Session != "" {
				a.Project = a.Action.Session
			}
		}
		probs := Problems(cfg, &a)
		if seenInBatch[a.Name] {
			probs = append(probs, "дубликат name внутри файла")
		}
		seenInBatch[a.Name] = true
		if len(probs) > 0 {
			for _, p := range probs {
				problems = append(problems, fmt.Sprintf("• %s: %s", label, p))
			}
			continue
		}
		a.Enabled = true // импорт = намерение включить
		valid = append(valid, a)
	}
	return valid, problems, nil
}
