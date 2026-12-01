package sessions

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	tconfig "github.com/MaximShalankin/godpack/internal/config"
)

// isolateHome — тестовая изоляция HOME/TGTMUX_HOME (копия хелпера main:
// пакет не может импортировать main).
func isolateHome(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("TGTMUX_HOME", dir)
	return dir
}

func writeMetricsTranscript(t *testing.T, home, project string, lines []string) string {
	t.Helper()
	dir := filepath.Join(home, ".claude", "projects", EncodeProjectPath(project))
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "session.jsonl")
	content := ""
	for _, line := range lines {
		content += line + "\n"
	}
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func waitMetrics(t *testing.T, session string, info *tconfig.SessionInfo, pred func(Metrics) bool) Metrics {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		m := GetMetrics(session, info, true)
		if m.Ready && pred(m) {
			return m
		}
		time.Sleep(10 * time.Millisecond)
	}
	m := GetMetrics(session, info, true)
	t.Fatalf("metrics not ready/expected: %+v", m)
	return m
}

func TestSessionMetricsDedupesUsageAndCountsActions(t *testing.T) {
	home := isolateHome(t)
	project := filepath.Join(home, "proj")
	if err := os.MkdirAll(project, 0755); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Format(time.RFC3339)
	writeMetricsTranscript(t, home, project, []string{
		`{"type":"user","timestamp":"` + now + `","message":{"content":[{"type":"text","text":"hi"}]}}`,
		`{"type":"assistant","timestamp":"` + now + `","message":{"id":"m1","usage":{"input_tokens":100,"cache_creation_input_tokens":10,"cache_read_input_tokens":50,"output_tokens":20},"content":[{"type":"thinking"}]}}`,
		`{"type":"assistant","timestamp":"` + now + `","message":{"id":"m1","usage":{"input_tokens":100,"cache_creation_input_tokens":10,"cache_read_input_tokens":50,"output_tokens":20},"content":[{"type":"tool_use"}]}}`,
		`{"type":"assistant","timestamp":"` + now + `","message":{"id":"m1","usage":{"input_tokens":100,"cache_creation_input_tokens":10,"cache_read_input_tokens":50,"output_tokens":20},"content":[{"type":"tool_use"}]}}`,
		`{"type":"assistant","timestamp":"` + now + `","message":{"id":"m2","usage":{"input_tokens":20,"cache_read_input_tokens":30,"output_tokens":5},"content":[{"type":"tool_use"}]}}`,
	})
	info := &tconfig.SessionInfo{Path: project}
	m := waitMetrics(t, "metrics-1", info, func(m Metrics) bool { return m.Actions == 3 })
	if m.TokensIn != 210 || m.TokensOut != 25 {
		t.Fatalf("tokens in/out=%d/%d, want 210/25", m.TokensIn, m.TokensOut)
	}
	if m.CacheRead != 80 || m.CacheCreate != 10 {
		t.Fatalf("cache read/create=%d/%d", m.CacheRead, m.CacheCreate)
	}
	if m.TodayActions != 3 || m.TodayIn != 210 || m.TodayOut != 25 {
		t.Fatalf("today=%+v", m)
	}
}

func TestSessionMetricsIncremental(t *testing.T) {
	home := isolateHome(t)
	project := filepath.Join(home, "proj")
	if err := os.MkdirAll(project, 0755); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Format(time.RFC3339)
	path := writeMetricsTranscript(t, home, project, []string{
		`{"type":"assistant","timestamp":"` + now + `","message":{"id":"m1","usage":{"input_tokens":10,"output_tokens":2},"content":[{"type":"tool_use"}]}}`,
	})
	info := &tconfig.SessionInfo{Path: project}
	waitMetrics(t, "metrics-2", info, func(m Metrics) bool { return m.Actions == 1 && m.TokensIn == 10 })

	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	// Повтор того же message id не должен удвоить usage; новый tool_use — считается.
	lines := `{"type":"assistant","timestamp":"` + now + `","message":{"id":"m1","usage":{"input_tokens":10,"output_tokens":2},"content":[{"type":"tool_use"}]}}` + "\n" +
		`{"type":"assistant","timestamp":"` + now + `","message":{"id":"m2","usage":{"input_tokens":5,"output_tokens":1},"content":[{"type":"tool_use"}]}}` + "\n"
	if _, err := f.WriteString(lines); err != nil {
		t.Fatal(err)
	}
	f.Close()

	m := waitMetrics(t, "metrics-2", info, func(m Metrics) bool { return m.Actions == 3 })
	if m.TokensIn != 15 || m.TokensOut != 3 {
		t.Fatalf("incremental tokens=%d/%d, want 15/3 (%+v)", m.TokensIn, m.TokensOut, m)
	}
}

func TestSessionMetricsResetOnTruncate(t *testing.T) {
	home := isolateHome(t)
	project := filepath.Join(home, "proj")
	if err := os.MkdirAll(project, 0755); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Format(time.RFC3339)
	path := writeMetricsTranscript(t, home, project, []string{
		`{"type":"assistant","timestamp":"` + now + `","message":{"id":"m1","usage":{"input_tokens":100,"output_tokens":10},"content":[{"type":"tool_use"}]}}`,
	})
	info := &tconfig.SessionInfo{Path: project}
	waitMetrics(t, "metrics-3", info, func(m Metrics) bool { return m.TokensIn == 100 })

	// Имитация compaction/перезаписи: файл стал короче.
	if err := os.WriteFile(path, []byte(
		`{"type":"assistant","timestamp":"`+now+`","message":{"id":"m9","usage":{"input_tokens":7,"output_tokens":1},"content":[{"type":"tool_use"}]}}`+"\n",
	), 0600); err != nil {
		t.Fatal(err)
	}
	m := waitMetrics(t, "metrics-3", info, func(m Metrics) bool { return m.TokensIn == 7 && m.Actions == 1 })
	if m.TokensOut != 1 {
		t.Fatalf("reset metrics=%+v", m)
	}
}

func TestSessionMetricsNoTranscript(t *testing.T) {
	home := isolateHome(t)
	project := filepath.Join(home, "empty")
	if err := os.MkdirAll(project, 0755); err != nil {
		t.Fatal(err)
	}
	m := GetMetrics("metrics-empty", &tconfig.SessionInfo{Path: project}, false)
	if m.Ready {
		// без warm — ещё не считали; это ок, главное не паника и нули
		t.Logf("not ready yet: %+v", m)
	}
	m = waitMetrics(t, "metrics-empty", &tconfig.SessionInfo{Path: project}, func(m Metrics) bool { return m.Ready })
	if m.Actions != 0 || m.TokensIn != 0 {
		t.Fatalf("empty metrics=%+v", m)
	}
}
