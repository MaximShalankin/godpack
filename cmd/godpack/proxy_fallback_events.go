package main

// proxy_fallback_events.go — события fallback LiteLLM в eventlog
//. Watcher живёт в internal/proxy и диффит счётчики
// /metrics/; здесь — запись в журнал сессии gateway, чтобы срабатывание
// запасного маршрута было видно в web UI и не было тихой деградацией.

import (
	"context"
	"fmt"

	"github.com/MaximShalankin/godpack/internal/eventlog"
	"github.com/MaximShalankin/godpack/internal/proxy"
)

// gatewayEventSession — не настоящая сессия проекта: журнал шлюза.
const gatewayEventSession = "gateway"

// startProxyFallbackWatcher запускает поллинг fallback-метрик (горутина
// listener'а). Без proxies.litellm — тихий no-op.
func startProxyFallbackWatcher() {
	w := &proxy.FallbackWatcher{
		Config: currentConfig,
		Logf:   logDebug,
		Emit:   appendGatewayFallbackEvent,
	}
	go w.Run(context.Background())
}

func appendGatewayFallbackEvent(ev proxy.FallbackEvent) {
	outcome := "success"
	text := fmt.Sprintf("gateway fallback: %s → %s", ev.Requested, ev.Fallback)
	if ev.Failed {
		outcome = "failed"
		text = fmt.Sprintf("gateway fallback failed: %s → %s", ev.Requested, ev.Fallback)
	}
	if ev.Count > 1 {
		text += fmt.Sprintf(" (×%d)", ev.Count)
	}
	appendSessionEvent(gatewayEventSession, eventlog.Event{
		Source: eventlog.SourceSystem,
		Type:   eventlog.TypeSystem,
		Role:   eventlog.RoleSystem,
		Text:   text,
		Meta: map[string]any{
			"gateway":         "litellm",
			"requested_model": ev.Requested,
			"fallback_model":  ev.Fallback,
			"outcome":         outcome,
			"count":           ev.Count,
		},
	})
}
