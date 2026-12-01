package main

// container_logs_test.go — мост наблюдаемости container-сессий (P2.1):
// event log / last / pending-user / usage резолвятся в per-session
// gp-home, host-сессии не меняются, внутри контейнера резолверы молчат.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MaximShalankin/godpack/internal/eventlog"
	"github.com/MaximShalankin/godpack/internal/sessions"
)

func TestContainerLogsResolvers(t *testing.T) {
	home := isolateHome(t)
	raw := `{"bot_token":"x","sessions":{
	  "cont":{"path":"/p/cont","container":true},
	  "host":{"path":"/p/host"}
	}}`
	if err := os.WriteFile(filepath.Join(home, ".godpack.json"), []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	if err := initConfigStore(); err != nil {
		t.Fatalf("initConfigStore: %v", err)
	}

	oldCtr := inContainerFn
	inContainerFn = func() bool { return false }
	oldResolver := eventlog.SessionDirResolver
	oldHome := sessions.ClaudeHomeForSession
	t.Cleanup(func() {
		inContainerFn = oldCtr
		eventlog.SessionDirResolver = oldResolver
		sessions.ClaudeHomeForSession = oldHome
	})
	initSessionDirResolvers()

	wantRoot := filepath.Join(home, ".godpack-containers", "cont", "gp-home", ".godpack-logs")
	if got := containerSessionLogsRoot("cont"); got != wantRoot {
		t.Fatalf("logs root = %q, want %q", got, wantRoot)
	}
	if got := containerEventsDirForSession("cont"); got != filepath.Join(wantRoot, "events") {
		t.Fatalf("events dir = %q", got)
	}
	if got := containerEventsDirForSession("host"); got != "" {
		t.Fatalf("host session must use global events, got %q", got)
	}
	wantHome := filepath.Join(home, ".godpack-containers", "cont", "home")
	if got := claudeHomeForSession("cont"); got != wantHome {
		t.Fatalf("claude home = %q, want %q", got, wantHome)
	}
	if got := claudeHomeForSession("host"); got != "" {
		t.Fatalf("host claude home must be empty, got %q", got)
	}
	qs := containerUsageQueuePaths()
	if len(qs) != 1 || qs[0] != filepath.Join(wantRoot, "usage", "queue.jsonl") {
		t.Fatalf("usage queues = %v", qs)
	}

	lp, _ := lastAssistantPath("cont")
	if !strings.HasPrefix(lp, filepath.Join(wantRoot, "last")+string(os.PathSeparator)) {
		t.Fatalf("container last path = %q", lp)
	}
	pp, _ := pendingUserPath("cont")
	if !strings.HasPrefix(pp, filepath.Join(wantRoot, "pending-user")+string(os.PathSeparator)) {
		t.Fatalf("container pending path = %q", pp)
	}
	hp, _ := lastAssistantPath("host")
	if !strings.HasPrefix(hp, filepath.Join(home, ".godpack-logs", "last")+string(os.PathSeparator)) {
		t.Fatalf("host last path = %q", hp)
	}

	// Внутри контейнера мосты не включаются: пути уже per-session.
	inContainerFn = func() bool { return true }
	if containerEventsDirForSession("cont") != "" || claudeHomeForSession("cont") != "" ||
		len(containerUsageQueuePaths()) != 0 {
		t.Fatal("resolvers must be silent inside container")
	}
}
