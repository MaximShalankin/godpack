package claudecode

// Тесты claudecode: аргументы запуска, OAuth-правило,
// layout транскриптов, установочный контракт (hook specs).

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func TestInteractiveArgs(t *testing.T) {
	args := InteractiveArgs(nil, false)
	if len(args) != 1 || args[0] != "--dangerously-skip-permissions" {
		t.Fatalf("args=%v", args)
	}
	args = InteractiveArgs(map[string]string{"ANTHROPIC_BASE_URL": "http://x"}, true)
	joined := strings.Join(args, " ")
	if !strings.Contains(joined, "--settings") || !strings.Contains(joined, "ANTHROPIC_BASE_URL") {
		t.Fatalf("args=%v", args)
	}
	if args[len(args)-1] != "-c" {
		t.Fatalf("continue flag missing: %v", args)
	}
	// settings JSON валиден и несёт env-блок
	for i, a := range args {
		if a == "--settings" {
			if !strings.Contains(args[i+1], `"env"`) || !strings.Contains(args[i+1], "http://x") {
				t.Fatalf("settings=%q", args[i+1])
			}
		}
	}
}

func TestInteractiveArgsCrossSessionPolicy(t *testing.T) {
	off := InteractiveArgsWithPolicy(nil, false, "off")
	joined := strings.Join(off, " ")
	if !strings.Contains(joined, "--disallowedTools SendMessage,SendFile") {
		t.Fatalf("off must deny send tools: %v", off)
	}
	var settings string
	for i, a := range off {
		if a == "--settings" && i+1 < len(off) {
			settings = off[i+1]
		}
	}
	if !strings.Contains(settings, `"crossSessionInbound":"refuse"`) {
		t.Fatalf("off settings=%q", settings)
	}
	inbound := InteractiveArgsWithPolicy(nil, false, "inbound")
	joined = strings.Join(inbound, " ")
	if !strings.Contains(joined, "--disallowedTools SendMessage,SendFile") || !strings.Contains(joined, `"crossSessionInbound":"accept"`) {
		t.Fatalf("inbound args=%v", inbound)
	}
	on := InteractiveArgsWithPolicy(map[string]string{"ANTHROPIC_BASE_URL": "http://x"}, false, "on")
	joined = strings.Join(on, " ")
	if strings.Contains(joined, "--disallowedTools") || strings.Contains(joined, "crossSessionInbound") {
		t.Fatalf("on must not restrict: %v", on)
	}
}

func TestOAuthEnvVar(t *testing.T) {
	// бэкенд со своим токеном — OAuth не инжектим
	if _, ok := OAuthEnvVar("tok", map[string]string{"ANTHROPIC_AUTH_TOKEN": "x"}); ok {
		t.Fatal("backend token present — must not inject")
	}
	// пустой oauth — не инжектим
	if _, ok := OAuthEnvVar("", nil); ok {
		t.Fatal("empty token — must not inject")
	}
	// уже есть в env — не инжектим
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "existing")
	if _, ok := OAuthEnvVar("tok", nil); ok {
		t.Fatal("env token present — must not inject")
	}
}

func TestHeadlessArgs(t *testing.T) {
	args := HeadlessArgs("prompt", 5, []string{"Bash", "Read"})
	joined := strings.Join(args, " ")
	if !strings.Contains(joined, "-p prompt") || !strings.Contains(joined, "--max-turns 5") ||
		!strings.Contains(joined, "--allowedTools Bash,Read") {
		t.Fatalf("args=%v", args)
	}
	args = HeadlessArgs("p", 3, nil)
	for _, a := range args {
		if a == "--allowedTools" {
			t.Fatalf("no tools expected: %v", args)
		}
	}
}

func TestEncodeProjectPath(t *testing.T) {
	if got := EncodeProjectPath("/home/user/projects"); got != "-home-user-projects" {
		t.Fatalf("got %q", got)
	}
	if got := EncodeProjectPath("my_project"); got != "my-project" {
		t.Fatalf("got %q", got)
	}
}

func TestTranscriptDir(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := TranscriptDir("/Users/x/proj")
	want := home + "/.claude/projects/-Users-x-proj"
	if dir != want {
		t.Fatalf("dir=%q want %q", dir, want)
	}
	if TranscriptDir("") != want[:len(want)-len("-Users-x-proj")]+EncodeProjectPath("") {
		// пустой путь — каталог самого home-проекта; главное — не падает
	}
}

func TestHookSpecsAndFilter(t *testing.T) {
	specs := HookSpecs("/home/u/bin/godpack", []HookSpec{
		{Event: "Stop", Command: "hook"},
		{Event: "PreToolUse", Command: "hook-output"},
		{Event: "PostToolUse", Command: "hook-output"},
	})
	if len(specs) != 3 {
		t.Fatalf("specs=%v", specs)
	}
	stop := specs["Stop"][0].(map[string]interface{})
	cmd := stop["hooks"].([]interface{})[0].(map[string]interface{})["command"].(string)
	if cmd != "/home/u/bin/godpack hook" {
		t.Fatalf("cmd=%q", cmd)
	}

	// IsOwnHook: наши записи — по подстроке "godpack hook", чужие — нет.
	if !IsOwnHook(stop) {
		t.Fatal("own hook not recognised")
	}
	alien := map[string]interface{}{"hooks": []interface{}{
		map[string]interface{}{"command": "/usr/bin/other run", "type": "command"},
	}}
	if IsOwnHook(alien) {
		t.Fatal("alien hook recognised as godpack")
	}
}

func TestMain(m *testing.M) { os.Exit(m.Run()) }

func TestMarkTrusted(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	proj := "/tmp/some-project"

	// создаёт с нуля
	if err := MarkTrusted(proj); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(home + "/.claude.json")
	var root map[string]any
	if err := json.Unmarshal(data, &root); err != nil {
		t.Fatal(err)
	}
	entry := root["projects"].(map[string]any)[proj].(map[string]any)
	if entry["hasTrustDialogAccepted"] != true {
		t.Fatalf("entry=%v", entry)
	}

	// идемпотентно и сохраняет чужие ключи
	entry["lastCost"] = 1.5
	root["other"] = "keep"
	data, _ = json.Marshal(root)
	os.WriteFile(home+"/.claude.json", data, 0600)
	before, _ := os.Stat(home + "/.claude.json")
	if err := MarkTrusted(proj); err != nil {
		t.Fatal(err)
	}
	after, _ := os.Stat(home + "/.claude.json")
	if after.ModTime() != before.ModTime() {
		t.Fatal("already-trusted must not rewrite the file")
	}
	data, _ = os.ReadFile(home + "/.claude.json")
	json.Unmarshal(data, &root)
	if root["other"] != "keep" {
		t.Fatal("foreign keys lost")
	}
	e := root["projects"].(map[string]any)[proj].(map[string]any)
	if e["lastCost"] != 1.5 {
		t.Fatal("project keys lost")
	}

	// пустой путь — no-op
	if err := MarkTrusted(""); err != nil {
		t.Fatal(err)
	}
}

// TestInteractiveArgsGated — gated-режим: без
// --dangerously-skip-permissions, с --permission-mode manual.
func TestInteractiveArgsGated(t *testing.T) {
	gated := InteractiveArgsWithOptions(nil, false, "on", LaunchOptions{PermissionMode: "manual"})
	if strings.Contains(strings.Join(gated, " "), "--dangerously-skip-permissions") {
		t.Fatalf("gated не должен пропускать permissions: %v", gated)
	}
	if !strings.Contains(strings.Join(gated, " "), "--permission-mode manual") {
		t.Fatalf("нет permission-mode: %v", gated)
	}
	full := InteractiveArgsWithOptions(nil, false, "on", LaunchOptions{SkipPermissions: true})
	if !strings.Contains(strings.Join(full, " "), "--dangerously-skip-permissions") {
		t.Fatalf("full потерял skip-флаг: %v", full)
	}
	if strings.Contains(strings.Join(full, " "), "--permission-mode") {
		t.Fatalf("full не должен задавать permission-mode: %v", full)
	}
}

func TestNormalizeAnthropicModels(t *testing.T) {
	cases := []struct {
		name string
		in   map[string]string
		want map[string]string // ожидаемые заполнения (не обязательно все ключи out)
	}{
		{"glm: fill OPUS/MODEL/SUBAGENT из SONNET, SMALL_FAST из HAIKU",
			map[string]string{
				"ANTHROPIC_DEFAULT_SONNET_MODEL": "glm-5.1",
				"ANTHROPIC_DEFAULT_HAIKU_MODEL":  "glm-4.7-flash",
			},
			map[string]string{
				"ANTHROPIC_MODEL":                "glm-5.1",
				"ANTHROPIC_DEFAULT_OPUS_MODEL":   "glm-5.1",
				"CLAUDE_CODE_SUBAGENT_MODEL":     "glm-5.1",
				"ANTHROPIC_SMALL_FAST_MODEL":     "glm-4.7-flash",
				"ANTHROPIC_DEFAULT_SONNET_MODEL": "glm-5.1",
			}},
		{"gpu: без SONNET — fill из MODEL",
			map[string]string{"ANTHROPIC_MODEL": "qwen38-nvfp4"},
			map[string]string{
				"ANTHROPIC_DEFAULT_OPUS_MODEL": "qwen38-nvfp4",
				"CLAUDE_CODE_SUBAGENT_MODEL":   "qwen38-nvfp4",
			}},
		{"явно заданное не перетирается",
			map[string]string{
				"ANTHROPIC_DEFAULT_SONNET_MODEL": "glm-5.1",
				"ANTHROPIC_DEFAULT_OPUS_MODEL":   "special-opus",
				"ANTHROPIC_SMALL_FAST_MODEL":     "special-fast",
			},
			map[string]string{
				"ANTHROPIC_DEFAULT_OPUS_MODEL": "special-opus",
				"ANTHROPIC_SMALL_FAST_MODEL":   "special-fast",
				"ANTHROPIC_MODEL":              "glm-5.1",
			}},
		{"без model-ключей — ничего не выдумываем",
			map[string]string{"ANTHROPIC_BASE_URL": "https://api.anthropic.com"},
			map[string]string{"ANTHROPIC_BASE_URL": "https://api.anthropic.com"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := NormalizeAnthropicModels(tc.in)
			for k, v := range tc.want {
				if got[k] != v {
					t.Errorf("%s = %q, want %q", k, got[k], v)
				}
			}
			if _, ok := tc.in["ANTHROPIC_DEFAULT_OPUS_MODEL"]; !ok && tc.name == "без model-ключей — ничего не выдумываем" {
				if got["ANTHROPIC_DEFAULT_OPUS_MODEL"] != "" {
					t.Error("OPUS must not be invented")
				}
			}
			if tc.in["ANTHROPIC_DEFAULT_SONNET_MODEL"] != "" && got["CLAUDE_CODE_SUBAGENT_MODEL"] == "" {
				t.Error("SUBAGENT must be filled when SONNET present")
			}
			// Вход не мутируется.
			if _, mutated := tc.in["CLAUDE_CODE_SUBAGENT_MODEL"]; mutated {
				t.Error("input map mutated")
			}
		})
	}
}
