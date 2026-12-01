package interp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tconfig "github.com/MaximShalankin/godpack/internal/config"
)

func TestEffectiveInterpreterConfigDefaults(t *testing.T) {
	cfg := &tconfig.Config{}
	ic := EffectiveConfig(cfg)
	if ic.Model != "qwen3.5:0.8b" {
		t.Errorf("default model = %q, want qwen3.5:0.8b", ic.Model)
	}
	if ic.Temperature != 0.7 || ic.NumPredict != 64 || ic.NumCtx != 4096 {
		t.Errorf("defaults wrong: %+v", ic)
	}
	if ic.KeepAlive != "10m" || ic.MaxWaitMs != 1000 || ic.TruncateInput != 200 {
		t.Errorf("defaults wrong: %+v", ic)
	}
	if ic.SystemPrompt == "" {
		t.Error("system prompt must have a default")
	}
}

func TestEffectiveInterpreterConfigOverrides(t *testing.T) {
	cfg := &tconfig.Config{Interpreter: tconfig.InterpreterConfig{
		Model: "qwen3-vl:2b", Temperature: 0.9, NumPredict: 32,
		MaxWaitMs: 500, TruncateInput: 100,
	}}
	ic := EffectiveConfig(cfg)
	if ic.Model != "qwen3-vl:2b" || ic.Temperature != 0.9 || ic.NumPredict != 32 {
		t.Errorf("overrides lost: %+v", ic)
	}
	if ic.MaxWaitMs != 500 || ic.TruncateInput != 100 {
		t.Errorf("overrides lost: %+v", ic)
	}
}

func TestInterpTriggerEnabled(t *testing.T) {
	cases := []struct {
		name    string
		cfg     *tconfig.Config
		trigger string
		want    bool
	}{
		{"disabled", &tconfig.Config{}, "pretooluse", false},
		{"nil cfg", nil, "pretooluse", false},
		{"nil triggers pretool", &tconfig.Config{Interpreter: tconfig.InterpreterConfig{Enabled: true}}, "pretooluse", true},
		{"nil triggers assistant", &tconfig.Config{Interpreter: tconfig.InterpreterConfig{Enabled: true}}, "assistant_text", false},
		{"nil triggers stop", &tconfig.Config{Interpreter: tconfig.InterpreterConfig{Enabled: true}}, "stop", false},
		{"explicit off", &tconfig.Config{Interpreter: tconfig.InterpreterConfig{Enabled: true, Triggers: map[string]bool{"pretooluse": false}}}, "pretooluse", false},
		{"partial triggers assistant default", &tconfig.Config{Interpreter: tconfig.InterpreterConfig{Enabled: true, Triggers: map[string]bool{"pretooluse": false}}}, "assistant_text", false},
		{"assistant explicitly on", &tconfig.Config{Interpreter: tconfig.InterpreterConfig{Enabled: true, Triggers: map[string]bool{"assistant_text": true}}}, "assistant_text", true},
		{"stop true", &tconfig.Config{Interpreter: tconfig.InterpreterConfig{Enabled: true, Triggers: map[string]bool{"stop": true}}}, "stop", true},
	}
	for _, c := range cases {
		if got := TriggerEnabled(c.cfg, c.trigger); got != c.want {
			t.Errorf("%s: TriggerEnabled(%s) = %v, want %v", c.name, c.trigger, got, c.want)
		}
	}
}

func TestPrependInterpNote(t *testing.T) {
	cases := []struct {
		name    string
		message string
		note    string
		want    string
	}{
		{"header", "✅ [ds] demo\n\nВывод тестов: ok", "Запускает тесты", "✅ [ds] demo\n\n💭 Запускает тесты\n\nВывод тестов: ok"},
		{"assistant header", "💡 [ds] demo\n\nПроверяю файлы", "Читает файл", "💡 [ds] demo\n\n💭 Читает файл\n\nПроверяю файлы"},
		{"no header", "🔧 Bash\ncommand: ls", "Просматривает файлы", "💭 Просматривает файлы\n\n🔧 Bash\ncommand: ls"},
		{"header no body", "✅ demo\n\n", "Что-то делает", "✅ demo\n\n💭 Что-то делает\n\n"},
	}
	for _, c := range cases {
		if got := PrependNote(c.message, c.note); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

func TestInterpQueueRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "queue.log")
	busy := path + ".processing"

	item := Item{TS: 123, Type: "pretool", Session: "s1", ChatID: 1, ThreadID: 2, Prompt: "p", Message: "m"}
	if err := EnqueueTo(path, item); err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	if err := EnqueueTo(path, Item{TS: 124, Type: "assistant_text", Session: "s1"}); err != nil {
		t.Fatalf("enqueue2: %v", err)
	}

	items := DrainFrom(path, busy)
	if len(items) != 2 {
		t.Fatalf("drained %d items, want 2", len(items))
	}
	if items[0].TS != 123 || items[0].Type != "pretool" || items[0].Message != "m" {
		t.Errorf("first item wrong: %+v", items[0])
	}
	if items[1].TS != 124 {
		t.Errorf("second item wrong: %+v", items[1])
	}
	// После drain'а очередь пуста
	if _, err := os.Stat(busy); !os.IsNotExist(err) {
		t.Error("busy file must be removed after drain")
	}
	if got := DrainFrom(path, busy); len(got) != 0 {
		t.Error("second drain must be empty")
	}
}

func TestInterpNoteFile(t *testing.T) {
	p := NoteFile("demo", 42)
	if !strings.Contains(p, "godpack-note-demo-42") {
		t.Errorf("note file path: %s", p)
	}
}

func TestInterpTriggerForItem(t *testing.T) {
	cases := map[string]string{
		"pretool":        "pretooluse",
		"assistant_text": "assistant_text",
		"stop":           "stop",
	}
	for itemType, want := range cases {
		if got := TriggerForItem(itemType); got != want {
			t.Errorf("TriggerForItem(%q) = %q, want %q", itemType, got, want)
		}
	}
}

func TestAppendInterpStatTo(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 8, 21, 10, 30, 0, 0, time.UTC)
	longPayload := strings.Repeat("длинный вход модели ", 20) // > 120 рун

	rec := StatRecord{
		TS: now, Session: "demo", Type: "pretool", Model: "qwen3.5:2b",
		PromptID: "v5-agent-2026-08-21", InterpMs: 390, QueueMs: 774,
		DelayMs: 1481, NoteLen: 69, Dropped: false,
		Note: "Агент обновляет содержимое файла в редакторе.", Payload: longPayload,
	}
	if err := AppendStatTo(dir, rec, now); err != nil {
		t.Fatalf("append: %v", err)
	}

	data, err := os.ReadFile(filepath.Join(dir, "2026-08-21.jsonl"))
	if err != nil {
		t.Fatalf("read file: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 1 {
		t.Fatalf("expected 1 line, got %d", len(lines))
	}
	var got StatRecord
	if err := json.Unmarshal([]byte(lines[0]), &got); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if got.Session != "demo" || got.InterpMs != 390 || got.QueueMs != 774 || got.DelayMs != 1481 {
		t.Errorf("fields lost: %+v", got)
	}
	if got.Note != rec.Note || got.PromptID != rec.PromptID {
		t.Errorf("note/prompt lost: %+v", got)
	}
	if got.Payload != rec.Payload {
		t.Errorf("payload lost: %d runes vs %d", len([]rune(got.Payload)), len([]rune(rec.Payload)))
	}
	// Усечение до PayloadMaxLen — обязанность вызывающего (воркер в main),
	// AppendStatTo хранит запись как есть.
	if len([]rune(truncate(rec.Payload, PayloadMaxLen))) > PayloadMaxLen+3 {
		t.Error("truncate does not truncate")
	}
	if got.DropReason != "" {
		t.Errorf("drop_reason must be omitted when not dropped: %q", got.DropReason)
	}

	// Второе событие — в тот же файл (append)
	if err := AppendStatTo(dir, rec, now); err != nil {
		t.Fatalf("append2: %v", err)
	}
	data2, _ := os.ReadFile(filepath.Join(dir, "2026-08-21.jsonl"))
	if n := strings.Count(strings.TrimSpace(string(data2)), "\n"); n != 1 {
		t.Errorf("append expected 2 lines, got %d newlines", n+1)
	}
}

func TestCleanupInterpLogs(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 8, 21, 0, 0, 0, 0, time.UTC)
	files := map[string]bool{ // имя → должно остаться?
		"2026-05-01.jsonl": false, // 112 дней — удалить
		"2026-05-22.jsonl": false, // 91 день — удалить
		"2026-05-23.jsonl": true,  // 90 дней ровно — оставить (cutoff не включительно)
		"2026-06-10.jsonl": true,
		"2026-08-21.jsonl": true,
		"not-a-log.txt":    true, // не jsonl — не трогаем
	}
	for name := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("{}\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	removed := CleanupLogs(dir, LogRetentionDays, now)
	if removed != 2 {
		t.Errorf("removed %d files, want 2", removed)
	}
	for name, keep := range files {
		_, err := os.Stat(filepath.Join(dir, name))
		if keep && err != nil {
			t.Errorf("%s must stay, got %v", name, err)
		}
		if !keep && err == nil {
			t.Errorf("%s must be removed", name)
		}
	}
}

func TestInterpStatsSnapshot(t *testing.T) {
	st := &Stats{}
	if got := st.Snapshot(); got != "no items yet" {
		t.Errorf("empty snapshot = %q", got)
	}
	for i := 1; i <= 100; i++ {
		st.Add(int64(i), i%10 == 0, i%3 != 0) // 10 drops, 67 notes
	}
	s := st.Snapshot()
	for _, want := range []string{"items=100", "avg_delay=50ms", "p50=50ms", "p90=90ms", "max=100ms", "notes=67", "drops=10"} {
		if !strings.Contains(s, want) {
			t.Errorf("snapshot %q missing %q", s, want)
		}
	}
	// Кольцо: после переполнения старые значения вытесняются
	for i := 101; i <= 200; i++ {
		st.Add(int64(i), false, true)
	}
	if got := st.Snapshot(); !strings.Contains(got, "max=200ms") {
		t.Errorf("after overflow: %q", got)
	}
}

// Р3.3: interpreter.base_url — дефолт и override.
func TestInterpreterBaseURL(t *testing.T) {
	def := EffectiveConfig(&tconfig.Config{})
	if def.BaseURL != OllamaDefaultURL {
		t.Errorf("default BaseURL = %q, want %q", def.BaseURL, OllamaDefaultURL)
	}
	custom := EffectiveConfig(&tconfig.Config{
		Interpreter: tconfig.InterpreterConfig{BaseURL: "http://ollama.lan:11434/api/chat"},
	})
	if custom.BaseURL != "http://ollama.lan:11434/api/chat" {
		t.Errorf("custom BaseURL = %q, want override", custom.BaseURL)
	}
}

func TestInterpreterWarningsNoPanic(t *testing.T) {
	// Смоук: валидация не должна падать ни на каких конфигах (warn-only).
	if got := Warnings(&tconfig.Config{}); len(got) != 0 {
		t.Errorf("disabled interpreter must have no warnings, got %v", got)
	}
	got := Warnings(&tconfig.Config{Interpreter: tconfig.InterpreterConfig{
		Enabled: true, Temperature: 0.1, Model: "qwen3-vl:2b",
		Triggers: map[string]bool{"stop": true},
	}})
	if len(got) != 3 {
		t.Errorf("expected 3 warnings, got %d: %v", len(got), got)
	}
}
