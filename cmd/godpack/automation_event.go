package main

// automation_event.go — event-триггеры автоматизаций (slice 5).
// Подписка идёт на in.instance.event через pins.Bus (infra-подписчик,
// не считается UI-слушателем). Событие запускает automationRunAsync;
// per-name lock не даёт параллельным сработкам перемешаться.

import (
	"context"
	"log"

	"github.com/MaximShalankin/godpack/internal/automation"
	"github.com/MaximShalankin/godpack/internal/pins"
)

// Seams для тестов.
var (
	automationEventRun    = automationRunAsync
	automationEventConfig = currentConfig
)

func startAutomationEventWorker() {
	go automationEventLoop()
}

func automationEventLoop() {
	if !pinsBusActive || pinsBus == nil {
		return
	}
	sub, err := pinsBus.SubscribeInternal(automation.DefaultEventPin, 256)
	if err != nil {
		log.Printf("[automation] event trigger: subscribe %s: %v", automation.DefaultEventPin, err)
		return
	}
	defer sub.Close()
	for {
		if !sub.Wait(context.Background()) {
			return
		}
		events, dropped := sub.Poll()
		if dropped > 0 {
			log.Printf("[automation] event trigger: dropped %d events", dropped)
		}
		for _, ev := range events {
			handleAutomationEvent(ev)
		}
	}
}

func handleAutomationEvent(ev pins.Event) {
	cfg := automationEventConfig()
	if cfg == nil {
		return
	}
	for i := range cfg.Automations {
		a := &cfg.Automations[i]
		if automationEventMatches(a, ev) {
			automationEventRun(a.Name)
		}
	}
}

func automationEventMatches(a *Automation, ev pins.Event) bool {
	if a == nil || !a.Enabled || a.Trigger.Type != "event" {
		return false
	}
	if automation.EffectiveEventPin(a) != ev.Pin {
		return false
	}
	kind := pinString(ev.PayloadMap()["kind"])
	return automation.EventKindAllowed(a.Trigger.Kinds, kind)
}
