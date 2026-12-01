package main

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/MaximShalankin/godpack/internal/config"
)

// peak.go — peak-load windows per backend.
// Windows are stored as "HH:MM" UTC in Config.PeakWindows and evaluated in
// Moscow time (UTC+3, no DST). The Telegram answer header shows whether we are
// inside a peak window and a countdown to the nearest boundary.

// dayNames maps config day abbreviations to time.Weekday.
var dayNames = map[string]time.Weekday{
	"mon": time.Monday,
	"tue": time.Tuesday,
	"wed": time.Wednesday,
	"thu": time.Thursday,
	"fri": time.Friday,
	"sat": time.Saturday,
	"sun": time.Sunday,
}

// mskLocation returns the Moscow location (fixed UTC+3) used for evaluating
// peak windows. Falls back to FixedZone if system tzdata is unavailable.
func mskLocation() *time.Location {
	if loc, err := time.LoadLocation("Europe/Moscow"); err == nil {
		return loc
	}
	return time.FixedZone("MSK", 3*3600)
}

// parseHHMM parses "HH:MM" into minutes since midnight.
func parseHHMM(s string) (int, error) {
	parts := strings.Split(s, ":")
	if len(parts) != 2 {
		return 0, fmt.Errorf("bad time %q (want HH:MM)", s)
	}
	h, errH := strconv.Atoi(parts[0])
	m, errM := strconv.Atoi(parts[1])
	if errH != nil || errM != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, fmt.Errorf("bad time %q (want HH:MM)", s)
	}
	return h*60 + m, nil
}

// validatePeakWindow checks a PeakWindow for structural validity.
// Overnight windows (end <= start in UTC) are not supported.
func validatePeakWindow(w PeakWindow) error {
	start, err := parseHHMM(w.Start)
	if err != nil {
		return fmt.Errorf("window %s-%s: %v", w.Start, w.End, err)
	}
	end, err := parseHHMM(w.End)
	if err != nil {
		return fmt.Errorf("window %s-%s: %v", w.Start, w.End, err)
	}
	if end <= start {
		return fmt.Errorf("window %s-%s: end must be after start", w.Start, w.End)
	}
	for _, d := range w.Days {
		if _, ok := dayNames[d]; !ok {
			return fmt.Errorf("window %s-%s: unknown day %q", w.Start, w.End, d)
		}
	}
	return nil
}

// getPeakStatus returns the peak status for the backend effective in the given
// session ("пик, 1ч 55м до конца" / "не пик, 0ч 34м до конца"), or "" when the
// backend has no peak windows configured. Backend resolution
// mirrors getBackendPrefix: session.Backend -> DefaultBackend. Pure lookup —
// does NOT call saveConfig (see AGENTS.md).
func getPeakStatus(cfg *Config, shortName string, now time.Time) string {
	if cfg == nil {
		return ""
	}
	name := cfg.DefaultBackend
	if info, ok := cfg.Sessions[shortName]; ok && info != nil && info.Backend != "" {
		name = info.Backend
	}
	return peakStatusForBackend(cfg, name, now)
}

// peakStatusForBackend returns the peak status for an explicit backend name,
// or "" when the name is empty or the backend has no peak windows.
// Used by /backend to show status for every backend in the list.
func peakStatusForBackend(cfg *Config, name string, now time.Time) string {
	if cfg == nil || name == "" {
		return ""
	}
	// Градация «провайдер → модель»: peak-окна живут на
	// уровне бэкенда и наследуются всеми его моделями.
	name, _ = config.SplitBackendModel(name)
	windows, ok := cfg.PeakWindows[name]
	if !ok || len(windows) == 0 {
		return ""
	}
	return computePeakStatus(windows, now)
}

// peakActiveEndSec returns the end of the peak window that `now` falls into,
// in Moscow seconds since midnight, or -1 when off-peak. Shared by
// computePeakStatus and backendPeakEmoji.
func peakActiveEndSec(windows []PeakWindow, now time.Time) int {
	mskNow := now.In(mskLocation())
	nowSec := mskNow.Hour()*3600 + mskNow.Minute()*60 + mskNow.Second()
	wd := mskNow.Weekday()
	for _, w := range windows {
		start, end, err := peakBoundsSec(w)
		if err != nil {
			continue // invalid windows are dropped by loadConfig validation
		}
		switch {
		case start < end:
			if windowApplies(w, wd) && start <= nowSec && nowSec < end {
				return end
			}
		case start > end:
			// Окно перешло через полночь по Москве (UTC-границы могут
			// выглядеть как start < end, а после +3ч инвертироваться).
			if windowApplies(w, wd) && nowSec >= start {
				return end + 24*3600
			}
			prev := time.Weekday((int(wd) + 6) % 7)
			if windowApplies(w, prev) && nowSec < end {
				return end
			}
		}
	}
	return -1
}

// backendPeakEmoji returns the mode emoji shown next to the backend name in
// answer headers: 🔴 inside a peak window, 🟢 otherwise (off-peak, or backend
// without configured windows — always the normal mode). Returns "" when the
// backend name is empty.
func backendPeakEmoji(cfg *Config, name string, now time.Time) string {
	if cfg == nil || name == "" {
		return ""
	}
	// peak-окна наследуются моделями бэкенда
	name, _ = config.SplitBackendModel(name)
	if windows := cfg.PeakWindows[name]; len(windows) > 0 && peakActiveEndSec(windows, now) >= 0 {
		return "🔴"
	}
	return "🟢"
}

// computePeakStatus evaluates UTC "HH:MM" windows at `now` (in Moscow time) and
// returns the status string. Empty windows -> "". Pure function (testable).
func computePeakStatus(windows []PeakWindow, now time.Time) string {
	if len(windows) == 0 {
		return ""
	}
	mskNow := now.In(mskLocation())
	// Seconds since midnight in Moscow — keeps sub-minute precision for
	// membership checks and countdown ceiling.
	nowSec := mskNow.Hour()*3600 + mskNow.Minute()*60 + mskNow.Second()
	wd := mskNow.Weekday()

	// In peak if start <= now < end (end exclusive) for an applicable window.
	if end := peakActiveEndSec(windows, now); end >= 0 {
		return fmt.Sprintf("пик, %s до конца", formatCountdown(end-nowSec))
	}

	// Off-peak: find the nearest future window start, searching up to 7 days
	// ahead to cover weekday gaps (e.g. glm Friday -> next Monday).
	next := -1
	for offset := 0; offset <= 7; offset++ {
		day := (int(wd) + offset) % 7
		for _, w := range windows {
			if !windowApplies(w, time.Weekday(day)) {
				continue
			}
			start, _, err := peakBoundsSec(w)
			if err != nil {
				continue
			}
			candidate := offset*24*3600 + start
			if candidate > nowSec && (next == -1 || candidate < next) {
				next = candidate
			}
		}
		if next != -1 {
			break // the earliest boundary on this day beats any later day
		}
	}
	if next == -1 {
		return "" // no future window found — nothing to count down to
	}
	return fmt.Sprintf("не пик, %s до конца", formatCountdown(next-nowSec))
}

// formatCountdown formats a duration in seconds as "Xч Yм", always showing both
// parts (e.g. "1ч 55м", "0ч 4м"). Rounds up to whole minutes, minimum 1m.
func formatCountdown(sec int) string {
	if sec < 0 {
		sec = 0
	}
	mins := (sec + 59) / 60 // ceil
	if mins < 1 {
		mins = 1
	}
	return fmt.Sprintf("%dч %dм", mins/60, mins%60)
}

// peakBoundsSec converts a PeakWindow's UTC "HH:MM" bounds into Moscow seconds
// since midnight (the UTC+3 shift may wrap around Moscow midnight; the order
// of start/end is preserved because both bounds shift equally).
func peakBoundsSec(w PeakWindow) (startSec, endSec int, err error) {
	start, err := parseHHMM(w.Start)
	if err != nil {
		return 0, 0, err
	}
	end, err := parseHHMM(w.End)
	if err != nil {
		return 0, 0, err
	}
	return toMskSec(start), toMskSec(end), nil
}

// toMskSec converts UTC minutes-since-midnight into Moscow seconds-since-midnight.
func toMskSec(utcMinutes int) int {
	return ((utcMinutes + 3*60) % (24 * 60)) * 60
}

// windowApplies reports whether the window applies on the given weekday.
// Empty Days = every day.
func windowApplies(w PeakWindow, wd time.Weekday) bool {
	if len(w.Days) == 0 {
		return true
	}
	for _, d := range w.Days {
		if dw, ok := dayNames[d]; ok && dw == wd {
			return true
		}
	}
	return false
}
