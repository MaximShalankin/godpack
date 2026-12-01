package main

// usage_worker_test.go —: дедуп по msg_id, offset-возобновление,
// synthetic/нулевой usage и маппинг project/backend.

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/MaximShalankin/godpack/internal/usage"
)

func usageTestLine(id, model string, in, cr, cw, out, think int64) string {
	return `{"type":"assistant","timestamp":"2026-11-10T10:00:00Z","cwd":"` + "/p" + `","message":{"id":"` + id + `","model":"` + model + `","content":[{"type":"text"},{"type":"tool_use"}],"usage":{"input_tokens":` + itoa(in) + `,"cache_read_input_tokens":` + itoa(cr) + `,"cache_creation_input_tokens":` + itoa(cw) + `,"output_tokens":` + itoa(out) + `,"output_tokens_details":{"thinking_tokens":` + itoa(think) + `}}}}` + "\n"
}

func itoa(n int64) string {
	// небольшая локальная замена strconv — тест не должен зависеть от fmt
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

func TestUsageWorkerDedupOffsetAndRestart(t *testing.T) {
	home := isolateHome(t)
	old := configStore.Snapshot()
	t.Cleanup(func() { configStore.Replace(old) })
	cfg := &Config{
		Sessions: map[string]*SessionInfo{"project-a": {Path: filepath.Join(home, "project-a"), Backend: "ds"}},
	}
	configStore.Replace(cfg)

	transcript := filepath.Join(home, "session.jsonl")
	content := "" +
		usageTestLine("msg_1", "deepseek", 10, 20, 1, 2, 3) +
		usageTestLine("msg_1", "deepseek", 10, 20, 1, 2, 3) + // дубль text/tool_use
		usageTestLine("msg_syn", usage.SyntheticModel, 0, 0, 0, 0, 0) +
		usageTestLine("msg_2", "deepseek", 5, 6, 7, 8, 9) +
		`{"type":"user","message":{"id":"msg_u"}}` + "\n"
	if err := os.WriteFile(transcript, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	w := &usageWorker{pending: map[string]usage.QueueItem{}}
	item := usage.QueueItem{Session: "project-a", CWD: filepath.Join(home, "project-a"), Transcript: transcript}
	w.processItem(item)

	aggs, err := usage.AggregateBetween(usage.Dir(), time.Time{}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if len(aggs) != 1 || aggs[0].Project != "project-a" || aggs[0].Backend != "ds" {
		t.Fatalf("aggregates=%+v", aggs)
	}
	if aggs[0].Calls != 2 || aggs[0].In != 15 || aggs[0].CacheRead != 26 || aggs[0].CacheWrite != 8 || aggs[0].Out != 10 || aggs[0].Think != 12 {
		t.Fatalf("aggregate=%+v", aggs[0])
	}

	// Повторный скан и «рестарт» воркера не добавляют вызовов.
	w.processItem(item)
	w2 := &usageWorker{pending: map[string]usage.QueueItem{}}
	w2.processItem(item)
	aggs, err = usage.AggregateBetween(usage.Dir(), time.Time{}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if len(aggs) != 1 || aggs[0].Calls != 2 {
		t.Fatalf("after restart aggregates=%+v", aggs)
	}
}

func TestUsageWorkerReadsAppendedLineAfterRestart(t *testing.T) {
	home := isolateHome(t)
	old := configStore.Snapshot()
	t.Cleanup(func() { configStore.Replace(old) })
	cfg := &Config{Sessions: map[string]*SessionInfo{"p": {Path: filepath.Join(home, "p"), Backend: "glm"}}}
	configStore.Replace(cfg)

	transcript := filepath.Join(home, "t.jsonl")
	if err := os.WriteFile(transcript, []byte(usageTestLine("m1", "glm", 1, 0, 0, 1, 0)), 0o600); err != nil {
		t.Fatal(err)
	}
	item := usage.QueueItem{Session: "p", CWD: filepath.Join(home, "p"), Transcript: transcript}
	(&usageWorker{pending: map[string]usage.QueueItem{}}).processItem(item)

	f, err := os.OpenFile(transcript, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(usageTestLine("m2", "glm", 2, 0, 0, 2, 0)); err != nil {
		t.Fatal(err)
	}
	f.Close()

	(&usageWorker{pending: map[string]usage.QueueItem{}}).processItem(item)
	aggs, err := usage.AggregateBetween(usage.Dir(), time.Time{}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if len(aggs) != 1 || aggs[0].Calls != 2 || aggs[0].In != 3 || aggs[0].Out != 3 {
		t.Fatalf("aggregates=%+v", aggs)
	}
}

func TestUsageWorkerStopDelayNotCoalescedWithImmediate(t *testing.T) {
	isolateHome(t)
	w := &usageWorker{pending: map[string]usage.QueueItem{}}
	now := time.Now()
	w.add(usage.QueueItem{Transcript: "/missing", DueAt: 0})
	w.add(usage.QueueItem{Transcript: "/missing", DueAt: now.Add(1500 * time.Millisecond).UnixMilli()})
	if len(w.pending) != 2 {
		t.Fatalf("pending=%+v", w.pending)
	}
	w.processDue(now)
	if len(w.pending) != 1 {
		t.Fatalf("after immediate pending=%+v", w.pending)
	}
	w.processDue(now.Add(2 * time.Second))
	if len(w.pending) != 0 {
		t.Fatalf("after delayed pending=%+v", w.pending)
	}
}

func TestUsageTarget(t *testing.T) {
	root := t.TempDir()
	cfg := &Config{
		DefaultBackend: "def",
		Sessions: map[string]*SessionInfo{
			"named": {Path: filepath.Join(root, "named"), Backend: "glm"},
			"plain": {Path: filepath.Join(root, "plain")},
		},
	}
	if p, b := usageTarget(cfg, "named", "/x", "/t"); p != "named" || b != "glm" {
		t.Fatalf("session: %s/%s", p, b)
	}
	if p, b := usageTarget(cfg, "", filepath.Join(root, "named", "sub"), "/t"); p != "named" || b != "glm" {
		t.Fatalf("cwd: %s/%s", p, b)
	}
	if p, b := usageTarget(cfg, "plain", "", "/t"); p != "plain" || b != "def" {
		t.Fatalf("default backend: %s/%s", p, b)
	}
	if p, b := usageTarget(nil, "", "/unknown/proj", "/t"); p != "proj" || b != "?" {
		t.Fatalf("unknown: %s/%s", p, b)
	}
}
