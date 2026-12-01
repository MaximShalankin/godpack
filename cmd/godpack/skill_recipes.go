package main

// skill_recipes.go — текст скилла godpack-recipes (порция 3):
// user-level скилл, делающий рецепты/прогоны godpack обнаружимыми из
// любой сессии любого проекта (в отличие от AGENTS.md-секции — виден и
// сессиям в легаси-проектах без пересоздания инструкций). Формат —
// ДИРЕКТОРИЯ с SKILL.md + frontmatter, как interproj (урок 2026-09-22:
// голый .md в списке скиллов не появляется).

import "github.com/MaximShalankin/godpack/internal/canon"

// godpackRecipesSkillMD — тело SKILL.md (данные). Несёт версию среза
// канона (порция 2) — сессия видит, свежий ли снимок.
const godpackRecipesSkillMD = `---
name: godpack-recipes
description: Сценарии-прогоны godpack в текущем проекте — recipes/*.json (стадии, гейты, human-гейты ✅/❌ в Telegram), команды godpack run start/stage/problem/finish, эталонный рецепт гигиены проекта bookworm (рецепто-пак). Используй для настройки периодических прогонов, гигиены проекта, сценария с подтверждением владельца.
---

# Рецепты godpack (сценарии-прогоны)

` + canon.VersionLine + `

Рецепт — декларативный протокол одного агентного прогона: стадии,
артефакты, гейты. Лежит в ` + "`recipes/<имя>.json`" + ` проекта (в git);
данные прогона — в ` + "`~/.godpack-runs/<рецепт>/<run-id>/`" + `.

## Команды (работают из каталога проекта)

- ` + "`godpack run start <рецепт> [--project DIR]`" + ` — запуск/регистрация
- ` + "`godpack run stage <run|@last> start|done|skip <имя> [--note T]`" + ` — маркеры стадий
- ` + "`godpack run problem <run> --text \"…\" --severity info|warn|error`" + ` — находка
- ` + "`godpack run artifact <run> --path <файл> --stage <имя>`" + ` — артефакт
- ` + "`godpack run finish <run>`" + ` (` + "`--status failed`" + ` при провале)
- ` + "`godpack run resume <run|@last>`" + ` — продолжить с текущей стадии
- ` + "`godpack run list`" + ` — доступные рецепты (project/global);
- ` + "`godpack run list --runs`" + ` — прогоны проекта

Прогон виден в web UI («Автоматизация и сценарии») и в топике сессии
прогона; human-гейт присылает дайджест и кнопки ✅/❌ по пунктам. Pending
гейт паркует прогон (кнопки ⏰ 1ч/4ч/завтра); по сроку watchdog делает
auto-unpark, а после ответа владельца прогон продолжается без повторного
analyze.

## Владелец прогона 

Прогон выполняет **одна сессия-воркер** (run.session); run start
печатает передачу роли. Если прогон запущен из другой сессии — не
разбирай его артефакты и не правь код по его находкам до finish:
две сессии в одном checkout работают гонкой. Мутации прогона
(stage/problem/artifact/finish/gate/ask/resume) принимаются только от
владельца (GODPACK_SESSION или pane воркера); чужая сессия получает
отказ, ручное вмешательство — --force. run status показывает строку
owner.

## Bookworm — эталонный архетип рецепта

Гигиена проекта: ищет противоречия между тикетами/доками/кодом; ledger с
sha256-дедупом находок; повышение в tickets/ — только human-гейтом
(решение владельца). В ядро godpack не входит — это рецепто-пак:
устанавливается ` + "`godpack run install <git-url>`" + ` или пишется свой
` + "`recipes/<имя>.json`" + ` по формату ` + "`docs/recipes.md`" + `.
Свои живые инстансы смотри в реестре (` + "`~/.godpack.json`" + ` → ` + "`sessions`" + `)
и в ` + "`godpack run list --runs`" + `.
`
