package main

// pins_auth_test.go — подключение политики к шине: owner/hook
// доверенные, addon/external проходят политику проект → сессия, опасные
// пины — только по гранту; конфиг перечитывается без рестарта.

import (
	"errors"
	"testing"

	"github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/pins"
)

func TestPermissionsAuthorizer(t *testing.T) {
	isolateHome(t)
	old := configStore.Snapshot()
	t.Cleanup(func() { configStore.Replace(old) })
	configStore.Replace(&Config{Permissions: config.PermissionsConfig{
		Projects: map[string]config.ProjectPermissions{
			"demo": {Pins: config.PinPermissions{Deny: []string{"out.session.send"}}},
		},
	}})

	a := permissionsAuthorizer{dangerous: dangerousPins}
	req := func(p pins.Principal, pin string, action pins.Action) pins.AuthRequest {
		return pins.AuthRequest{
			Principal: p, Descriptor: pins.Descriptor{ID: pin},
			Action: action, Project: "demo",
		}
	}

	if err := a.Authorize(req(pins.Principal{Kind: pins.PrincipalOwner}, "out.shell.exec", pins.ActionCall)); err != nil {
		t.Fatalf("owner: %v", err)
	}
	if err := a.Authorize(req(pins.Principal{Kind: pins.PrincipalHook}, "out.shell.exec", pins.ActionCall)); err != nil {
		t.Fatalf("hook: %v", err)
	}

	addon := pins.Principal{Kind: pins.PrincipalAddon, ID: "x"}
	if err := a.Authorize(req(addon, "out.notify.text", pins.ActionCall)); err != nil {
		t.Fatalf("safe pin: %v", err)
	}
	if err := a.Authorize(req(addon, "out.session.send", pins.ActionCall)); !errors.Is(err, pins.ErrForbidden) {
		t.Fatalf("deny проекта: %v", err)
	}
	if err := a.Authorize(req(addon, "out.shell.exec", pins.ActionCall)); !errors.Is(err, pins.ErrForbidden) {
		t.Fatalf("опасный без гранта: %v", err)
	}

	// Конфиг меняется без рестарта — политика перечитывается.
	configStore.Replace(&Config{Permissions: config.PermissionsConfig{
		Projects: map[string]config.ProjectPermissions{
			"demo": {Pins: config.PinPermissions{Dangerous: []string{"out.shell.exec"}}},
		},
	}})
	if err := a.Authorize(req(addon, "out.shell.exec", pins.ActionCall)); err != nil {
		t.Fatalf("грант опасного: %v", err)
	}

	// Скоупы внешнего токена.
	ext := pins.Principal{Kind: pins.PrincipalExternal, ID: "ext", Projects: []string{"other"}, Pins: []string{"out.*"}}
	if err := a.Authorize(req(ext, "out.notify.text", pins.ActionCall)); !errors.Is(err, pins.ErrForbidden) {
		t.Fatalf("чужой проект: %v", err)
	}
	ext.Projects = []string{"demo"}
	ext.Pins = []string{"in.agent.event"}
	if err := a.Authorize(req(ext, "out.notify.text", pins.ActionCall)); !errors.Is(err, pins.ErrForbidden) {
		t.Fatalf("чужой пин: %v", err)
	}
	ext.Pins = []string{"out.*"}
	if err := a.Authorize(req(ext, "out.notify.text", pins.ActionCall)); err != nil {
		t.Fatalf("scoped external: %v", err)
	}
}
