package main

// pins_automation.go — выход домена automation:
//
//	тик / /schedule run / кнопка списка → out.automation.run[automation]
// → runAutomationActionSync
//
// Запуск вне расписания остаётся fire-and-forget: адаптер не ждёт
// провайдера, вызывающий сразу получает ack (поведение).
// Вне listener'а (CLI, тесты) — прямой вызов реализации.

import (
	"context"
	"fmt"
	"time"

	"github.com/MaximShalankin/godpack/internal/pins"
)

// automationRunTimeout — потолок вызова: headless-прогон живёт до 30 мин
// (runClaudeHeadless), спавн/инъекция — секунды; лимит пина с запасом.
const automationRunTimeout = 35 * time.Minute

// automationRunSync — шов реализации (тесты подменяют).
var automationRunSync = runAutomationActionSync

// automationRunAsync — адаптер: запустить автоматизацию и не ждать.
func automationRunAsync(name string) {
	if !pinsBusActive || pinsBus == nil {
		go runAutomationAction(name)
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), automationRunTimeout)
		defer cancel()
		res, err := pinsBus.Call(ctx, pins.Call{
			Pin:     "out.automation.run",
			Target:  "automation",
			Caller:  pins.Principal{Kind: pins.PrincipalOwner, ID: "core"},
			Payload: map[string]any{"name": name},
		})
		if err != nil {
			logDebug("out.automation.run %q: %v", name, err)
			return
		}
		if !res.OK {
			msg := res.Error
			if len(res.Results) > 0 && res.Results[0].Error != "" {
				msg = res.Results[0].Error
			}
			logDebug("out.automation.run %q: %s", name, msg)
		}
	}()
}

// automationRunProvider — провайдер out.automation.run[automation].
func automationRunProvider(_ context.Context, c pins.Call) (pins.ProviderResult, error) {
	name := pinString(c.PayloadMap()["name"])
	if name == "" {
		return pins.ProviderResult{}, fmt.Errorf("%w: нужен name", pins.ErrBadRequest)
	}
	outcome, err := automationRunSync(name)
	detail := map[string]any{"name": name, "outcome": outcome}
	if err != nil {
		return pins.ProviderResult{OK: false, Error: err.Error(), Detail: detail}, err
	}
	return pins.ProviderResult{OK: true, Detail: detail}, nil
}
