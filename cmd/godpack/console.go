package main

// Терминальная консоль оператора (F5): `godpack console` —
// read-only TUI поверх status feed. Живой режим читает
// ~/.godpack-status.json раз в 2 с; режим replay: `--feed-file=<path>`
// читает указанный снимок (F8 подложит туда записи).
//
// Правила читателя (docs/status-feed-v1.md): валидация через
// statusfeed.ReadSnapshot, плашки stale/dead/invalid вместо пустого экрана.
// Приёмка: C1 (сводка учитывает все сессии снимка) и C2 (все question/error
// видны без прокрутки либо учтены счётчиком «+N срочных»).
//
// Зависимости — только stdlib: raw-режим терминала через `stty`
// (восстанавливается на выходе), размер — `stty size`.

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/MaximShalankin/godpack/internal/statusfeed"
)

const consoleRefresh = 2 * time.Second

// consoleRows — плоская модель одной строки консоли (тестируемо).
type consoleRow struct {
	State   statusfeed.State
	Session string
	Backend string
	Peak    bool
	Age     string // «—» если событий не было
	Summary string
}

// stateGlyph — компактная ASCII-метка состояния (ширина стабильна, emoji
// плавают по терминалам). Цвет — отдельно, в stateColor.
func stateGlyph(s statusfeed.State) string {
	switch s {
	case statusfeed.StateQuestion:
		return "[?] QUESTION"
	case statusfeed.StateError:
		return "[!] ERROR"
	case statusfeed.StateWorking:
		return "[~] working"
	case statusfeed.StateDraft:
		return "[*] draft"
	case statusfeed.StateIdle:
		return "[.] idle"
	case statusfeed.StateDone:
		return "[ ] done"
	case statusfeed.StateUnknown:
		return "[%] UNKNOWN"
	}
	return "[?] ?"
}

func stateColor(s statusfeed.State) string {
	switch s {
	case statusfeed.StateQuestion:
		return "\033[33;1m" // жирный жёлтый
	case statusfeed.StateError:
		return "\033[31;1m" // жирный красный
	case statusfeed.StateWorking:
		return "\033[32m" // зелёный
	case statusfeed.StateDraft:
		return "\033[36m" // циан
	case statusfeed.StateUnknown:
		return "\033[35m" // маджента
	case statusfeed.StateDone:
		return "\033[2m" // тускло
	}
	return "\033[0m"
}

const ansiReset = "\033[0m"

// sortConsoleRows — attention-first: ранг состояния (таблица 7.2), внутри —
// свежесть last_event_at (nil в конце), затем session_id (стабильность).
func sortConsoleRows(rows []consoleRow) {
	sort.SliceStable(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		ra, rb := a.State.Rank(), b.State.Rank()
		if ra != rb {
			return ra < rb
		}
		if a.Age != b.Age {
			// «—» (нет событий) — ниже всех внутри ранга.
			if a.Age == "—" {
				return false
			}
			if b.Age == "—" {
				return true
			}
			return a.Age < b.Age
		}
		return a.Session < b.Session
	})
}

// formatAge — человекочитаемый возраст последнего события.
func formatAge(lastEvent *time.Time, now time.Time) string {
	if lastEvent == nil {
		return "—"
	}
	d := now.Sub(*lastEvent)
	if d < 0 {
		d = 0
	}
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh%02dm", int(d.Hours()), int(d.Minutes())%60)
	default:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
}

// cutRunes — обрезка по ширине в рунах (session_id бывают длинными).
func cutRunes(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	if max <= 1 {
		return string(r[:max])
	}
	return string(r[:max-1]) + "…"
}

// buildRows — снимок → отсортированные строки.
func buildRows(snap *statusfeed.Snapshot, now time.Time) []consoleRow {
	rows := make([]consoleRow, 0, len(snap.Sessions))
	for _, s := range snap.Sessions {
		rows = append(rows, consoleRow{
			State:   s.State,
			Session: s.SessionID,
			Backend: s.Backend,
			Peak:    s.Peak,
			Age:     formatAge(s.LastEventAt, now),
			Summary: s.Summary,
		})
	}
	sortConsoleRows(rows)
	return rows
}

// countUrgent — срочные строки (C2): question/error обязаны быть видны
// без прокрутки или учтены счётчиком.
func countUrgent(rows []consoleRow) int {
	n := 0
	for _, r := range rows {
		if r.State == statusfeed.StateQuestion || r.State == statusfeed.StateError {
			n++
		}
	}
	return n
}

// summaryLine — строка сводки (C1): счётчики по состояниям, всего в снимке.
func summaryLine(snap *statusfeed.Snapshot) string {
	counts := map[statusfeed.State]int{}
	for _, s := range snap.Sessions {
		counts[s.State]++
	}
	parts := []string{}
	for _, st := range []statusfeed.State{
		statusfeed.StateQuestion, statusfeed.StateError, statusfeed.StateDraft,
		statusfeed.StateUnknown, statusfeed.StateWorking, statusfeed.StateIdle,
		statusfeed.StateDone,
	} {
		if n := counts[st]; n > 0 {
			parts = append(parts, fmt.Sprintf("%s:%d", st, n))
		}
	}
	return fmt.Sprintf("всего %d · %s", len(snap.Sessions), strings.Join(parts, " "))
}

// renderConsole — чистый рендер кадра (без ANSI-управления экраном), для
// тестов и для отладки. height — число строк терминала; page — 0-based.
// Возвращает текст кадра и число страниц.
func renderConsole(res statusfeed.ReadResult, width, height, page int, now time.Time) (string, int) {
	var b strings.Builder

	// Шапка: время + состояние фиды (правила читателей контракта).
	header := fmt.Sprintf("godpack console · %s", now.Format("15:04:05"))
	if res.Replay {
		header += " · ▶ REPLAY"
	}
	if res.ReplayEnded {
		header += " · конец записи"
	}
	header += " · q=выход n/p=страницы\n"
	b.WriteString(header)
	switch res.Status {
	case statusfeed.ReadInvalid:
		b.WriteString(fmt.Sprintf("\033[31;1m❌ ФИДА НЕДОСТУПНА: %s\033[0m\n", res.Reason))
		return b.String(), 1
	case statusfeed.ReadDead:
		b.WriteString(fmt.Sprintf("\033[31;1m⏸ ДАННЫЕ МЁРТВЫЕ (возраст %s) — writer не публикует\033[0m\n",
			res.Age.Round(time.Second)))
		return b.String(), 1
	case statusfeed.ReadStale:
		b.WriteString(fmt.Sprintf("\033[33m⏳ данные устарели (%s)\033[0m\n",
			res.Age.Round(time.Second)))
	}

	snap := res.Snapshot
	rows := buildRows(snap, now)
	urgent := countUrgent(rows)

	// Компоновка: шапка + строка сводки + футер = 4 строки хрома.
	pageRows := height - 4
	if pageRows < 1 {
		pageRows = 1
	}
	pages := (len(rows) + pageRows - 1) / pageRows
	if pages == 0 {
		pages = 1
	}
	if page >= pages {
		page = pages - 1
	}
	if page < 0 {
		page = 0
	}
	lo, hi := page*pageRows, (page+1)*pageRows
	if hi > len(rows) {
		hi = len(rows)
	}

	// C2: срочные ниже фолда — постоянный счётчик.
	hiddenUrgent := 0
	for i, r := range rows {
		if (r.State == statusfeed.StateQuestion || r.State == statusfeed.StateError) && (i < lo || i >= hi) {
			hiddenUrgent++
		}
	}

	// Таблица.
	sessW := width - 48
	if sessW < 12 {
		sessW = 12
	}
	for _, r := range rows[lo:hi] {
		peak := " "
		if r.Peak {
			peak = "▲"
		}
		line := fmt.Sprintf("%s%-12s%s %-*s %-5s%s %-6s %s",
			stateColor(r.State), stateGlyph(r.State), ansiReset,
			sessW, cutRunes(r.Session, sessW),
			r.Backend, peak, r.Age,
			cutRunes(r.Summary, width-sessW-48+12))
		b.WriteString(line + "\n")
	}

	// Сводка (C1) + счётчик скрытых срочных (C2).
	b.WriteString(summaryLine(snap))
	if hiddenUrgent > 0 {
		b.WriteString(fmt.Sprintf("  \033[31;1m+%d срочных скрыто\033[0m", hiddenUrgent))
	}
	if pages > 1 {
		b.WriteString(fmt.Sprintf("  · стр %d/%d", page+1, pages))
	}
	b.WriteString(fmt.Sprintf("  · срочных %d\n", urgent))
	return b.String(), pages
}

// --- терминал (stdlib only) ---

// terminalSize — размер через `stty size` (stdout "rows cols").
// Stdin обязателен: без него дочерний stty читает /dev/null и всегда
// падает в fallback 24×80 (F6 follow-up).
func terminalSize() (rows, cols int) {
	cmd := exec.Command("stty", "size")
	cmd.Stdin = os.Stdin
	out, err := cmd.Output()
	if err == nil {
		parts := strings.Fields(string(out))
		if len(parts) == 2 {
			r, rerr := strconv.Atoi(parts[0])
			c, cerr := strconv.Atoi(parts[1])
			if rerr == nil && cerr == nil && r > 0 && c > 0 {
				return r, c
			}
		}
	}
	return 24, 80
}

// rawMode включает cbreak (не raw): ввод по байтам без эха, но output
// post-processing (onlcr) остаётся — иначе \n в кадре не возвращает курсор
// в начало строки. Stdin обязателен по той же причине, что и в terminalSize.
func rawMode() (restore func()) {
	set := exec.Command("stty", "-icanon", "-echo")
	set.Stdin = os.Stdin
	_ = set.Run()
	return func() {
		reset := exec.Command("stty", "sane")
		reset.Stdin = os.Stdin
		_ = reset.Run()
	}
}

// runConsole — цикл TUI. feedPath — снимок или recording-файл ("" →
// ~/.godpack-status.json); replaySpeed применяется только к записи.
func runConsole(feedPath string, replaySpeed float64) {
	if feedPath == "" {
		feedPath = dataFile(".godpack-status.json") // Р3.2
	}
	source := statusfeed.OpenSource(feedPath, replaySpeed)

	restore := rawMode()
	defer restore()
	sigc := make(chan os.Signal, 1)
	signal.Notify(sigc, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(sigc)

	keys := make(chan byte, 8)
	go func() {
		buf := make([]byte, 1)
		for {
			if _, err := os.Stdin.Read(buf); err != nil {
				return
			}
			keys <- buf[0]
		}
	}()

	page := 0
	ticker := time.NewTicker(consoleRefresh)
	defer ticker.Stop()
	for {
		rows, cols := terminalSize()
		res := source.Read(time.Now())
		frame, pages := renderConsole(res, cols, rows, page, time.Now())
		// Очистка экрана + курсор в начало.
		io.WriteString(os.Stdout, "\033[2J\033[H"+frame)
		if page >= pages {
			page = pages - 1
		}

		select {
		case <-sigc:
			return
		case k := <-keys:
			switch k {
			case 'q', 'Q', 3: // q / Ctrl-C
				return
			case 'n', ' ':
				page++
			case 'p':
				page--
			}
		case <-ticker.C:
		}
	}
}
