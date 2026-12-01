package main

import (
	"embed"
	"path/filepath"
	"strings"
)

// Шаблоны скелета проекта — данные, а не Go-константы:
// templates/ читается и ревьюится как markdown, диффы правок шаблона видны
// в истории как обычные файловые изменения. Меняется только с пересборкой
// бинарника — тот же деплой-канал, что и у остального кода.
//
//go:embed templates
var templatesFS embed.FS

// tmpl читает встроенный файл шаблона (путь относительно templates/).
func tmpl(path string) string {
	b, err := templatesFS.ReadFile("templates/" + path)
	if err != nil {
		// Файлы встроены на этапе компиляции: отсутствие = опечатка в пути.
		panic("template not embedded: " + path)
	}
	return string(b)
}

// tmplSections склеивает секции шаблона пустой строкой (и завершает файл
// переводом строки) — формат CLAUDE.md новых проектов с/046.
func tmplSections(paths ...string) string {
	parts := make([]string, 0, len(paths))
	for _, p := range paths {
		parts = append(parts, strings.TrimRight(tmpl(p), "\n"))
	}
	return strings.Join(parts, "\n\n") + "\n"
}

// tmplProject — шаблон с подстановкой имени проекта ({{PROJECT_NAME}}).
func tmplProject(path, workDir string) string {
	return strings.ReplaceAll(tmpl(path), "{{PROJECT_NAME}}", filepath.Base(workDir))
}

// agentsMdTemplate — шаблон AGENTS.md нового проекта (; с
// источник инструкций — AGENTS.md, CLAUDE.md сводится к
// указателю @AGENTS.md). Порядок секций: telegram-интеграция,
// отключённый AskUserQuestion, inbox-протокол, правило
// GODPACK.md, рецепты-прогоны (п3 — канон-секция),
// vault-контракт и журнал трения.
func agentsMdTemplate() string {
	return tmplSections(
		"agents-md/telegram.md",
		"agents-md/askuserquestion.md",
		"agents-md/inbox.md",
		"agents-md/instances.md",
		"agents-md/recipes.md",
		"agents-md/godpack.md",
		"agents-md/vault.md",
		"agents-md/papercuts.md",
	)
}

// claudeMdStub — однострочный CLAUDE.md-указатель: Claude
// Code при живом CLAUDE.md молча игнорирует AGENTS.md, поэтому Claude
// читает тот же текст через @-импорт, а остальные harness'ы — AGENTS.md
// напрямую.
const claudeMdStub = "@AGENTS.md\n"
