package automation

import (
	"strings"
	"testing"

	tconfig "github.com/MaximShalankin/godpack/internal/config"
)

func TestAutomationVisibleInProject(t *testing.T) {
	project := tconfig.Automation{Scope: tconfig.AutomationScopeProject, Project: "demo"}
	personal := tconfig.Automation{Scope: tconfig.AutomationScopePersonal}
	legacy := tconfig.Automation{} // пустой scope = fail-closed (не project)

	cases := []struct {
		name    string
		a       tconfig.Automation
		project string
		want    bool
	}{
		{"own project", project, "demo", true},
		{"foreign project", project, "other", false},
		{"no context", project, "", false},
		{"personal never", personal, "demo", false},
		{"legacy never", legacy, "demo", false},
	}
	for _, c := range cases {
		if got := VisibleInProject(c.a, c.project); got != c.want {
			t.Errorf("%s: VisibleInProject = %v, want %v", c.name, got, c.want)
		}
	}
	if got := ScopeLabel(project); !strings.Contains(got, "demo") {
		t.Errorf("ScopeLabel(project) = %q", got)
	}
	if got := ScopeLabel(personal); got != "личный" {
		t.Errorf("ScopeLabel(personal) = %q", got)
	}
}

func TestParseJSONScope(t *testing.T) {
	cfg := &tconfig.Config{}
	const action = `"action":{"type":"inject","session":"demo","prompt":"p"}`
	const trigger = `"trigger":{"type":"time","at":"09:00"}`

	cases := []struct {
		name      string
		body      string
		wantScope string
		wantProj  string
		wantErr   string
	}{
		{
			name:      "legacy JSON without scope infers project",
			body:      `{"name":"a",` + trigger + `,` + action + `}`,
			wantScope: tconfig.AutomationScopeProject,
			wantProj:  "demo",
		},
		{
			name:      "explicit personal",
			body:      `{"name":"a","scope":"personal",` + trigger + `,` + action + `}`,
			wantScope: tconfig.AutomationScopePersonal,
		},
		{
			name:      "project without project falls back to session",
			body:      `{"name":"a","scope":"project",` + trigger + `,` + action + `}`,
			wantScope: tconfig.AutomationScopeProject,
			wantProj:  "demo",
		},
		{
			name:    "personal with project rejected",
			body:    `{"name":"a","scope":"personal","project":"x",` + trigger + `,` + action + `}`,
			wantErr: "project должен быть пустым",
		},
		{
			name:    "unknown scope rejected",
			body:    `{"name":"a","scope":"global",` + trigger + `,` + action + `}`,
			wantErr: "неизвестный scope",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			valid, problems, fatal := ParseJSON(cfg, []byte(c.body))
			if fatal != nil {
				t.Fatal(fatal)
			}
			if c.wantErr != "" {
				if len(valid) != 0 || len(problems) == 0 || !strings.Contains(strings.Join(problems, "\n"), c.wantErr) {
					t.Fatalf("want problem %q, valid=%v problems=%v", c.wantErr, valid, problems)
				}
				return
			}
			if len(problems) > 0 || len(valid) != 1 {
				t.Fatalf("valid=%v problems=%v", valid, problems)
			}
			if valid[0].Scope != c.wantScope || valid[0].Project != c.wantProj {
				t.Fatalf("scope=%q project=%q, want %q/%q", valid[0].Scope, valid[0].Project, c.wantScope, c.wantProj)
			}
		})
	}
}
