package usage

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Report — агрегированный отчёт за окно.
type Report struct {
	Window string      `json:"window"`
	Since  time.Time   `json:"since,omitempty"`
	Until  time.Time   `json:"until"`
	Items  []Aggregate `json:"items"`
	// Rollups — суммы child-сессий (`project--iNNN`) в parent-проект.
	// Не входят в Totals повторно: это подмножество Items.
	Rollups []Aggregate `json:"rollups,omitempty"`
	Totals  Aggregate   `json:"totals"`
}

// BuildReport читает usage-файлы и собирает отчёт по окну.
func BuildReport(dir, window string, now time.Time) (Report, error) {
	since, err := WindowSince(window, now)
	if err != nil {
		return Report{}, err
	}
	if window == "" {
		window = "today"
	}
	items, err := AggregateBetween(dir, since, now)
	if err != nil {
		return Report{}, err
	}
	rep := Report{Window: window, Since: since, Until: now, Items: items}
	rep.Rollups = childRollups(items)
	for _, a := range items {
		rep.Totals.Calls += a.Calls
		rep.Totals.In += a.In
		rep.Totals.CacheRead += a.CacheRead
		rep.Totals.CacheWrite += a.CacheWrite
		rep.Totals.Out += a.Out
		rep.Totals.Think += a.Think
	}
	return rep, nil
}

// HumanTokens сокращает число токенов: 999, 1.2k, 12.4M, 1.1B.
func HumanTokens(n int64) string {
	neg := ""
	if n < 0 {
		neg = "-"
		n = -n
	}
	switch {
	case n < 1000:
		return fmt.Sprintf("%s%d", neg, n)
	case n < 1_000_000:
		return fmt.Sprintf("%s%.1fk", neg, float64(n)/1_000)
	case n < 1_000_000_000:
		return fmt.Sprintf("%s%.1fM", neg, float64(n)/1_000_000)
	default:
		return fmt.Sprintf("%s%.1fB", neg, float64(n)/1_000_000_000)
	}
}

var childProjectRe = regexp.MustCompile(`^(.+)--i[0-9]+$`)

// childRollups суммирует usage child-экземпляров в parent-проект.
// Это подмножество Items, а не дополнительная строка в Totals.
func childRollups(items []Aggregate) []Aggregate {
	groups := map[string]*Aggregate{}
	for _, a := range items {
		m := childProjectRe.FindStringSubmatch(a.Project)
		if len(m) != 2 {
			continue
		}
		key := m[1] + "\x00" + a.Backend
		agg := groups[key]
		if agg == nil {
			agg = &Aggregate{Project: m[1], Backend: a.Backend}
			groups[key] = agg
		}
		agg.Calls += a.Calls
		agg.In += a.In
		agg.CacheRead += a.CacheRead
		agg.CacheWrite += a.CacheWrite
		agg.Out += a.Out
		agg.Think += a.Think
	}
	out := make([]Aggregate, 0, len(groups))
	for _, a := range groups {
		out = append(out, *a)
	}
	sort.Slice(out, func(i, j int) bool {
		if a, b := out[i].Total(), out[j].Total(); a != b {
			return a > b
		}
		return out[i].Project < out[j].Project
	})
	return out
}

// FormatCompact — строки для Telegram/web: без выравнивания, чтобы
// читалось в пропорциональном шрифте. maxRows <= 0 — все проекты.
func FormatCompact(rep Report, maxRows int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "📊 tokens %s", rep.Window)
	if rep.Window == "today" {
		fmt.Fprintf(&b, " (%s)", rep.Until.Local().Format("2006-01-02"))
	}
	b.WriteString("\n")
	if len(rep.Items) == 0 {
		b.WriteString("нет данных — usage-файлы ещё не наполнены")
		return b.String()
	}
	rows := rep.Items
	if maxRows > 0 && len(rows) > maxRows {
		rows = rows[:maxRows]
	}
	for _, a := range rows {
		fmt.Fprintf(&b, "• %s · %s: %d calls · in %s · cr %s · out %s",
			a.Project, a.Backend, a.Calls, HumanTokens(a.In), HumanTokens(a.CacheRead), HumanTokens(a.Out))
		if a.CacheWrite > 0 {
			fmt.Fprintf(&b, " · cw %s", HumanTokens(a.CacheWrite))
		}
		b.WriteString("\n")
	}
	if maxRows > 0 && len(rep.Items) > maxRows {
		fmt.Fprintf(&b, "… ещё %d проектов\n", len(rep.Items)-maxRows)
	}
	for _, a := range rep.Rollups {
		fmt.Fprintf(&b, "↳ %s · %s (дети): %d calls · in %s · cr %s · out %s\n",
			a.Project, a.Backend, a.Calls, HumanTokens(a.In), HumanTokens(a.CacheRead), HumanTokens(a.Out))
	}
	t := rep.Totals
	fmt.Fprintf(&b, "итого: %d calls · in %s · cr %s · cw %s · out %s",
		t.Calls, HumanTokens(t.In), HumanTokens(t.CacheRead), HumanTokens(t.CacheWrite), HumanTokens(t.Out))
	return b.String()
}

// FormatTable — выровненная таблица для CLI.
func FormatTable(rep Report) string {
	var b strings.Builder
	since := "-"
	if !rep.Since.IsZero() {
		since = rep.Since.Local().Format("2006-01-02")
	}
	fmt.Fprintf(&b, "tokens %s  (%s .. %s)\n", rep.Window, since, rep.Until.Local().Format("2006-01-02"))
	if len(rep.Items) == 0 {
		b.WriteString("no data\n")
		return b.String()
	}
	fmt.Fprintf(&b, "%-24s %-10s %8s %10s %12s %10s %10s\n", "PROJECT", "BACKEND", "CALLS", "IN", "CACHE_READ", "CACHE_W", "OUT")
	for _, a := range rep.Items {
		fmt.Fprintf(&b, "%-24s %-10s %8d %10s %12s %10s %10s\n",
			truncate(a.Project, 24), truncate(a.Backend, 10), a.Calls,
			HumanTokens(a.In), HumanTokens(a.CacheRead), HumanTokens(a.CacheWrite), HumanTokens(a.Out))
	}
	if len(rep.Rollups) > 0 {
		b.WriteString("\nchild roll-up:\n")
		for _, a := range rep.Rollups {
			fmt.Fprintf(&b, "%-24s %-10s %8d %10s %12s %10s %10s\n",
				"↳ "+truncate(a.Project, 22), truncate(a.Backend, 10), a.Calls,
				HumanTokens(a.In), HumanTokens(a.CacheRead), HumanTokens(a.CacheWrite), HumanTokens(a.Out))
		}
	}
	t := rep.Totals
	fmt.Fprintf(&b, "%-35s %8d %10s %12s %10s %10s\n", "TOTAL", t.Calls,
		HumanTokens(t.In), HumanTokens(t.CacheRead), HumanTokens(t.CacheWrite), HumanTokens(t.Out))
	return b.String()
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	if n <= 1 {
		return string(r[:n])
	}
	return string(r[:n-1]) + "…"
}

// SortItems — вспомогательная сортировка по Total (для тестов/внешних
// потребителей, где items пришли не из AggregateBetween).
func SortItems(items []Aggregate) {
	sort.SliceStable(items, func(i, j int) bool {
		if a, b := items[i].Total(), items[j].Total(); a != b {
			return a > b
		}
		return items[i].Project < items[j].Project
	})
}
