package sessions

// metrics_container_test.go — метрики container-сессии читают транскрипт
// из per-session Claude HOME, не из хостового.

import (
	"testing"
	"time"

	tconfig "github.com/MaximShalankin/godpack/internal/config"
)

func TestSessionMetricsContainerHome(t *testing.T) {
	isolateHome(t) // host HOME намеренно пуст
	containerHome := t.TempDir()
	project := "/p/cont"
	now := time.Now().Format(time.RFC3339)
	writeMetricsTranscript(t, containerHome, project, []string{
		`{"type":"user","timestamp":"` + now + `","message":{"content":[{"type":"text","text":"hi"}]}}`,
		`{"type":"assistant","timestamp":"` + now + `","message":{"id":"m1","usage":{"input_tokens":42,"output_tokens":7},"content":[{"type":"tool_use"}]}}`,
	})

	old := ClaudeHomeForSession
	t.Cleanup(func() { ClaudeHomeForSession = old })
	ClaudeHomeForSession = func(session string) string {
		if session == "cont" {
			return containerHome
		}
		return ""
	}

	info := &tconfig.SessionInfo{Path: project, Container: &tconfig.ContainerRef{Enabled: true}}
	m := waitMetrics(t, "cont", info, func(m Metrics) bool { return m.Actions == 1 })
	if m.TokensIn != 42 || m.TokensOut != 7 {
		t.Fatalf("tokens in/out=%d/%d, want 42/7", m.TokensIn, m.TokensOut)
	}
}

func TestListProjectTranscriptsForHostUnchanged(t *testing.T) {
	home := isolateHome(t)
	project := "/p/host"
	writeMetricsTranscript(t, home, project, []string{`{"type":"user"}`})
	got := ListProjectTranscriptsFor("any", project)
	if len(got) != 1 {
		t.Fatalf("host transcripts = %d, want 1", len(got))
	}
}
