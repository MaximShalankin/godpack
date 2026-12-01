package permissions

import (
	"strings"
	"testing"

	"github.com/MaximShalankin/godpack/internal/config"
	"github.com/MaximShalankin/godpack/internal/pins"
)

func TestAutonomyInheritance(t *testing.T) {
	cfg := config.PermissionsConfig{Projects: map[string]config.ProjectPermissions{
		"demo": {
			Agent: config.AgentPermissions{Autonomy: "gated"},
			Sessions: map[string]config.SessionPermissions{
				"demo--i001": {Agent: config.AgentPermissions{Autonomy: "full"}},
				"typo":       {Agent: config.AgentPermissions{Autonomy: "gate"}},
			},
		},
	}}
	p := New(cfg)
	cases := []struct {
		project, session, want, source string
	}{
		{"", "", "full", "default"},
		{"unknown", "s", "full", "default"},
		{"demo", "", "gated", "project"},
		{"demo", "demo--i001", "full", "session"},
		{"demo", "typo", "gated", "session"}, // опечатка — fail closed
	}
	for _, tc := range cases {
		mode, source := p.Autonomy(tc.project, tc.session)
		if mode != tc.want || source != tc.source {
			t.Errorf("Autonomy(%q,%q)=(%q,%q), want (%q,%q)",
				tc.project, tc.session, mode, source, tc.want, tc.source)
		}
	}
}

func TestAllowPinDefaults(t *testing.T) {
	p := New(config.PermissionsConfig{})
	if d := p.AllowPin("demo", "", "out.session.send", false); !d.Allowed || d.Source != "default" {
		t.Fatalf("safe pin: %+v", d)
	}
	if d := p.AllowPin("demo", "", "out.shell.exec", true); d.Allowed || d.Source != "default" {
		t.Fatalf("dangerous без гранта: %+v", d)
	}
}

func TestAllowPinProjectAndSession(t *testing.T) {
	cfg := config.PermissionsConfig{Projects: map[string]config.ProjectPermissions{
		"demo": {
			Pins: config.PinPermissions{
				Deny:      []string{"out.session.send"},
				Dangerous: []string{"out.shell.exec"},
			},
			Sessions: map[string]config.SessionPermissions{
				"ro": {
					Pins: config.PinPermissions{
						Deny:      []string{"out.notify.text"},
						Dangerous: []string{"out.http.request"},
					},
				},
				"deny-dangerous": {
					Pins: config.PinPermissions{Deny: []string{"out.shell.exec"}},
				},
			},
		},
	}}
	p := New(cfg)

	if d := p.AllowPin("demo", "", "out.event.append", false); !d.Allowed || d.Source != "project" {
		t.Fatalf("safe project: %+v", d)
	}
	if d := p.AllowPin("demo", "", "out.session.send", false); d.Allowed || d.Source != "project" {
		t.Fatalf("deny проекта: %+v", d)
	}
	if d := p.AllowPin("demo", "", "out.shell.exec", true); !d.Allowed || d.Source != "project" {
		t.Fatalf("dangerous грант проекта: %+v", d)
	}
	if d := p.AllowPin("demo", "", "out.http.request", true); d.Allowed {
		t.Fatalf("dangerous без гранта: %+v", d)
	}
	if d := p.AllowPin("demo", "ro", "out.notify.text", false); d.Allowed || d.Source != "session" {
		t.Fatalf("deny сессии: %+v", d)
	}
	// Сессия наследует грант проекта и добавляет свой.
	if d := p.AllowPin("demo", "ro", "out.shell.exec", true); !d.Allowed {
		t.Fatalf("наследование dangerous проекта: %+v", d)
	}
	if d := p.AllowPin("demo", "ro", "out.http.request", true); !d.Allowed || d.Source != "session" {
		t.Fatalf("dangerous сессии: %+v", d)
	}
	if d := p.AllowPin("demo", "deny-dangerous", "out.shell.exec", true); d.Allowed || d.Source != "session" {
		t.Fatalf("deny побеждает allow: %+v", d)
	}
}

func TestValidate(t *testing.T) {
	valid := config.PermissionsConfig{
		Owner: "maxim",
		Projects: map[string]config.ProjectPermissions{
			"demo": {
				Agent: config.AgentPermissions{Autonomy: "gated", TimeoutS: 300},
				Pins: config.PinPermissions{
					Deny:      []string{"out.session.send"},
					Dangerous: []string{"out.shell.exec"},
				},
				Sessions: map[string]config.SessionPermissions{
					"demo--i001": {Agent: config.AgentPermissions{Autonomy: "full"}},
				},
			},
		},
	}
	if err := Validate(valid); err != nil {
		t.Fatalf("valid: %v", err)
	}

	cases := []struct {
		name string
		cfg  config.PermissionsConfig
		want string
	}{
		{"bad autonomy", config.PermissionsConfig{Projects: map[string]config.ProjectPermissions{
			"demo": {Agent: config.AgentPermissions{Autonomy: "gate"}},
		}}, "autonomy"},
		{"bad deny id", config.PermissionsConfig{Projects: map[string]config.ProjectPermissions{
			"demo": {Pins: config.PinPermissions{Deny: []string{"session.send"}}},
		}}, "deny"},
		{"bad dangerous id", config.PermissionsConfig{Projects: map[string]config.ProjectPermissions{
			"demo": {Pins: config.PinPermissions{Dangerous: []string{"shell"}}},
		}}, "dangerous"},
		{"empty project", config.PermissionsConfig{Projects: map[string]config.ProjectPermissions{
			"  ": {},
		}}, "пустой ключ проекта"},
		{"empty session", config.PermissionsConfig{Projects: map[string]config.ProjectPermissions{
			"demo": {Sessions: map[string]config.SessionPermissions{"": {}}},
		}}, "пустой ключ сессии"},
		{"negative timeout", config.PermissionsConfig{Projects: map[string]config.ProjectPermissions{
			"demo": {Agent: config.AgentPermissions{TimeoutS: -1}},
		}}, "timeout_s"},
	}
	for _, tc := range cases {
		err := Validate(tc.cfg)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err=%v, want содержит %q", tc.name, err, tc.want)
		}
	}
}

func TestAllowBusPolicy(t *testing.T) {
	dangerous := map[string]bool{
		"out.shell.exec":   true,
		"out.http.request": true,
	}
	pol := New(config.PermissionsConfig{Projects: map[string]config.ProjectPermissions{
		"demo": {
			Pins: config.PinPermissions{
				Deny:      []string{"out.session.send"},
				Dangerous: []string{"out.shell.exec"},
			},
		},
	}})
	desc := func(id string) pins.Descriptor { return pins.Descriptor{ID: id} }
	req := func(p pins.Principal, action pins.Action, project, pin string) pins.AuthRequest {
		return pins.AuthRequest{Principal: p, Descriptor: desc(pin), Action: action, Project: project}
	}

	cases := []struct {
		name string
		req  pins.AuthRequest
		ok   bool
	}{
		{"owner dangerous", req(pins.Principal{Kind: pins.PrincipalOwner}, pins.ActionCall, "demo", "out.http.request"), true},
		{"hook dangerous", req(pins.Principal{Kind: pins.PrincipalHook}, pins.ActionCall, "demo", "out.http.request"), true},
		{"addon safe", req(pins.Principal{Kind: pins.PrincipalAddon, ID: "a"}, pins.ActionCall, "demo", "out.notify.text"), true},
		{"addon deny", req(pins.Principal{Kind: pins.PrincipalAddon, ID: "a"}, pins.ActionCall, "demo", "out.session.send"), false},
		{"addon dangerous granted", req(pins.Principal{Kind: pins.PrincipalAddon, ID: "a"}, pins.ActionCall, "demo", "out.shell.exec"), true},
		{"addon dangerous ungranted", req(pins.Principal{Kind: pins.PrincipalAddon, ID: "a"}, pins.ActionCall, "demo", "out.http.request"), false},
		{"external no scopes", req(pins.Principal{Kind: pins.PrincipalExternal, ID: "ext"}, pins.ActionCall, "demo", "out.notify.text"), true},
		{"external project mismatch", req(pins.Principal{Kind: pins.PrincipalExternal, ID: "ext", Projects: []string{"other"}}, pins.ActionCall, "demo", "out.notify.text"), false},
		{"external pin mismatch", req(pins.Principal{Kind: pins.PrincipalExternal, ID: "ext", Pins: []string{"in.agent.event"}}, pins.ActionCall, "demo", "out.notify.text"), false},
		{"external scoped", req(pins.Principal{Kind: pins.PrincipalExternal, ID: "ext", Projects: []string{"demo"}, Pins: []string{"out.*"}}, pins.ActionCall, "demo", "out.notify.text"), true},
		{"external dangerous ungranted", req(pins.Principal{Kind: pins.PrincipalExternal, ID: "ext"}, pins.ActionCall, "demo", "out.http.request"), false},
	}
	for _, tc := range cases {
		err := Allow(pol, dangerous, tc.req)
		if (err == nil) != tc.ok {
			t.Errorf("%s: err=%v, want ok=%v", tc.name, err, tc.ok)
		}
	}
}
