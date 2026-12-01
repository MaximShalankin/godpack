package main

// pins_catalog_test.go — приёмка Ф2 по опасным пинам (§4):
// зарегистрированы в каталоге, но выключены — провайдеров нет, внешним
// субъектам запрещены. Исключение — dangerousOwnerProviders: опасный пин
// с провайдером (: out.egress.set-level) — owner-only через
// авторизатор, провайдер есть по дизайну.

import (
	"errors"
	"testing"

	"github.com/MaximShalankin/godpack/internal/pins"
)

func TestDangerousPinsRegisteredAndDisabled(t *testing.T) {
	reg := pins.NewRegistry()
	registerCorePins(reg)
	bus := pins.NewBus(reg, pins.DenyDangerous{Dangerous: dangerousPins}, nil)

	payload := map[string]any{
		"cmd":  "echo hi",
		"url":  "http://127.0.0.1/",
		"path": "/tmp/x",
	}
	// Опасные пины с провайдером: owner-only не «выключенностью»,
	// а авторизатором — провайдер есть по дизайну.
	dangerousOwnerProviders := map[string]bool{"out.egress.set-level": true}
	for id := range dangerousPins {
		if _, ok := reg.Lookup(id); !ok {
			t.Errorf("%s: не зарегистрирован в каталоге", id)
			continue
		}
		if ids := bus.ProviderIDs(id); len(ids) != 0 && !dangerousOwnerProviders[id] {
			t.Errorf("%s: провайдеры %v при выключенном пине", id, ids)
		}
		if _, err := bus.Call(t.Context(), pins.Call{
			Pin: id, Caller: pins.Principal{Kind: pins.PrincipalExternal, ID: "ext"},
			Payload: payload,
		}); !errors.Is(err, pins.ErrForbidden) {
			t.Errorf("%s: внешний вызов err = %v, want forbidden", id, err)
		}
		// Владелец проходит политику: без провайдера — «выключен»
		// (no_provider), с провайдером — доходит до исполнения (на generic
		// payload падает схемой, но не forbidden/no_provider).
		_, err := bus.Call(t.Context(), pins.Call{
			Pin: id, Caller: pins.Principal{Kind: pins.PrincipalOwner, ID: "core"},
			Payload: payload,
		})
		if dangerousOwnerProviders[id] {
			if errors.Is(err, pins.ErrNoProvider) || errors.Is(err, pins.ErrForbidden) {
				t.Errorf("%s: owner с провайдером err = %v, want до провайдера", id, err)
			}
			continue
		}
		if !errors.Is(err, pins.ErrNoProvider) {
			t.Errorf("%s: owner err = %v, want no_provider", id, err)
		}
	}
}
