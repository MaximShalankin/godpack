package waves

import (
	"os"
	"path/filepath"
	"testing"
)

const fixtureLines = `{"type":"api-request-shape","timestamp":"2026-11-14T10:00:00Z","shape":{"system":[{"type":"text","text":"SYS PROMPT"}],"tools":[{"name":"Bash","description":"run shell","input_schema":{"type":"object"}}]}}
{"type":"attachment","timestamp":"2026-11-14T10:00:01Z","attachment":{"type":"instructions","files":[{"path":"/p/CLAUDE.md","content":"# Project docs"}]}}
{"type":"attachment","timestamp":"2026-11-14T10:00:02Z","attachment":{"type":"hook_success","hookEvent":"SessionStart","hookName":"SessionStart:startup","stdout":"STATE line"}}
{"type":"attachment","timestamp":"2026-11-14T10:00:03Z","attachment":{"type":"hook_success","hookEvent":"PostToolUse","hookName":"PostToolUse","stdout":"tool hook output"}}
{"type":"user","timestamp":"2026-11-14T10:00:10Z","message":{"role":"user","content":"hello <world>"}}
{"type":"assistant","timestamp":"2026-11-14T10:00:11Z","message":{"id":"m1","model":"test-model","usage":{"input_tokens":1000,"output_tokens":10},"content":[{"type":"thinking","thinking":"let me look"}]}}
{"type":"assistant","timestamp":"2026-11-14T10:00:11Z","message":{"id":"m1","model":"test-model","usage":{"input_tokens":1000,"output_tokens":10},"content":[{"type":"text","text":"hi there, here is a longer assistant answer so the layer is visible"},{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"ls -la"}},{"type":"tool_use","id":"t2","name":"Read","input":{"file_path":"/p/img.png"}}]}}
{"type":"user","timestamp":"2026-11-14T10:00:12Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"file1\nfile2"},{"type":"tool_result","tool_use_id":"t2","content":[{"type":"image","source":{"type":"base64","data":"AAAA"}}]}]}}
{"type":"assistant","timestamp":"2026-11-14T10:00:13Z","message":{"id":"m2","model":"test-model","usage":{"input_tokens":2000,"cache_read_input_tokens":500,"output_tokens":20},"content":[{"type":"text","text":"done"}]}}
{"type":"assistant","timestamp":"2026-11-14T10:00:14Z","isSidechain":true,"message":{"id":"s1","model":"test-model","usage":{"input_tokens":9999,"output_tokens":1},"content":[{"type":"text","text":"SECRET SIDECHAIN"}]}}
`

func writeFixture(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "sess.jsonl")
	if err := os.WriteFile(p, []byte(fixtureLines), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestAnalyzeWavesAndLayers(t *testing.T) {
	p := writeFixture(t)
	a, err := AnalyzeTranscript(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(a.Waves) != 2 {
		t.Fatalf("waves = %d, want 2 (sidechain/duplicate usage не должны плодить волны)", len(a.Waves))
	}
	if a.Waves[0].Total != 1000 || a.Waves[1].Total != 2500 {
		t.Fatalf("totals = %d/%d, want 1000/2500", a.Waves[0].Total, a.Waves[1].Total)
	}
	for i, w := range a.Waves {
		var sum int64
		for _, v := range w.Layers {
			sum += v
		}
		if sum != w.Total {
			t.Fatalf("wave %d layers sum %d != total %d (%v)", i, sum, w.Total, w.Layers)
		}
	}
	// Волна 0: только shape/instructions/hook/user.
	for _, id := range []string{"harness", "injected", "user"} {
		if a.Waves[0].Layers[id] <= 0 {
			t.Fatalf("wave 0 missing layer %q: %v", id, a.Waves[0].Layers)
		}
	}
	// Волна 1: добавились reasoning/calls/shell/local.
	for _, id := range []string{"reasoning", "calls", "shell", "local", "assistant"} {
		if a.Waves[1].Layers[id] <= 0 {
			t.Fatalf("wave 1 missing layer %q: %v", id, a.Waves[1].Layers)
		}
	}
	if a.Model != "test-model" {
		t.Fatalf("model = %q", a.Model)
	}
	if a.SID != "" {
		t.Fatalf("sid = %q, want empty (нет sessionId в фикстуре)", a.SID)
	}
}

func TestAnalyzeItemsAndDetail(t *testing.T) {
	p := writeFixture(t)
	a, err := AnalyzeTranscript(p)
	if err != nil {
		t.Fatal(err)
	}
	var hasHookPost, hasSidechain, image, imageEst bool
	for _, it := range a.Items {
		if it.Source == "hook:PostToolUse" {
			hasHookPost = true
		}
		if it.Source == "assistant" && it.Preview == "SECRET SIDECHAIN" {
			hasSidechain = true
		}
		if it.Source == "tool_result" && it.Op == "Read" {
			image = true
			if it.Est == imageTokens {
				imageEst = true
			}
		}
	}
	if hasHookPost {
		t.Fatal("PostToolUse hook_success не должен попадать в контекст")
	}
	if hasSidechain {
		t.Fatal("sidechain-контент попал в контекст")
	}
	if !image || !imageEst {
		t.Fatalf("image result: found=%v est1600=%v", image, imageEst)
	}

	w, items, ok := a.Detail(1)
	if !ok {
		t.Fatal("detail(1) not ok")
	}
	var sum int64
	var harness int
	for _, it := range items {
		sum += it.Tokens
		if it.Layer == "harness" {
			harness++
		}
	}
	if sum != w.Total {
		t.Fatalf("detail sum %d != total %d", sum, w.Total)
	}
	if harness != 2 { // system prompt + Bash tool
		t.Fatalf("harness items = %d, want 2", harness)
	}
	if items[0].Layer != "harness" {
		t.Fatalf("first item layer = %q, want harness (порядок слоёв)", items[0].Layer)
	}
	if _, _, ok := a.Detail(2); ok {
		t.Fatal("detail(2) должен быть invalid")
	}
}

func TestCachedAnalysisInvalidatesOnGrowth(t *testing.T) {
	p := writeFixture(t)
	a1, err := CachedAnalysis(p)
	if err != nil {
		t.Fatal(err)
	}
	a2, err := CachedAnalysis(p)
	if err != nil {
		t.Fatal(err)
	}
	if a1 != a2 {
		t.Fatal("кэш должен вернуть тот же разбор")
	}
	f, err := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(`{"type":"assistant","timestamp":"2026-11-14T10:00:15Z","message":{"id":"m3","model":"test-model","usage":{"input_tokens":3000},"content":[{"type":"text","text":"again"}]}}` + "\n"); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	a3, err := CachedAnalysis(p)
	if err != nil {
		t.Fatal(err)
	}
	if a3 == a1 {
		t.Fatal("после роста файла кэш должен инвалидироваться")
	}
	if len(a3.Waves) != 3 {
		t.Fatalf("waves after append = %d, want 3", len(a3.Waves))
	}
}

func TestShapeChangesPerWave(t *testing.T) {
	lines := `{"type":"api-request-shape","timestamp":"2026-11-14T10:00:00Z","shape":{"system":[{"type":"text","text":"SYS A"}],"tools":[{"name":"Bash","description":"one"}]}}
{"type":"user","timestamp":"2026-11-14T10:00:01Z","message":{"role":"user","content":"hi"}}
{"type":"assistant","timestamp":"2026-11-14T10:00:02Z","message":{"id":"m1","model":"m","usage":{"input_tokens":1000},"content":[{"type":"text","text":"a"}]}}
{"type":"api-request-shape","timestamp":"2026-11-14T10:00:03Z","shape":{"system":[{"type":"text","text":"SYS B"}],"tools":[{"name":"Bash","description":"one"},{"name":"Read","description":"two"}]}}
{"type":"user","timestamp":"2026-11-14T10:00:04Z","message":{"role":"user","content":"next"}}
{"type":"assistant","timestamp":"2026-11-14T10:00:05Z","message":{"id":"m2","model":"m","usage":{"input_tokens":2000},"content":[{"type":"text","text":"b"}]}}
`
	p := filepath.Join(t.TempDir(), "shape.jsonl")
	if err := os.WriteFile(p, []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}
	a, err := AnalyzeTranscript(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(a.Waves) != 2 {
		t.Fatalf("waves = %d", len(a.Waves))
	}
	if a.Waves[0].Shape == a.Waves[1].Shape {
		t.Fatalf("shape indices совпали: %d", a.Waves[0].Shape)
	}
	_, items0, _ := a.Detail(0)
	_, items1, _ := a.Detail(1)
	count := func(items []Item) int {
		n := 0
		for _, it := range items {
			if it.Layer == "harness" {
				n++
			}
		}
		return n
	}
	if count(items0) != 2 || count(items1) != 3 {
		t.Fatalf("harness items: wave0=%d wave1=%d, want 2/3", count(items0), count(items1))
	}
}
