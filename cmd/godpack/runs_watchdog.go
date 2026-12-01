package main

// runs_watchdog.go — watchdog прогонов сценариев,
// listener-сторона. Синхронный nudge не нужен: красные гейты агент видит
// в выводе CLI-маркеров сразу; здесь — асинхронные аномалии:
// - осиротевший прогон: tmux-сессия исчезла и прогресса нет дольше
// runOrphanGrace → прогон закрывается failed (карточку шлёт провод
// run-failed-card по пину);
// Idle-nudge (нет прогресса при живой сессии) — позже: длинная работа ≠
// зависание, нужен порог из рецепта.

import (
	"log"
	"time"

	"github.com/MaximShalankin/godpack/internal/pins"
	"github.com/MaximShalankin/godpack/internal/recipes"
)

const (
	runsWatchdogTick = 60 * time.Second
	runOrphanGrace   = 10 * time.Minute
)

// runsWatchdogSessionExists — шов для тестов.
var runsWatchdogSessionExists = tmuxSessionExists

func startRunsWatchdog() {
	go runsWatchdogLoop()
}

func runsWatchdogLoop() {
	ticker := time.NewTicker(runsWatchdogTick)
	defer ticker.Stop()
	for range ticker.C {
		runsWatchdogPass(time.Now())
	}
}

func runsWatchdogPass(now time.Time) {
	runs, err := recipes.ListRuns("")
	if err != nil {
		return
	}
	for _, m := range runs {
		if m.Status != recipes.RunStatusRunning {
			continue
		}
		//: parked run ждёт владельца и не считается осиротевшим.
		// По сроку — auto-unpark: Unpark пишет progress-запись «сейчас»,
		// поэтому обычный grace осиротевшего прогона начинается заново,
		// а не срабатывает мгновенно. Проверяем и прогоны без SID
		// (ручной CLI): иначе их парковка не имела бы срока.
		if m.ParkedUntil != nil {
			if recipes.IsParked(m, now) {
				continue
			}
			if _, err := recipes.Unpark(m.Recipe, m.RunID, "park expired", now); err == nil {
				emitPin(pins.Event{
					Pin: "in.run.event", Session: m.SID, Source: "watchdog",
					Payload: map[string]any{
						"run": m.RunID, "recipe": m.Recipe, "kind": "parked",
						"status": "expired",
						"text":   "срок парковки истёк — прогон снова под watchdog (grace " + runOrphanGrace.String() + ")",
					},
				})
				log.Printf("[runs] прогон %s (%s): парковка истекла, auto-unpark", m.RunID, m.Recipe)
			}
		}
		if m.SID == "" {
			continue // ручные CLI-прогоны без сессии — CloseStaleRunning в automationRecipe
		}
		if runsWatchdogSessionExists(sessionName(m.SID)) {
			continue
		}
		prog, err := recipes.ReadProgress(m.Recipe, m.RunID)
		if err != nil || len(prog) == 0 {
			continue
		}
		if now.Sub(prog[len(prog)-1].TS) < runOrphanGrace {
			continue // сессия могла перезапускаться — даёмGrace
		}
		if _, err := recipes.SetStatus(m.Recipe, m.RunID, recipes.RunStatusFailed, now); err != nil {
			continue
		}
		emitPin(pins.Event{
			Pin: "in.run.event", Session: m.SID, Source: "watchdog",
			Payload: map[string]any{
				"run": m.RunID, "recipe": m.Recipe, "kind": "status",
				"status": recipes.RunStatusFailed,
				"text":   "tmux-сессия исчезла, прогресса нет " + runOrphanGrace.String(),
			},
		})
		log.Printf("[runs] прогон %s (%s) закрыт watchdog'ом: сессия %s исчезла", m.RunID, m.Recipe, m.SID)
	}
}
