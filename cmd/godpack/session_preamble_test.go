package main

// session_preamble_test.go порции 1–2: канон-блок и
// преппенд к стартовым промптам.

import (
	"strings"
	"testing"
)

func TestWithSessionPreambleEmpty(t *testing.T) {
	for _, in := range []string{"", "   ", "\n\t"} {
		if got := withSessionPreamble(in); got != "" {
			t.Fatalf("withSessionPreamble(%q) = %q, хочу пусто (нечего отправлять)", in, got)
		}
	}
}

func TestWithSessionPreamblePrepends(t *testing.T) {
	got := withSessionPreamble("Задача: собрать отчёт")
	if !strings.HasPrefix(got, "=== godpack: окружение проекта ===") {
		t.Fatalf("канон не в начале: %q", got[:min(80, len(got))])
	}
	if !strings.HasSuffix(got, "Задача: собрать отчёт") {
		t.Fatalf("исходный промпт не сохранён в конце: %q", got)
	}
	// Канон обязан называть все шесть опор проекта (билет: «что это,
	// где лежит, какая команда»).
	for _, marker := range []string{
		"telegram_out/", "inbox/", "vault/", "tickets/",
		"GODPACK.md", "godpack --help",
	} {
		if !strings.Contains(got, marker) {
			t.Errorf("канон не упоминает %q", marker)
		}
	}
}

func TestSessionPreambleOncePerComposition(t *testing.T) {
	// Двойного преппенда быть не должно: повторный вызов над уже
	// собранным промптом остаётся валидным каноном один раз — проверяем
	// счётчиком заголовка.
	got := withSessionPreamble(withSessionPreamble("задача"))
	if n := strings.Count(got, "=== godpack: окружение проекта ==="); n != 1 {
		t.Fatalf("заголовок канона встречается %d раз, хочу 1", n)
	}
}

func TestAgentsMdTemplateContainsRecipesSection(t *testing.T) {
	// порция 3: канон-секция рецептов в AGENTS.md-шаблоне —
	// новые проекты узнают о рецептах/bookworm с первого дня.
	tmpl := agentsMdTemplate()
	for _, marker := range []string{
		"## Сценарии-прогоны (рецепты)",
		"recipes/<имя>.json",
		"godpack run start",
		"bookworm",
	} {
		if !strings.Contains(tmpl, marker) {
			t.Errorf("AGENTS.md-шаблон не содержит %q", marker)
		}
	}
}

// порция 2: канон и скилл несут дату среза — сессия видит,
// свежий ли снимок возможностей.
func TestCanonVersionLineEverywhere(t *testing.T) {
	if !strings.Contains(sessionPreambleBlock, sessionPreambleVersionLine) {
		t.Errorf("канон не несёт строку версии %q", sessionPreambleVersionLine)
	}
	if !strings.Contains(godpackRecipesSkillMD, sessionPreambleVersionLine) {
		t.Errorf("скилл godpack-recipes не несёт строку версии %q", sessionPreambleVersionLine)
	}
}

func TestInstanceBootstrapPromptContainsCanon(t *testing.T) {
	ctx := &ActionContext{Session: "mother"}
	prompt := withSessionPreamble(instanceBootstrapPrompt(ctx, "tgtmux--i999",
		"/tmp/wt", "tgtmux", "inst/i999", "main", "abc1234", "собрать отчёт", "claudecode"))
	for _, marker := range []string{
		"=== godpack: окружение проекта ===",
		"Ты — sub-harness", "vault/",
	} {
		if !strings.Contains(prompt, marker) {
			t.Errorf("bootstrap-промпт не содержит %q", marker)
		}
	}
}
