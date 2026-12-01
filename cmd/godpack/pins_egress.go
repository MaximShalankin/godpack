package main

// pins_egress.go — pins-контур управления egress-уровнями:
// out.egress.set-level (Dangerous, owner-only по модели) —
// единственная точка runtime-смены уровня сессии/дефолта: validate →
// saveConfig → reconcile (EgressApply) → событие in.egress.policy-changed
// (провод в TG) → результат с detail. Провайдер НЕ пересоздаёт контейнер
// и не трогает proxy-env: смена применяется reconfigure'ом squid (P0:
// живые CONNECT не рвутся).

import (
	"context"
	"fmt"

	"github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/pins"
)

// Пины контура уровней.
const (
	egressSetLevelPin      = "out.egress.set-level"
	egressPolicyChangedPin = "in.egress.policy-changed"
)

// egressSetLevelProvider — провайдер out.egress.set-level[egress].
// Payload: {session?|"default", level, ttl?}. ttl — не в v1 (временные
// гранты отложены дизайном): заданный ttl — понятная ошибка.
func egressSetLevelProvider(_ context.Context, c pins.Call) (pins.ProviderResult, error) {
	payload := c.PayloadMap()
	session := pinString(payload["session"])
	level := pinString(payload["level"])
	if level == "" {
		return pins.ProviderResult{}, fmt.Errorf("%w: нужен level (none|locked|open)", pins.ErrBadRequest)
	}
	if err := config.ValidateEgressLevel(level); err != nil {
		return pins.ProviderResult{}, fmt.Errorf("%w: %v", pins.ErrBadRequest, err)
	}
	if ttl := pinString(payload["ttl"]); ttl != "" && ttl != "0" {
		return pins.ProviderResult{}, fmt.Errorf("%w: ttl — временные гранты не в v1", pins.ErrBadRequest)
	}
	target := session
	if target == "" {
		target = "default"
	}

	// validate → saveConfig (сериализованный read-modify-write).
	var old string
	err := withConfigUpdate(func(cfg *Config) error {
		if target == "default" {
			old = cfg.ContainerEgressLevel()
			cfg.Container.EgressLevel = level
			return nil
		}
		info := cfg.Sessions[target]
		if info == nil {
			return fmt.Errorf("неизвестная сессия %q", target)
		}
		if !info.ContainerEnabled() {
			return fmt.Errorf("сессия %q не контейнерная — уровень ей не нужен", target)
		}
		old = cfg.SessionEgressLevel(target)
		info.EgressLevel = level
		return nil
	})
	if err != nil {
		return pins.ProviderResult{OK: false, Error: err.Error()}, err
	}

	// EgressApply через reconciler (режим off — no-op, уровень просто
	// сохранён и вступит в силу при включении proxy).
	st, rerr := reconcileEgressPolicy(currentConfig())
	applied := rerr == nil && st.Applied
	detail := map[string]any{
		"session":   target,
		"old_level": old,
		"new_level": level,
		"applied":   applied,
	}
	// in.egress.policy-changed (+провод в TG): Session конверта — только
	// для реальной сессии (default → общий чат).
	evPayload := map[string]any{
		"kind":      "policy_changed",
		"session":   target,
		"old_level": old,
		"new_level": level,
		"applied":   applied,
	}
	ev := pins.Event{
		Pin:     egressPolicyChangedPin,
		Source:  "egress-set-level",
		Payload: evPayload,
	}
	if target != "default" {
		ev.Session = target
	}
	if rerr != nil {
		msg := rerr.Error()
		detail["error"] = msg
		evPayload["error"] = pinText(msg, 200)
		emitPin(ev)
		// Уровень сохранён (ticker доконвергирует), но применить сейчас не
		// удалось — вызывающий должен это видеть.
		return pins.ProviderResult{OK: false, Error: msg, Detail: detail}, rerr
	}
	emitPin(ev)
	return pins.ProviderResult{OK: true, Detail: detail}, nil
}
