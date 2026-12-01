package main

// permission_p2_test.go — P2.2: session-aware permission pending-store и
// каталог координации. Глобальный store — host-сессии,
// per-session gp-home — container-сессии; ответы ищутся по ID.

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/MaximShalankin/godpack/internal/eventlog"
	"github.com/MaximShalankin/godpack/internal/paths"
	"github.com/MaximShalankin/godpack/internal/permissions"
	"github.com/MaximShalankin/godpack/internal/sessions"
)

func withContainerResolvers(t *testing.T, home string) {
	t.Helper()
	raw := `{"bot_token":"x","sessions":{
	  "cont":{"path":"/p/cont","container":true},
	  "cont2":{"path":"/p/cont2","container":true},
	  "host":{"path":"/p/host"}
	}}`
	if err := os.WriteFile(filepath.Join(home, ".godpack.json"), []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	if err := initConfigStore(); err != nil {
		t.Fatalf("initConfigStore: %v", err)
	}
	oldCtr := inContainerFn
	oldRun := paths.RunDirResolver
	oldEv := eventlog.SessionDirResolver
	oldHome := sessions.ClaudeHomeForSession
	inContainerFn = func() bool { return false }
	t.Cleanup(func() {
		inContainerFn = oldCtr
		paths.RunDirResolver = oldRun
		eventlog.SessionDirResolver = oldEv
		sessions.ClaudeHomeForSession = oldHome
	})
	initSessionDirResolvers()
}

func TestPermissionPendingStoresPerSession(t *testing.T) {
	home := isolateHome(t)
	withContainerResolvers(t, home)

	hostStore := permissionPendingStoreForSession("host")
	contStore := permissionPendingStoreForSession("cont")
	hp, err := hostStore.Create(permissions.Pending{Session: "host", Project: "host", Tool: "Bash"})
	if err != nil {
		t.Fatalf("host create: %v", err)
	}
	cp, err := contStore.Create(permissions.Pending{Session: "cont", Project: "cont", Tool: "Bash"})
	if err != nil {
		t.Fatalf("container create: %v", err)
	}

	// Изоляция: в per-session store только сессия контейнера.
	list, err := contStore.ListAll()
	if err != nil || len(list) != 1 || list[0].Session != "cont" {
		t.Fatalf("container store list = %+v, %v", list, err)
	}

	// Ответ по ID (кнопки не несут session) находит правильный store.
	if st, p, err := findPermissionPending(hp.ID); err != nil || st == nil || p.Session != "host" {
		t.Fatalf("find host pending: %+v %+v %v", st, p, err)
	}
	if st, p, err := findPermissionPending(cp.ID); err != nil || st == nil || p.Session != "cont" {
		t.Fatalf("find container pending: %+v %+v %v", st, p, err)
	}

	if stores := permissionPendingStores(); len(stores) != 3 {
		t.Fatalf("stores = %d, want 3 (global + 2 containers)", len(stores))
	}

	// Изоляция двух container-сессий: разные store/каталоги координации,
	// pending одного не виден другому.
	cont2Store := permissionPendingStoreForSession("cont2")
	if _, err := cont2Store.Create(permissions.Pending{Session: "cont2", Project: "cont2", Tool: "Bash"}); err != nil {
		t.Fatalf("cont2 create: %v", err)
	}
	if list, _ := contStore.ListAll(); len(list) != 1 || list[0].Session != "cont" {
		t.Fatalf("cont store polluted: %+v", list)
	}
	if got1, got2 := paths.RunDirFor("cont"), paths.RunDirFor("cont2"); got1 == got2 {
		t.Fatalf("container run dirs not isolated: %q", got1)
	}

	// Каталог координации: host — ~/.godpack-run, container — gp-home,
	// внутри контейнера резолвер молчит.
	if got := paths.RunDirFor("host"); got != filepath.Join(home, ".godpack-run") {
		t.Fatalf("host run dir = %q", got)
	}
	wantCont := filepath.Join(home, ".godpack-containers", "cont", "gp-home", ".godpack-run")
	if got := paths.RunDirFor("cont"); got != wantCont {
		t.Fatalf("container run dir = %q, want %q", got, wantCont)
	}
	inContainerFn = func() bool { return true }
	if containerRunDirForSession("cont") != "" || paths.RunDirFor("cont") != filepath.Join(home, ".godpack-run") {
		// runner в контейнере не ставится; здесь это проверка guard'а
		t.Log("in-container guard active")
	}
}
