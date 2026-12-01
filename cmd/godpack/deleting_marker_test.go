package main

import (
	"strings"
	"testing"
	"time"

	"github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/container"
	"github.com/MaximShalankin/godpack/internal/eventlog"
	"github.com/MaximShalankin/godpack/internal/instances"
	"github.com/MaximShalankin/godpack/internal/paths"
)

// TestContainerStartGuard — табличный гвард автостарта контейнера
// : маркер «удаляется», отсутствие в конфиге и tombstone в
// registry запрещают старт; живая сессия (в конфиге, registry active)
// стартует — restart при рассинхронизации ломать нельзя.
func TestContainerStartGuard(t *testing.T) {
	isolateHome(t)
	live := &Config{Sessions: map[string]*SessionInfo{"repo--i001": {}}}
	svc := instances.NewService(paths.Home())

	t.Run("маркер удаляется — отказ", func(t *testing.T) {
		if err := markSessionDeleting("repo--i001"); err != nil {
			t.Fatal(err)
		}
		defer clearSessionDeleting("repo--i001")
		if err := containerStartGuard(live, "repo--i001"); err == nil {
			t.Fatal("want refuse: маркер удаляется")
		}
	})
	t.Run("нет в конфиге — отказ", func(t *testing.T) {
		if err := containerStartGuard(&Config{Sessions: map[string]*SessionInfo{}}, "repo--i001"); err == nil {
			t.Fatal("want refuse: сессии нет в конфиге")
		}
	})
	t.Run("nil конфиг — отказ", func(t *testing.T) {
		if err := containerStartGuard(nil, "repo--i001"); err == nil {
			t.Fatal("want refuse: nil config")
		}
	})
	for _, st := range []string{instances.StatusDeleted, instances.StatusMerged} {
		t.Run("tombstone "+st+" — отказ", func(t *testing.T) {
			if err := svc.RecordCreated("repo", instances.Instance{ID: "i001"}); err != nil {
				t.Fatal(err)
			}
			var err error
			if st == instances.StatusDeleted {
				err = svc.RecordDeleted("repo", "i001")
			} else {
				err = svc.RecordMerged("repo", "i001", "abc123")
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := containerStartGuard(live, "repo--i001"); err == nil {
				t.Fatalf("want refuse: registry %s", st)
			}
		})
	}
	t.Run("живая сессия — разрешено", func(t *testing.T) {
		if err := svc.RecordCreated("repo", instances.Instance{ID: "i002"}); err != nil {
			t.Fatal(err)
		}
		cfg := &Config{Sessions: map[string]*SessionInfo{"repo--i002": {}}}
		if err := containerStartGuard(cfg, "repo--i002"); err != nil {
			t.Fatalf("живой ребёнок должен стартовать: %v", err)
		}
	})
	t.Run("обычная сессия без registry — разрешено", func(t *testing.T) {
		cfg := &Config{Sessions: map[string]*SessionInfo{"plain": {}}}
		if err := containerStartGuard(cfg, "plain"); err != nil {
			t.Fatalf("plain-сессия: %v", err)
		}
	})
}

// TestFinishStopsContainerWithoutTmux — регресс: «tmux мёртв,
// контейнер жив» — stop обязан выполняться безусловно, а сессия из конфига
// удаляется ДО stop (deliver-автостарт в этом окне пересоздавал контейнер).
func TestFinishStopsContainerWithoutTmux(t *testing.T) {
	repo, _, ctx := setupLifecycle(t)
	createLifecycleInstance(t, ctx)
	// Контейнерный ребёнок: профиль и в живом ctx.Config (флаг для stop
	// читается отсюда), и на диске.
	ctx.Config.Sessions["repo--i001"].Container = &config.ContainerRef{Enabled: true}
	if err := withConfigUpdate(func(c *Config) error {
		c.Sessions["repo--i001"].Container = &config.ContainerRef{Enabled: true}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	oldTmux, oldKill, oldStop := tmuxSessionExists, killTmuxSessionAndWait, containerStopFn
	t.Cleanup(func() {
		tmuxSessionExists, killTmuxSessionAndWait, containerStopFn = oldTmux, oldKill, oldStop
	})
	// Listener-окружение: per-session run-dir резолвер активен. Маркер
	// «удаляется» обязан жить в глобальном RunDir — per-session путь
	// «переезжает» ровно в момент config-delete (резолвер зависит от
	// наличия сессии в конфиге).
	oldResolver := paths.RunDirResolver
	paths.RunDirResolver = containerRunDirForSession
	t.Cleanup(func() { paths.RunDirResolver = oldResolver })
	tmuxSessionExists = func(string) bool { return false } // tmux мёртв
	killTmuxSessionAndWait = func(string, time.Duration) error { return nil }
	var stopped []string
	containerStopFn = func(name string) error {
		stopped = append(stopped, name)
		// В момент stop сессия обязана быть уже удалена из конфига на
		// диске (config-delete первым) — иначе deliver-автостарт listener'а
		// пересоздаст контейнер.
		if cfg, err := loadConfig(); err == nil && cfg.Sessions["repo--i001"] != nil {
			t.Error("container stop вызван ДО удаления сессии из конфига")
		}
		if !isSessionDeleting("repo--i001") {
			t.Error("container stop вызван без маркера «удаляется»")
		}
		return nil
	}

	if err := finishInstanceWithOptions(ctx, "i001", instances.ClaimDeleted, true, true); err != nil {
		t.Fatal(err)
	}
	want := container.SafeName("repo--i001")
	if len(stopped) != 1 || stopped[0] != want {
		t.Fatalf("container stop = %v, want [%s] (безусловный, tmux мёртв)", stopped, want)
	}
	_ = repo
}

// TestDeliverRefusesAutostartWhenDeleting — регресс: deliver в
// listener'е со stale-конфигом (сессия ещё есть) при живом маркере
// «удаляется» НЕ автостартует сессию и не пересоздаёт контейнер.
func TestDeliverRefusesAutostartWhenDeleting(t *testing.T) {
	isolateHome(t)
	dir := t.TempDir()
	cfg := &Config{Sessions: map[string]*SessionInfo{
		"repo--i001": {Path: dir, Container: &config.ContainerRef{Enabled: true}},
	}}
	if err := markSessionDeleting("repo--i001"); err != nil {
		t.Fatal(err)
	}

	oldTmux, oldStart := tmuxSessionExists, startContainerPaneFn
	t.Cleanup(func() { tmuxSessionExists, startContainerPaneFn = oldTmux, oldStart })
	tmuxSessionExists = func(string) bool { return false }
	started := 0
	startContainerPaneFn = func(_ *Config, _, _ string, _ bool) error {
		started++
		return nil
	}

	_, err := deliverUserTextImpl(cfg, "repo--i001", "ping", eventlog.SourceSystem, nil)
	if err == nil || !strings.Contains(err.Error(), "being deleted") {
		t.Fatalf("deliver должен отказать с being deleted: %v", err)
	}
	if started != 0 {
		t.Fatal("контейнер пересоздан при delete-маркере")
	}
}

// TestRecreateClearsDeletingMarker — id переиспользован: создание сессии
// с тем же именем снимает маркер, автостарт снова возможен.
func TestRecreateClearsDeletingMarker(t *testing.T) {
	repo, _, ctx := setupLifecycle(t)
	createLifecycleInstance(t, ctx)
	if err := markSessionDeleting("repo--i001"); err != nil {
		t.Fatal(err)
	}
	// Повторное создание с тем же id (worktree/ветка уже есть).
	if _, err := createInstance(ctx, "i001", "HEAD", "again", instances.Zones{}); err != nil {
		t.Fatal(err)
	}
	if isSessionDeleting("repo--i001") {
		t.Fatal("маркер «удаляется» пережил пересоздание")
	}
	_ = repo
}
