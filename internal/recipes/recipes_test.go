package recipes

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeRecipe(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, "recipes"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(Path(dir, name), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

const goodRecipe = `{
  "name": "bookworm",
  "title": "Bookworm — гигиена проекта",
  "trigger": {"type": "time", "days": ["sun"], "at": "09:00"},
  "run": {"spawn": "tmux", "backend": "ds", "if_running": "skip"},
  "enforcement": "soft",
  "caps": {"max_problems": 30, "max_attempts": 3},
  "stages": [
    {"name": "recheck", "goal": "перепроверить прошлые находки"},
    {"name": "digest", "goal": "черновик дайджеста",
     "artifacts": ["bookworm/report.md"],
     "gates": [{"id": "report-exists", "check": "test -f bookworm/report.md"}]}
  ],
  "notify": {"done": "digest", "fail": "card"}
}`

func TestLoadValid(t *testing.T) {
	dir := t.TempDir()
	writeRecipe(t, dir, "bookworm", goodRecipe)
	r, err := Load(dir, "bookworm")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if r.Name != "bookworm" || len(r.Stages) != 2 {
		t.Fatalf("разобран неверно: %+v", r)
	}
	if r.Stages[1].Gates[0].ID != "report-exists" {
		t.Fatalf("гейт не разобран: %+v", r.Stages[1])
	}
}

func TestLoadUnknownFieldFails(t *testing.T) {
	dir := t.TempDir()
	writeRecipe(t, dir, "bookworm", `{"name":"bookworm","stages":[],"wat":1}`)
	if _, err := Load(dir, "bookworm"); err == nil {
		t.Fatal("строгий импорт: неизвестное поле должно давать ошибку")
	}
}

func TestLoadMissing(t *testing.T) {
	dir := t.TempDir()
	if _, err := Load(dir, "nope"); err == nil {
		t.Fatal("отсутствующий рецепт должен давать ошибку")
	}
}

func TestValidateWarnings(t *testing.T) {
	dir := t.TempDir()
	writeRecipe(t, dir, "bad", `{
	  "name": "bad",
	  "stages": [
	    {"name": "a-b", "goal": "", "gates": [{"id": "g1"}]},
	    {"name": "a-b", "goal": "повтор"}
	  ],
	  "trigger": {"type": "time", "at": "25:00"},
	  "run": {"spawn": "teleport"},
	  "notify": {"done": "sms"}
	}`)
	r, err := Load(dir, "bad")
	if err != nil {
		t.Fatal(err)
	}
	r.Normalize()
	w := r.Validate()
	joined := strings.Join(w, "\n")
	for _, want := range []string{
		"пустой title",
		"стадия a-b: пустой goal",
		"дубль стадии",
		"25:00",
		"spawn",
		"гейт g1: нужен check или human",
		"notify.done",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("ожидалось предупреждение %q; got:\n%s", want, joined)
		}
	}
}

func TestNormalizeDefaults(t *testing.T) {
	dir := t.TempDir()
	writeRecipe(t, dir, "min", `{"name":"min","stages":[{"name":"only","goal":"дело"}]}`)
	r, err := Load(dir, "min")
	if err != nil {
		t.Fatal(err)
	}
	r.Normalize()
	if r.Enforcement != EnforcementSoft || r.Run.Spawn != "tmux" ||
		r.Caps.MaxProblems != 30 || r.Caps.MaxAttempts != 3 ||
		r.Trigger.Type != "manual" || r.Run.IfRunning != "skip" {
		t.Fatalf("дефолты не проставлены: %+v", r)
	}
	if w := r.Validate(); len(w) != 1 { // только пустой title
		t.Fatalf("ожидался 1 warning (title), got: %v", w)
	}
}

func TestProtocolPrompt(t *testing.T) {
	dir := t.TempDir()
	writeRecipe(t, dir, "bookworm", goodRecipe)
	r, _ := Load(dir, "bookworm")
	r.Normalize()
	p := ProtocolPrompt(r, "RUN42")
	for _, want := range []string{
		"RUN42",
		"godpack run stage RUN42 done",
		"1. recheck",
		"2. digest",
		"гейт report-exists [check]",
		"проблем ≤ 30",
		"soft",
	} {
		if !strings.Contains(p, want) {
			t.Errorf("протокол без %q:\n%s", want, p)
		}
	}
}

// TestRunPolicyNotifyContextDefaults (адресация/контекст прогона,
// 2026-11-17): пустые поля → session+fresh (прежнее поведение);
// собственные значения сохраняются; мусор — предупреждение.
func TestRunPolicyNotifyContextDefaults(t *testing.T) {
	dir := t.TempDir()
	writeRecipe(t, dir, "bookworm", goodRecipe)
	r, err := Load(dir, "bookworm")
	if err != nil {
		t.Fatal(err)
	}
	r.Normalize()
	if r.Run.Notify != "session" || r.Run.Context != "fresh" {
		t.Fatalf("дефолты: notify=%q context=%q (ждали session+fresh)", r.Run.Notify, r.Run.Context)
	}
	r.Run.Notify, r.Run.Context = "own", "append"
	if w := r.Validate(); len(w) != 0 {
		t.Fatalf("own|append легальны, а предупреждения: %v", w)
	}
	r.Run.Notify, r.Run.Context = "everywhere", "sticky"
	w := r.Validate()
	if len(w) != 2 {
		t.Fatalf("мусорные notify/context: %v (ждали 2 предупреждения)", w)
	}
}
