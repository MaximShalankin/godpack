package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Test dates (weekdays verified): 2026-08-17 = Monday, 21 = Friday,
// 22 = Saturday, 23 = Sunday.
var (
	// glm: Mon-Fri 06:00-10:00 UTC (data)
	glmWindows = []PeakWindow{
		{Days: []string{"mon", "tue", "wed", "thu", "fri"}, Start: "06:00", End: "10:00"},
	}
	// ds: Mon-Fri 01:00-04:00 and 06:00-10:00 UTC (data; since
	// 2026-08-23 DeepSeek bills weekends uniformly off-peak — revision 2026-08-22)
	dsWindows = []PeakWindow{
		{Days: []string{"mon", "tue", "wed", "thu", "fri"}, Start: "01:00", End: "04:00"},
		{Days: []string{"mon", "tue", "wed", "thu", "fri"}, Start: "06:00", End: "10:00"},
	}
	// 20:00-22:00 UTC = 23:00-01:00 MSK: после сдвига start > end.
	mskOvernightWindows = []PeakWindow{{Start: "20:00", End: "22:00"}}
)

func utc(y int, mon time.Month, d, h, m, s int) time.Time {
	return time.Date(y, mon, d, h, m, s, 0, time.UTC)
}

func TestComputePeakStatus(t *testing.T) {
	tests := []struct {
		name    string
		windows []PeakWindow
		now     time.Time
		want    string
	}{
		// glm (Mon-Fri 06:00-10:00 UTC = 09:00-13:00 MSK)
		{"glm monday in peak mid", glmWindows, utc(2026, 8, 17, 7, 0, 0), "пик, 3ч 0м до конца"},
		{"glm monday at start", glmWindows, utc(2026, 8, 17, 6, 0, 0), "пик, 4ч 0м до конца"},
		{"glm monday at end (exclusive)", glmWindows, utc(2026, 8, 17, 10, 0, 0), "не пик, 20ч 0м до конца"},
		{"glm countdown 1h55m", glmWindows, utc(2026, 8, 17, 8, 5, 0), "пик, 1ч 55м до конца"},
		{"glm before peak 34m", glmWindows, utc(2026, 8, 17, 5, 26, 0), "не пик, 0ч 34м до конца"},
		{"glm ceil to 1m", glmWindows, utc(2026, 8, 17, 9, 59, 30), "пик, 0ч 1м до конца"},
		{"glm saturday -> monday 47h", glmWindows, utc(2026, 8, 22, 7, 0, 0), "не пик, 47ч 0м до конца"},
		{"glm friday after peak -> monday 65h", glmWindows, utc(2026, 8, 21, 13, 0, 0), "не пик, 65ч 0м до конца"},
		// ds (every day, two windows)
		{"ds in first window", dsWindows, utc(2026, 8, 17, 2, 0, 0), "пик, 2ч 0м до конца"},
		{"ds first window end (exclusive)", dsWindows, utc(2026, 8, 17, 4, 0, 0), "не пик, 2ч 0м до конца"},
		{"ds between windows", dsWindows, utc(2026, 8, 17, 5, 0, 0), "не пик, 1ч 0м до конца"},
		{"ds sunday night -> monday 01:00", dsWindows, utc(2026, 8, 23, 23, 0, 0), "не пик, 2ч 0м до конца"},
		{"ds in second window", dsWindows, utc(2026, 8, 17, 7, 0, 0), "пик, 3ч 0м до конца"},
		{"ds saturday off-peak (2026-08-23 rules) -> monday 42h", dsWindows, utc(2026, 8, 22, 7, 0, 0), "не пик, 42ч 0м до конца"},
		// Окно пересекает полночь по Москве: 20:00-22:00 UTC = 23:00-01:00 MSK.
		{"msk overnight before midnight", mskOvernightWindows, utc(2026, 8, 17, 20, 30, 0), "пик, 1ч 30м до конца"},
		{"msk overnight after midnight", mskOvernightWindows, utc(2026, 8, 17, 21, 30, 0), "пик, 0ч 30м до конца"},
		{"msk overnight after end", mskOvernightWindows, utc(2026, 8, 17, 22, 30, 0), "не пик, 21ч 30м до конца"},
		// edge cases
		{"no windows", []PeakWindow{}, utc(2026, 8, 17, 7, 0, 0), ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := computePeakStatus(tt.windows, tt.now)
			if got != tt.want {
				t.Errorf("computePeakStatus(...) = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestFormatCountdown(t *testing.T) {
	tests := []struct {
		sec  int
		want string
	}{
		{0, "0ч 1м"},
		{30, "0ч 1м"},
		{60, "0ч 1м"},
		{61, "0ч 2м"},
		{240, "0ч 4м"},
		{3600, "1ч 0м"},
		{6900, "1ч 55м"},
		{10380, "2ч 53м"},
		{169200, "47ч 0м"}, // glm saturday -> monday
		{234000, "65ч 0м"}, // glm friday -> monday
		{-5, "0ч 1м"},
	}

	for _, tt := range tests {
		if got := formatCountdown(tt.sec); got != tt.want {
			t.Errorf("formatCountdown(%d) = %q, want %q", tt.sec, got, tt.want)
		}
	}
}

func TestParseHHMM(t *testing.T) {
	tests := []struct {
		in      string
		want    int
		wantErr bool
	}{
		{"06:00", 360, false},
		{"6:00", 360, false},
		{"00:00", 0, false},
		{"23:59", 1439, false},
		{"bad", 0, true},
		{"24:00", 0, true},
		{"06:60", 0, true},
		{"6", 0, true},
		{"06:00:00", 0, true},
	}

	for _, tt := range tests {
		got, err := parseHHMM(tt.in)
		if (err != nil) != tt.wantErr {
			t.Errorf("parseHHMM(%q) err = %v, wantErr %v", tt.in, err, tt.wantErr)
			continue
		}
		if err == nil && got != tt.want {
			t.Errorf("parseHHMM(%q) = %d, want %d", tt.in, got, tt.want)
		}
	}
}

func TestValidatePeakWindow(t *testing.T) {
	tests := []struct {
		name    string
		w       PeakWindow
		wantErr bool
	}{
		{"valid every day", PeakWindow{Start: "01:00", End: "04:00"}, false},
		{"valid weekdays", PeakWindow{Days: []string{"mon", "fri"}, Start: "06:00", End: "10:00"}, false},
		{"end equals start", PeakWindow{Start: "06:00", End: "06:00"}, true},
		{"end before start", PeakWindow{Start: "10:00", End: "06:00"}, true},
		{"bad start", PeakWindow{Start: "bad", End: "10:00"}, true},
		{"bad end", PeakWindow{Start: "06:00", End: "25:00"}, true},
		{"unknown day", PeakWindow{Days: []string{"foo"}, Start: "01:00", End: "02:00"}, true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validatePeakWindow(tt.w)
			if (err != nil) != tt.wantErr {
				t.Errorf("validatePeakWindow(%+v) err = %v, wantErr %v", tt.w, err, tt.wantErr)
			}
		})
	}
}

// TestGetPeakStatus uses in-memory Configs only — getPeakStatus is a pure
// lookup and must not touch ~/.godpack.json (CLAUDE.md rule).
func TestGetPeakStatus(t *testing.T) {
	cfg := &Config{
		DefaultBackend: "glm",
		PeakWindows: map[string][]PeakWindow{
			"glm": glmWindows,
			"ds":  dsWindows,
		},
		Sessions: map[string]*SessionInfo{
			"ds-session":  {Backend: "ds"},
			"gpu-session": {Backend: "gpu"},
			"glm-session": {Backend: "glm"},
		},
	}

	tests := []struct {
		name      string
		cfg       *Config
		session   string
		now       time.Time
		wantEmpty bool
		want      string
	}{
		{"nil config", nil, "x", utc(2026, 8, 17, 7, 0, 0), true, ""},
		{"default backend glm in peak", cfg, "untagged", utc(2026, 8, 17, 7, 0, 0), false, "пик, 3ч 0м до конца"},
		{"session override ds (glm would be off-peak)", cfg, "ds-session", utc(2026, 8, 17, 2, 0, 0), false, "пик, 2ч 0м до конца"},
		{"session override glm off-peak", cfg, "glm-session", utc(2026, 8, 17, 5, 26, 0), false, "не пик, 0ч 34м до конца"},
		{"backend without windows -> empty", cfg, "gpu-session", utc(2026, 8, 17, 7, 0, 0), true, ""},
		{"default backend without windows -> empty", &Config{DefaultBackend: "gpu"}, "x", utc(2026, 8, 17, 7, 0, 0), true, ""},
		{"no backend at all -> empty", &Config{}, "x", utc(2026, 8, 17, 7, 0, 0), true, ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := getPeakStatus(tt.cfg, tt.session, tt.now)
			if tt.wantEmpty {
				if got != "" {
					t.Errorf("getPeakStatus(...) = %q, want empty", got)
				}
				return
			}
			if got != tt.want {
				t.Errorf("getPeakStatus(...) = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestPeakStatusForBackend(t *testing.T) {
	cfg := &Config{
		PeakWindows: map[string][]PeakWindow{
			"glm": glmWindows,
			"ds":  dsWindows,
		},
	}
	tests := []struct {
		name      string
		cfg       *Config
		backend   string
		now       time.Time
		wantEmpty bool
		want      string
	}{
		{"explicit glm in peak", cfg, "glm", utc(2026, 8, 17, 7, 0, 0), false, "пик, 3ч 0м до конца"},
		{"explicit ds in peak", cfg, "ds", utc(2026, 8, 17, 2, 0, 0), false, "пик, 2ч 0м до конца"},
		{"unknown backend -> empty", cfg, "gpu", utc(2026, 8, 17, 7, 0, 0), true, ""},
		{"empty name -> empty", cfg, "", utc(2026, 8, 17, 7, 0, 0), true, ""},
		{"nil config -> empty", nil, "glm", utc(2026, 8, 17, 7, 0, 0), true, ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := peakStatusForBackend(tt.cfg, tt.backend, tt.now)
			if tt.wantEmpty {
				if got != "" {
					t.Errorf("peakStatusForBackend(...) = %q, want empty", got)
				}
				return
			}
			if got != tt.want {
				t.Errorf("peakStatusForBackend(...) = %q, want %q", got, tt.want)
			}
		})
	}
}

// TestBackendPeakEmoji checks the header mode emoji: 🔴 in peak, 🟢 off-peak
// or without windows (revision 2026-08-22).
func TestBackendPeakEmoji(t *testing.T) {
	qwenWindows := []PeakWindow{{Days: []string{}, Start: "00:00", End: "14:00"}}
	cfg := &Config{
		PeakWindows: map[string][]PeakWindow{
			"glm":  glmWindows,
			"ds":   dsWindows,
			"qwen": qwenWindows,
		},
	}
	tests := []struct {
		name    string
		cfg     *Config
		backend string
		now     time.Time
		want    string
	}{
		{"glm in peak -> red", cfg, "glm", utc(2026, 8, 17, 7, 0, 0), "🔴"},
		{"glm saturday off-peak -> green", cfg, "glm", utc(2026, 8, 22, 7, 0, 0), "🟢"},
		{"ds in peak -> red", cfg, "ds", utc(2026, 8, 17, 2, 0, 0), "🔴"},
		{"ds between windows -> green", cfg, "ds", utc(2026, 8, 17, 5, 0, 0), "🟢"},
		{"ds saturday off-peak (2026-08-23 rules) -> green", cfg, "ds", utc(2026, 8, 22, 7, 0, 0), "🟢"},
		{"qwen 00:00 UTC at start -> red", cfg, "qwen", utc(2026, 8, 17, 0, 0, 0), "🔴"},
		{"qwen 13:59 UTC -> red", cfg, "qwen", utc(2026, 8, 17, 13, 59, 0), "🔴"},
		{"qwen 14:00 UTC at end (exclusive) -> green", cfg, "qwen", utc(2026, 8, 17, 14, 0, 0), "🟢"},
		{"qwen 23:00 UTC off-peak -> green", cfg, "qwen", utc(2026, 8, 17, 23, 0, 0), "🟢"},
		{"backend without windows -> green", cfg, "gpu", utc(2026, 8, 17, 7, 0, 0), "🟢"},
		{"empty name -> empty", cfg, "", utc(2026, 8, 17, 7, 0, 0), ""},
		{"nil config -> empty", nil, "glm", utc(2026, 8, 17, 7, 0, 0), ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := backendPeakEmoji(tt.cfg, tt.backend, tt.now); got != tt.want {
				t.Errorf("backendPeakEmoji(%q) = %q, want %q", tt.backend, got, tt.want)
			}
		})
	}
}

// TestGetBackendPrefix checks the header prefix with the peak mode emoji
// (revision 2026-08-22). Pure lookup — no config file access.
func TestGetBackendPrefix(t *testing.T) {
	cfg := &Config{
		DefaultBackend: "glm",
		Backends: map[string]map[string]string{
			"glm":  {},
			"qwen": {},
			"gpu":  {},
		},
		PeakWindows: map[string][]PeakWindow{
			"glm":  glmWindows,
			"qwen": {{Days: []string{}, Start: "00:00", End: "14:00"}},
		},
		Sessions: map[string]*SessionInfo{
			"qwen-session": {Backend: "qwen"},
			"gpu-session":  {Backend: "gpu"},
		},
	}
	tests := []struct {
		name    string
		cfg     *Config
		session string
		now     time.Time
		want    string
	}{
		{"glm default in peak", cfg, "untagged", utc(2026, 8, 17, 7, 0, 0), "[glm 🔴] "},
		{"glm default off-peak", cfg, "untagged", utc(2026, 8, 22, 7, 0, 0), "[glm 🟢] "},
		{"session qwen in peak", cfg, "qwen-session", utc(2026, 8, 17, 7, 0, 0), "[qwen 🔴] "},
		{"backend without windows -> green", cfg, "gpu-session", utc(2026, 8, 17, 7, 0, 0), "[gpu 🟢] "},
		{"no backend -> empty", &Config{}, "x", utc(2026, 8, 17, 7, 0, 0), ""},
		{"nil config -> empty", nil, "x", utc(2026, 8, 17, 7, 0, 0), ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := getBackendPrefix(tt.cfg, tt.session, tt.now); got != tt.want {
				t.Errorf("getBackendPrefix(...) = %q, want %q", got, tt.want)
			}
		})
	}
}

// TestFormatBackendStatusAt checks the /backend message layout with peak
// status (revision 2026-08-17). Fixed timestamp, no file access.
func TestFormatBackendStatusAt(t *testing.T) {
	cfg := &Config{
		DefaultBackend: "glm",
		PeakWindows: map[string][]PeakWindow{
			"glm": glmWindows,
			"ds":  dsWindows,
		},
		Backends: map[string]map[string]string{
			"glm": {"ANTHROPIC_BASE_URL": "https://api.z.ai/api/anthropic", "ANTHROPIC_DEFAULT_SONNET_MODEL": "glm-5.1"},
			"ds":  {"ANTHROPIC_BASE_URL": "https://api.deepseek.com/anthropic", "ANTHROPIC_DEFAULT_SONNET_MODEL": "deepseek-v4-pro[1m]"},
			"gpu": {"ANTHROPIC_BASE_URL": "http://127.0.0.1:8003", "ANTHROPIC_DEFAULT_SONNET_MODEL": "qwen36-nvfp4"},
		},
		Sessions: map[string]*SessionInfo{
			"ds-session":  {Backend: "ds"},
			"gpu-session": {Backend: "gpu"},
		},
	}

	// Monday 02:00 UTC: ds inside its first window (01:00-04:00), glm off-peak
	// (its window starts at 06:00, 4h away).
	now := utc(2026, 8, 17, 2, 0, 0)

	t.Run("session override ds", func(t *testing.T) {
		out := formatBackendStatusAt(cfg, "ds-session", now)
		for _, want := range []string{
			"🔌 Backend: ds 🔴 (пик, 2ч 0м до конца)\n",
			"Source: session (default: glm)\n",
			"• ds 🔴 — https://api.deepseek.com/anthropic (deepseek-v4-pro[1m]) (пик, 2ч 0м до конца)\n",
			"• glm 🟢 — https://api.z.ai/api/anthropic (glm-5.1) (не пик, 4ч 0м до конца)\n",
			"• gpu 🟢 — http://127.0.0.1:8003 (qwen36-nvfp4)\n",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("formatBackendStatusAt output missing %q\nfull output:\n%s", want, out)
			}
		}
	})

	t.Run("default backend glm", func(t *testing.T) {
		out := formatBackendStatusAt(cfg, "untagged", now)
		if !strings.Contains(out, "🔌 Backend: glm 🟢 (не пик, 4ч 0м до конца)\n") {
			t.Errorf("default backend line missing peak status\nfull output:\n%s", out)
		}
		if !strings.Contains(out, "Source: default (default: glm)\n") {
			t.Errorf("source line wrong\nfull output:\n%s", out)
		}
	})

	t.Run("backend without windows has no suffix", func(t *testing.T) {
		out := formatBackendStatusAt(cfg, "gpu-session", now)
		if !strings.Contains(out, "🔌 Backend: gpu 🟢\n") {
			t.Errorf("gpu line should have green emoji and no peak suffix\nfull output:\n%s", out)
		}
	})

	t.Run("no backends configured", func(t *testing.T) {
		out := formatBackendStatusAt(&Config{}, "x", now)
		if !strings.Contains(out, "🔌 Backend: (none)\n") {
			t.Errorf("(none) line missing\nfull output:\n%s", out)
		}
		if !strings.Contains(out, "No backends configured") {
			t.Errorf("empty-backends note missing\nfull output:\n%s", out)
		}
	})
}

// TestLoadConfigPeakWindowsValidation checks that loadConfig drops invalid
// windows (warn-only). Uses tmp HOME per CLAUDE.md — never
// touches the real ~/.godpack.json.
func TestLoadConfigPeakWindowsValidation(t *testing.T) {
	home := isolateHome(t)

	cfgJSON := `{
		"enabled": true,
		"peak_windows": {
			"glm": [
				{"days": ["mon", "fri"], "start": "06:00", "end": "10:00"},
				{"days": [], "start": "10:00", "end": "06:00"},
				{"days": [], "start": "bad", "end": "10:00"},
				{"days": ["foo"], "start": "01:00", "end": "02:00"}
			],
			"ds": [
				{"days": [], "start": "01:00", "end": "04:00"}
			]
		}
	}`
	if err := os.WriteFile(filepath.Join(home, ".godpack.json"), []byte(cfgJSON), 0600); err != nil {
		t.Fatalf("write tmp config: %v", err)
	}

	cfg, err := loadConfig()
	if err != nil {
		t.Fatalf("loadConfig: %v", err)
	}

	glm, ok := cfg.PeakWindows["glm"]
	if !ok || len(glm) != 1 {
		t.Fatalf("glm windows after validation = %v, want exactly 1 valid window", glm)
	}
	if len(glm[0].Days) != 2 || glm[0].Start != "06:00" {
		t.Errorf("glm window = %+v, want the mon/fri 06:00-10:00 one kept", glm[0])
	}
	ds, ok := cfg.PeakWindows["ds"]
	if !ok || len(ds) != 1 {
		t.Errorf("ds windows after validation = %v, want exactly 1", ds)
	}
}
