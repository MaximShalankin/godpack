package main

//: градация бэкендов «провайдер → модель» — командный слой:
// /backend-дерево, шапка ответа с полным путём, наследование peak-окон,
// resolveBackendEnv для адреса "qwen/flash".

import (
	"strings"
	"testing"
	"time"
)

func backendModelsTestConfig() *Config {
	return &Config{
		DefaultBackend: "qwen",
		Backends: map[string]map[string]string{
			"qwen": {"ANTHROPIC_BASE_URL": "https://qwen.example", "ANTHROPIC_AUTH_TOKEN": "secret", "ANTHROPIC_MODEL": "qwen3.7-plus"},
			"glm":  {"ANTHROPIC_BASE_URL": "https://glm.example", "ANTHROPIC_MODEL": "glm-5.1"},
		},
		BackendModels: map[string]map[string]map[string]string{
			"qwen": {
				"flash": {"ANTHROPIC_MODEL": "qwen3.8-flash"},
				"max":   {"ANTHROPIC_MODEL": "qwen3.8-max"},
			},
		},
		PeakWindows: map[string][]PeakWindow{
			"qwen": {{Days: []string{"mon"}, Start: "06:00", End: "10:00"}},
		},
		Sessions: map[string]*SessionInfo{
			"flash-session": {Backend: "qwen/flash"},
		},
	}
}

// utc — копия хелпера из peak_test.go (там локальная, здесь нужна своя).
func bmUTC(year, month, day, hour, min int) time.Time {
	return time.Date(year, time.Month(month), day, hour, min, 0, 0, time.UTC)
}

func TestFormatBackendStatusModelsTree(t *testing.T) {
	cfg := backendModelsTestConfig()
	now := bmUTC(2026, 8, 17, 7, 0) // Monday 07:00 UTC — qwen в пике

	out := formatBackendStatusAt(cfg, "flash-session", now)
	for _, want := range []string{
		"🔌 Backend: qwen/flash 🔴 (пик, 3ч 0м до конца)\n",
		"• qwen 🔴 — https://qwen.example (qwen3.7-plus)",
		"  · flash — qwen3.8-flash (адрес: qwen/flash)\n",
		"  · max — qwen3.8-max (адрес: qwen/max)\n",
		"• glm 🟢 — https://glm.example (glm-5.1)\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q\nfull output:\n%s", want, out)
		}
	}
	// секреты не печатаются
	if strings.Contains(out, "secret") {
		t.Error("backend status leaked the auth token")
	}
}

func TestGetBackendPrefixModelAddress(t *testing.T) {
	cfg := backendModelsTestConfig()
	now := bmUTC(2026, 8, 17, 7, 0)
	if got, want := getBackendPrefix(cfg, "flash-session", now), "[qwen/flash 🔴] "; got != want {
		t.Errorf("prefix = %q, want %q", got, want)
	}
	// off-peak: emoji наследуется от бэкенда-провайдера
	now = bmUTC(2026, 8, 17, 2, 0)
	if got, want := getBackendPrefix(cfg, "flash-session", now), "[qwen/flash 🟢] "; got != want {
		t.Errorf("prefix = %q, want %q", got, want)
	}
}

func TestPeakInheritedByModel(t *testing.T) {
	cfg := backendModelsTestConfig()
	now := bmUTC(2026, 8, 17, 7, 0)
	if got := peakStatusForBackend(cfg, "qwen/flash", now); !strings.Contains(got, "пик") {
		t.Errorf("peakStatusForBackend(qwen/flash) = %q, want peak inherited from qwen", got)
	}
	if got := backendPeakEmoji(cfg, "qwen/max", now); got != "🔴" {
		t.Errorf("backendPeakEmoji(qwen/max) = %q, want 🔴", got)
	}
}

func TestResolveBackendEnvModelAddress(t *testing.T) {
	cfg := backendModelsTestConfig()
	env := resolveBackendEnv(cfg, "flash-session")
	if env == nil {
		t.Fatal("resolveBackendEnv = nil for qwen/flash session")
	}
	if env["ANTHROPIC_MODEL"] != "qwen3.8-flash" {
		t.Errorf("model = %q, want qwen3.8-flash", env["ANTHROPIC_MODEL"])
	}
	if env["ANTHROPIC_AUTH_TOKEN"] != "secret" {
		t.Error("token not inherited from backend env")
	}
	if env["ANTHROPIC_BASE_URL"] != "https://qwen.example" {
		t.Error("base_url not inherited from backend env")
	}
}
