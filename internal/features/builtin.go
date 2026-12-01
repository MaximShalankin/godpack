package features

// builtin.go — встроенные фичи (v2, пилот).
//
// Первыми переведены две возможности, которые агент обязан знать, но
// раньше не знал: instances (инцидент chess_sim: агент вместо
// `godpack instance new` запустил субагента и `claude -p` в том же
// checkout) и recipes (строки перенесены из безусловного канона).

func init() {
	Register(Feature{
		ID:      "instances",
		Title:   "Sub-harness: параллельный экземпляр",
		Scope:   ScopeProject,
		Default: true,
		Aliases: []string{
			`(?i)^##\s+Sub-harness`,
			`(?i)^##\s+Инстансы`,
			`(?i)^##\s+Экземпляр`,
		},
		Lines: []string{
			"- instances: второй экземпляр проекта (изолированный worktree + branch + topic) — " +
				"`godpack instance new --reason \"…\"`; НЕ запускай второй Claude/субагента в том же checkout. " +
				"Заявка без спавна — `godpack instance request`; общение с родителем — inbox/ (interproj).",
		},
	})
	Register(Feature{
		ID:      "recipes",
		Title:   "Сценарии-прогоны (рецепты)",
		Scope:   ScopeProject,
		Default: true,
		Aliases: []string{
			`(?i)^##\s+Сценарии-прогоны`,
			`(?i)^##\s+Рецепты`,
		},
		Lines: []string{
			"- recipes: сценарные прогоны — `godpack run start <имя>` (стадии + гейты), " +
				"готовый рецепт гигиены проекта — bookworm; `godpack run list`.",
		},
	})
}
