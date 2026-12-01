# Diff и worktree

Тонкий слой поверх git для просмотра изменений и управления копиями.
**Ни `/diff`, ни `godpack worktree` не коммитят и не push'ат**; удаление
worktree не удаляет ветку.

## `/diff`

Действие godpack (Telegram, web, composer):

```
/diff                      # текущая сессия/экземпляр
/diff --stat               # только сводка
/diff --full               # полный diff
/diff other-session        # другая сессия реестра
/diff /path/to/worktree    # произвольный git-каталог
```

- Показывает ветку/HEAD, `git diff HEAD --stat`, сам diff и список
  неотслеживаемых файлов (они в `git diff` не входят).
- Бинарные файлы git печатает сводкой (`Binary files ... differ`) — это
  ожидаемо, содержимое не выводится.
- Telegram: длинный diff (> 3500 символов) уходит файлом `.patch`, в чат —
  начало с пометкой «усечено». Web: текст в панели результата (обычно до
  50 000 символов, с `--full` — до 200 000), кнопка **Diff** — в
  инспекторе сессии.
- Не-git каталог и отсутствие изменений — явные сообщения, не пустой diff.

## `godpack worktree`

```
godpack worktree list   [--project DIR] [--json]
godpack worktree create [--project DIR] [--branch B] [--base REF] [--json] <path>
godpack worktree open   [--project DIR] [--session NAME] [--harness H] <path|branch|name>
godpack worktree remove [--project DIR] [--force] [--json] <path|branch|name>
```

- `list` — `git worktree list --porcelain` в человекочитаемом виде или JSON.
- `create` — `git worktree add`; ветка по умолчанию `wt/<имя каталога>`,
  база — `HEAD`. Если ветка уже есть, worktree подключается к ней.
- `open` — поднимает tmux-сессию в worktree (по умолчанию `wt-<имя>`,
  harness `claudecode`); если сессия уже жива — подсказывает `tmux attach`.
  Конфликт имени с сессией, указывающей на другой путь, — ошибка.
- `remove` — `git worktree remove` (с `--force` — даже с изменениями);
  ветка остаётся. Главный worktree удалять нельзя.

Работа с экземплярами (`project--iNNN`) не меняется: их worktree
создаётся `/instance`, а `/diff project--iNNN` показывает изменения
ребёнка из родительского топика.
