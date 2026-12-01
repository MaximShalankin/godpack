package permissions

// child_policy_test.go —/P3: child-сессия `<base>--iNNN`
// наследует access-политику mother-проекта, если своей нет.

import (
	"testing"

	"github.com/MaximShalankin/godpack/internal/config"
)

func TestChildInheritsMotherPolicy(t *testing.T) {
	cfg := config.PermissionsConfig{Projects: map[string]config.ProjectPermissions{
		"proj": {
			Agent: config.AgentPermissions{Autonomy: "gated"},
			Pins: config.PinPermissions{
				Deny:      []string{"danger"},
				Dangerous: []string{"net"},
			},
			Sessions: map[string]config.SessionPermissions{
				"proj": {Agent: config.AgentPermissions{Autonomy: "gated"}},
			},
		},
		"proj--i002": {Agent: config.AgentPermissions{Autonomy: "full"}},
	}}
	p := New(cfg)

	// Session-override mother дублируется ребёнку → source=session.
	if mode, src := p.Autonomy("proj--i001", "proj--i001"); mode != AutonomyGated || src != "session" {
		t.Fatalf("host-child autonomy = (%q,%q), want (gated, session)", mode, src)
	}
	if d := p.AllowPin("proj--i001", "proj--i001", "danger", false); d.Allowed {
		t.Fatalf("host-child deny not inherited: %+v", d)
	}
	if d := p.AllowPin("proj--i001", "proj--i001", "net", true); !d.Allowed {
		t.Fatalf("host-child dangerous not inherited: %+v", d)
	}

	// Своя политика ребёнка приоритетна.
	if mode, src := p.Autonomy("proj--i002", "proj--i002"); mode != AutonomyFull || src != "project" {
		t.Fatalf("own child policy = (%q,%q), want (full, project)", mode, src)
	}

	// Не-child имя без политики — дефолт.
	if mode, _ := p.Autonomy("ghost", "ghost"); mode != AutonomyFull {
		t.Fatalf("ghost autonomy = %q", mode)
	}
}
