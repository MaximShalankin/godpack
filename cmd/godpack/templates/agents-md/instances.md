## Sub-harness: параллельный экземпляр

**Предусловие:** проект должен быть git-репозиторием с хотя бы одним
коммитом; `git init` godpack не делает. Абсолютные mother-пути в
`.claude/settings.json`, `.claude/settings.local.json` и `.mcp.json`
блокируют создание экземпляра: проверка читает файлы с диска, поэтому
`.gitignore` не помогает. Рецепт — обёртки в `~/bin` с
`${CLAUDE_PROJECT_DIR:-<mother>}` и только их пути в `.mcp.json`. Ignored
`.venv` в worktree не чекаутится — зависимости child ставит сам
(`uv sync --locked` / `python3 -m venv .venv && .venv/bin/pip install -r
requirements.txt`).

Если задаче нужен второй независимый экземпляр этого проекта (другая
дека/прогон/эксперимент), не копируй папку и не запускай второй Claude в
том же checkout. Попроси владельца или создай экземпляр через godpack:

```bash
godpack instance new --reason "..."            # open: весь harness доступен
godpack instance new --read video_maps/ --reason "..."  # вернуть тяжёлый путь
godpack instance new --full --reason "..."     # без light-sparse
godpack instance new --cross-session on --reason "..."  # разрешить SendMessage
godpack instance request --reason "..."        # outbox
godpack instance list                          # история i001, i002, …
godpack instance harvest i001 --import all     # отчёт/архив local-state + knowledge
godpack instance qa i001                       # тесты/QA в worktree
```

**Общение с parent.** Всё, что требует действия parent (merge-review,
следующее задание, деплой, вопрос), — файл в `inbox/` родителя с
`kind: request`, `status: actual`; `kind: receipt`/`info` — подтверждение/
информация, не запрос действия. В force-режиме parent просыпается на любой
новый файл, включая receipt/info; в queue — только на request. Формат —
skill interproj (proto: 1).

**Завершение (merge review).** По умолчанию `/instance merge` из topic
ребёнка **не** мержит автоматически: godpack отправляет parent-сессии
самодостаточный prompt с diff-контекстом (ветка, merge-base, коммиты,
`--stat`, состояние worktree). Родитель сам смотрит diff и решает, что
взять: всё (`git merge --no-ff inst/iNNN`), часть (cherry-pick/перенос
файлов) или ничего; затем закрывает ребёнка:
`godpack instance finish iNNN --cwd <parent>` (QA в parent + harvest +
archive + удаление). Автоматический whole-branch merge остаётся opt-in:
`/instance merge --auto` или `instance.merge_mode: "auto"` в конфиге.
`--resend` повторяет отправку review, если родитель не
получил задачу.

Автоматический путь через hook: запиши маркер

```text
.godpack/spawn.request.json
{"reason": "зачем нужен экземпляр", "ref": "HEAD"}
```

`zones` необязательны в open; `cross_session` (`off|inbound|on`, дефолт
`off`) управляет Claude Code cross-session messaging ребёнка. PostToolUse-хук поставит заявку в outbox;
listener создаст worktree `<project>--iNNN`, ветку `inst/iNNN`, topic и
сессию. Дети создаются только из mother-сессии (один уровень вложенности);
имя/id не переиспользуются.

**Режим open (дефолт):** ребёнок может править любой harness/content;
коллизии решает git merge/rebase + тесты/QA. Light-sparse исключает тяжёлое
(`video_maps/`, `deliverables/`, `node_modules/`, venv/кэши, крупные файлы);
`--read PATH` возвращает путь, `--full` отключает sparse. По умолчанию
cross-session messaging ребёнка выключена (`off`): parent и child не
обмениваются `SendMessage`; при необходимости включить — `--cross-session
on` или `instance.cross_session` в конфиге. Local-state
(`inbox/tickets/memory/telegram_out/PAPERCUTS.md`) изолирован: не
коммитится, не мержится; перед finish/delete сохраняется в
`harvest/<instance>/`. `vault/` — исключение: project knowledge
(schema, заметки) материализуется из base-коммита, `STATE.md` —
экземплярный (имя инстанса + реальная дата), generated `.index/`/`.kg/`
не копируются. Knowledge импортируется выборочно и только
new/modified: унаследованные копии parent не дублируются.
Merge-review prompt показывает список new/modified; импорт — до finish:
`godpack instance finish iNNN --import vault,tickets` (или `all`).

**Режим guarded (opt-in, `instance.mode=guarded`):** v1-контракт — write-зона
эксклюзивна и задаётся префиксом; писать можно только в неё; claim в
`refs/godpack/claims`, пересечение зон и коммиты вне зоны блокируются.
