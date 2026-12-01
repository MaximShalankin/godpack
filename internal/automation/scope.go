package automation

// scope.go — видимость автоматик по области.
//
// Scope отвечает только на вопрос «где /schedule показывает автоматику
// и разрешает ей управлять». Куда она пишет — это Action.Session и
// Action.Workdir, отдельная сущность.

import tconfig "github.com/MaximShalankin/godpack/internal/config"

// VisibleInProject reports whether the automation belongs to the given
// project/session topic. Personal automations are never visible there.
func VisibleInProject(a tconfig.Automation, project string) bool {
	return project != "" &&
		a.Scope == tconfig.AutomationScopeProject &&
		a.Project == project
}

// ScopeLabel renders the human-facing scope for cards and logs.
func ScopeLabel(a tconfig.Automation) string {
	if a.Scope == tconfig.AutomationScopeProject {
		if a.Project != "" {
			return "проект " + a.Project
		}
		return "проект"
	}
	return "личный"
}
