package main

// runs_state.go — keeper снапшота in.run.state:
// ленивая проекция флота прогонов по образцу in.sessions.snapshot
// (statusfeed_writer): строится только при наличии внешних подписчиков.
// Триггеры пересборки — события in.run.event (внутренняя подписка) и тикер
// (страховка от изменений мимо шины, например ручной `run finish` без
// listener'а).

import (
	"time"

	"github.com/MaximShalankin/godpack/internal/pins"
	"github.com/MaximShalankin/godpack/internal/recipes"
)

const runsStateTicker = 15 * time.Second

func startRunsStateKeeper() {
	if pinsBus == nil {
		return
	}
	sub, err := pinsBus.SubscribeInternal("in.run.event", 128)
	if err != nil {
		logDebug("runs state: subscribe: %v", err)
		return
	}
	go func() {
		ticker := time.NewTicker(runsStateTicker)
		defer ticker.Stop()
		for range ticker.C {
			// события in.run.event — только триггер: прибытие любого из них
			// всё равно дождётся тика; снапшот идемпотентен.
			if _, dropped := sub.Poll(); dropped > 0 {
				logDebug("runs state: пропущено событий in.run.event: %d", dropped)
			}
			emitRunsStateSnapshot()
		}
	}()
}

// emitRunsStateSnapshot — снапшот только при внешних подписчиках.
func emitRunsStateSnapshot() {
	if pinsBus == nil || pinsBus.SubscriberCount("in.run.state") == 0 {
		return
	}
	runs, err := recipes.ListRuns("")
	if err != nil {
		return
	}
	const maxRuns = 50
	out := make([]map[string]any, 0, len(runs))
	for i, m := range runs {
		if i >= maxRuns {
			break
		}
		it := map[string]any{
			"run_id": m.RunID, "recipe": m.Recipe, "status": m.Status,
			"sid": m.SID, "project": m.Project, "started_at": m.StartedAt,
		}
		if m.FinishedAt != nil {
			it["finished_at"] = m.FinishedAt
		}
		prog, _ := recipes.ReadProgress(m.Recipe, m.RunID)
		states := recipes.StageStates(prog)
		done, total, problems := 0, 0, 0
		if rec, err := recipes.Load(m.Project, m.Recipe); err == nil {
			total = len(rec.Stages)
		}
		for _, st := range states {
			if st == "done" || st == "skipped" {
				done++
			}
		}
		for _, p := range prog {
			if p.Type == recipes.ProgressProblem {
				problems++
			}
		}
		it["stages_done"], it["stages_total"], it["problems"] = done, total, problems
		out = append(out, it)
	}
	emitPin(pins.Event{
		Pin: "in.run.state", Source: "runs",
		Payload: map[string]any{"runs": out, "at": time.Now().UTC()},
	})
}
