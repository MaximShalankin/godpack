package permissions

// tools_test.go — политика инструментов: глобусы, приоритеты
// deny/allow/warn, наследование child→mother, дефолт allow-all.

import (
	"testing"

	"github.com/MaximShalankin/godpack/internal/config"
)

func toolPolicy(pp map[string]config.ProjectPermissions) *Policy {
	return New(config.PermissionsConfig{Projects: pp})
}

func TestToolGlobMatch(t *testing.T) {
	cases := []struct {
		glob, s string
		want    bool
	}{
		{"mcp__vault__*", "mcp__vault__delete_note", true},
		{"mcp__*__write*", "mcp__fs__write_file", true},
		{"*", "Bash", true},
		{"Bash", "Bash", true},
		{"Bash", "Read", false},
		{"mcp__vault__*", "mcp__other__x", false},
		{"*delete*", "mcp__vault__delete_note", true},
		{"*delete", "xdelete", true},
		{"*delete", "deletex", false},
		{"a*b*c", "aXXbYYc", true},
		{"a*b*c", "acb", false},
		{"", "Bash", false},
	}
	for _, tc := range cases {
		if got := toolGlobMatch(tc.glob, tc.s); got != tc.want {
			t.Errorf("toolGlobMatch(%q, %q) = %v, want %v", tc.glob, tc.s, got, tc.want)
		}
	}
}

func TestAllowToolDefaultAllow(t *testing.T) {
	p := New(config.PermissionsConfig{})
	d := p.AllowTool("proj", "proj", "mcp__vault__delete_note")
	if !d.Allowed || d.Matched {
		t.Fatalf("пустая политика: %+v", d)
	}
}

func TestAllowToolDenyProject(t *testing.T) {
	p := toolPolicy(map[string]config.ProjectPermissions{
		"proj": {Tools: config.ToolPermissions{Deny: []string{"mcp__vault__delete*"}}},
	})
	d := p.AllowTool("proj", "proj", "mcp__vault__delete_note")
	if d.Allowed || d.Source != "project" {
		t.Fatalf("deny проекта: %+v", d)
	}
	if d := p.AllowTool("proj", "proj", "mcp__vault__read_note"); !d.Allowed {
		t.Fatalf("не-deny инструмент: %+v", d)
	}
}

func TestAllowToolSessionBeatsProject(t *testing.T) {
	p := toolPolicy(map[string]config.ProjectPermissions{
		"proj": {
			Tools: config.ToolPermissions{Allow: []string{"mcp__vault__*"}},
			Sessions: map[string]config.SessionPermissions{
				"proj--i001": {Tools: config.ToolPermissions{Deny: []string{"mcp__vault__delete*"}}},
			},
		},
	})
	// сессионный deny сильнее проектного allow
	d := p.AllowTool("proj", "proj--i001", "mcp__vault__delete_note")
	if d.Allowed || d.Source != "session" {
		t.Fatalf("session deny: %+v", d)
	}
	// проектный allow-лист работает
	if d := p.AllowTool("proj", "proj", "Bash"); d.Allowed {
		t.Fatalf("вне allow-листа должен быть deny: %+v", d)
	}
}

func TestAllowToolChildInheritsMother(t *testing.T) {
	///P3: child `proj--iNNN` наследует политику mother.
	p := toolPolicy(map[string]config.ProjectPermissions{
		"proj": {Tools: config.ToolPermissions{Deny: []string{"mcp__fs__write*"}}},
	})
	d := p.AllowTool("proj--i022", "proj--i022", "mcp__fs__write_file")
	if d.Allowed || d.Source != "project" {
		t.Fatalf("наследование mother: %+v", d)
	}
}

func TestAllowToolWarn(t *testing.T) {
	p := toolPolicy(map[string]config.ProjectPermissions{
		"proj": {Tools: config.ToolPermissions{Warn: []string{"mcp__*__delete*"}}},
	})
	d := p.AllowTool("proj", "proj", "mcp__vault__delete_note")
	if !d.Allowed || !d.Warn {
		t.Fatalf("warn: %+v", d)
	}
	// deny сильнее warn
	p2 := toolPolicy(map[string]config.ProjectPermissions{
		"proj": {Tools: config.ToolPermissions{
			Deny: []string{"mcp__vault__*"}, Warn: []string{"mcp__*"},
		}},
	})
	if d := p2.AllowTool("proj", "proj", "mcp__vault__read"); d.Allowed || d.Warn {
		t.Fatalf("deny должен победить warn: %+v", d)
	}
}
