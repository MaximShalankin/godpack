package recipes

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestGateEpisodes(t *testing.T) {
	rs := []GateResult{
		{Gate: "g", Status: GateFail, Attempt: 1},
		{Gate: "g", Status: GatePending},
		{Gate: "g", Status: GateFail, Attempt: 2},
		{Gate: "g", Status: GatePass, By: "tg"},
		{Gate: "g", Status: GatePending},
	}
	ep := GateEpisodes(rs)["g"]
	if ep.Attempt != 0 {
		t.Fatalf("pass должен сбрасывать серию: %+v", ep)
	}
	if ep.Last.Status != GatePending {
		t.Fatalf("Last = последний результат: %+v", ep)
	}
	// fail после pass — первая попытка новой серии
	rs = append(rs, GateResult{Gate: "g", Status: GateFail})
	ep = GateEpisodes(rs)["g"]
	if ep.Attempt != 1 || ep.Last.Status != GateFail {
		t.Fatalf("новая серия после pass: %+v", ep)
	}
}

func TestCheckGateCommand(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "ok.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	gr := CheckGateCommand(context.Background(), "test -f ok.txt", dir)
	if gr.Status != GatePass {
		t.Fatalf("зелёный чек: %+v", gr)
	}
	gr = CheckGateCommand(context.Background(), "test -f nope.txt && echo detail", dir)
	if gr.Status != GateFail || gr.Detail == "" {
		t.Fatalf("красный чек с detail: %+v", gr)
	}
	gr = CheckGateCommand(context.Background(), "echo out; exit 3", dir)
	if gr.Status != GateFail {
		t.Fatalf("ненулевой exit = fail: %+v", gr)
	}
}

func TestGateResultsRoundtrip(t *testing.T) {
	testHome(t)
	m, _ := Start(testRecipe(), "/tmp/p", "", "", testNow)
	for _, gr := range []GateResult{
		{Gate: "fmt", Stage: "one", Status: GatePending, By: "cli", Attempt: 1},
		{Gate: "fmt", Stage: "one", Status: GatePass, By: "tg"},
	} {
		if err := AppendGateResult("bookworm", m.RunID, gr, testNow); err != nil {
			t.Fatal(err)
		}
	}
	out, err := ReadGateResults("bookworm", m.RunID)
	if err != nil || len(out) != 2 {
		t.Fatalf("roundtrip: %v %d", err, len(out))
	}
	if out[1].By != "tg" || out[1].Status != GatePass {
		t.Fatalf("вторая запись: %+v", out[1])
	}
}

func gateTestRecipe() Recipe {
	return Recipe{Name: "gates", Stages: []Stage{
		{Name: "first", Goal: "первая", Gates: []Gate{
			{ID: "check-a", Check: "true"},
			{ID: "ask", Human: true},
		}},
		{Name: "second", Goal: "вторая"},
	}}
}

func TestOrderViolation(t *testing.T) {
	r := gateTestRecipe()
	r.Normalize()

	// вторая стадия при незакрытой первой — нарушение
	if v := OrderViolation(r, "second", nil, nil); v == "" {
		t.Fatal("ожидалось нарушение порядка")
	}
	// первая открыта при красном гейте предыдущей (той же) — для второй стадии
	prog := []Progress{{TS: testNow, Type: ProgressStage, Stage: "first", Event: "done"}}
	// гейт первой красный → вторую нельзя
	gates := []GateResult{{Gate: "check-a", Stage: "first", Status: GateFail, Attempt: 1}}
	if v := OrderViolation(r, "second", prog, gates); v == "" {
		t.Fatal("красный гейт предыдущей стадии должен блокировать")
	}
	// pending-гейт предыдущей стадии — тоже блок
	gates = []GateResult{{Gate: "ask", Stage: "first", Status: GatePending}}
	if v := OrderViolation(r, "second", prog, gates); v == "" {
		t.Fatal("pending-гейт предыдущей стадии должен блокировать")
	}
	// всё зелёное — можно
	gates = []GateResult{
		{Gate: "check-a", Stage: "first", Status: GatePass},
		{Gate: "ask", Stage: "first", Status: GatePass, By: "tg"},
	}
	if v := OrderViolation(r, "second", prog, gates); v != "" {
		t.Fatalf("всё зелёное, но: %s", v)
	}
	// первая стадия сама по себе — можно всегда
	if v := OrderViolation(r, "first", nil, nil); v != "" {
		t.Fatalf("первая стадия: %s", v)
	}
	// skip предыдущей — считается закрытой
	progSkip := []Progress{{TS: testNow, Type: ProgressStage, Stage: "first", Event: "skip"}}
	if v := OrderViolation(r, "second", progSkip, nil); v != "" {
		t.Fatalf("skip должен освобождать порядок: %s", v)
	}
}

func TestReadGateSummary(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "digest.md"), []byte("  короткий дайджест  \n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := ReadGateSummary(dir, "digest.md"); got != "короткий дайджест" {
		t.Fatalf("summary = %q", got)
	}
	if got := ReadGateSummary(dir, "nope.md"); got != "" {
		t.Fatalf("отсутствие файла — пустая строка, got %q", got)
	}
	if got := ReadGateSummary(dir, ""); got != "" {
		t.Fatalf("пустой rel — пустая строка, got %q", got)
	}
	long := make([]byte, 5000)
	for i := range long {
		long[i] = 'x'
	}
	if err := os.WriteFile(filepath.Join(dir, "big.md"), long, 0o600); err != nil {
		t.Fatal(err)
	}
	got := ReadGateSummary(dir, "big.md")
	if len([]rune(got)) > SummaryLimit+2 {
		t.Fatalf("обрезка: %d рун", len([]rune(got)))
	}
}

func TestItemVerdicts(t *testing.T) {
	items := []string{"первый", "второй", "третий"}
	rs := []GateResult{
		{Gate: "g", Status: GatePending, Items: items},
		{Gate: "g", Status: GatePass, Item: "1"},
		{Gate: "g", Status: GateFail, Item: "3"},
		// новый цикл — старый pending и его вердикты не считаются
		{Gate: "g", Status: GatePending, Items: items},
		{Gate: "g", Status: GatePass, Item: "2"},
		{Gate: "g", Status: GateFail, Item: "all"}, // все пункты
	}
	v := ItemVerdicts(rs, "g")
	if len(v) != 3 || v["1"] != GateFail || v["2"] != GateFail || v["3"] != GateFail {
		t.Fatalf("all должен перекрыть: %v", v)
	}
	v2 := ItemVerdicts(rs[:3], "g")
	if len(v2) != 2 || v2["1"] != GatePass || v2["3"] != GateFail {
		t.Fatalf("частичные вердикты: %v", v2)
	}
	if v3 := ItemVerdicts(rs[4:], "g"); len(v3) != 0 {
		t.Fatalf("без pending — пусто: %v", v3)
	}
}

func TestReadGateItems(t *testing.T) {
	dir := t.TempDir()
	long := strings.Repeat("длинный пункт ", 30)
	if err := os.WriteFile(filepath.Join(dir, "items.txt"),
		[]byte("  кандидат один  \n\nкандидат два\n"+long+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	items := ReadGateItems(dir, "items.txt")
	if len(items) != 3 {
		t.Fatalf("пунктов: %d", len(items))
	}
	if items[0] != "кандидат один" || items[1] != "кандидат два" {
		t.Fatalf("пункты: %v", items)
	}
	if r := []rune(items[2]); len(r) > 201 {
		t.Fatalf("обрезка пункта: %d", len(r))
	}
	if ReadGateItems(dir, "") != nil || ReadGateItems(dir, "nope") != nil {
		t.Fatal("нет файла/пути — nil")
	}
}

// Подтверждение доставки гейт-сообщения пишется в
// sidecar gate-delivery.jsonl рядом с gate-results.jsonl.
func TestAppendGateDelivery(t *testing.T) {
	t.Setenv("GODPACK_HOME", t.TempDir())
	now := time.Date(2026, 11, 21, 10, 22, 5, 0, time.UTC)
	d := GateDelivery{
		Gate: "owner-promote", Stage: "promote", Run: "r1",
		ChatID: -100, ThreadID: 585625, MessageID: 4242, OK: true,
	}
	if err := AppendGateDelivery("bookworm-demo", "r1", d, now); err != nil {
		t.Fatalf("AppendGateDelivery: %v", err)
	}
	path := filepath.Join(RunDir("bookworm-demo", "r1"), "gate-delivery.jsonl")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read sidecar: %v", err)
	}
	line := strings.TrimSpace(string(data))
	if !strings.Contains(line, `"message_id":4242`) || !strings.Contains(line, `"ok":true`) {
		t.Fatalf("sidecar содержит не то: %s", line)
	}
}
