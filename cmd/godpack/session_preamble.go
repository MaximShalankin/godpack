package main

// session_preamble.go — шим канона (порции 1–2; с
// порции 2–3 источник — internal/canon, импортируемый и main'ом, и
// SessionStart-хуком без копипасты). Канон — короткий блок «что даёт
// godpack этому проекту», преппендящийся к первому промпту сессий,
// которые спавнит сам godpack. Приём — как ProtocolPrompt у рецептов:
// окружение едет в промпте, канал работает для любого harness
// (claudecode/opencode/generic — промпт контролируем мы, не агент-CLI)
// и не зависит от instruction-файлов проекта (AGENTS.md — слой
// публикации, порция 3 /). Ограничение честно:
// preamble живёт до первой компакции; персистентное знание —
// instruction-файлы и SessionStart-инъекция (порция 3).

import "github.com/MaximShalankin/godpack/internal/canon"

const (
	sessionPreambleHeader      = canon.Header
	sessionPreambleBlock       = canon.Block
	sessionPreambleVersionLine = canon.VersionLine
)

// withSessionPreamble преппендит канон к стартовому промпту спавна
// (делегирует canon.WithPreamble).
func withSessionPreamble(prompt string) string {
	return canon.WithPreamble(prompt)
}
