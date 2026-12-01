# Автоматизации

Автоматизация — триггер (`time` или `event`) + действие. Конфиг живёт в
`~/.godpack.json` → `automations`; состояние — в
`~/.godpack-automation-state.json`.

## Триггеры

| `trigger.type` | Что |
|---|---|
| `time` | `at` + опционально `days` (расписание) |
| `event` | входной пин, сейчас `in.instance.event` (`event`/`kinds`) |

```json
{
  "name": "on-child-fail",
  "enabled": true,
  "scope": "personal",
  "trigger": {"type": "event", "kinds": ["failed"]},
  "action": {"type": "inject", "session": "parent", "prompt": "Разбери падение child"}
}
```

`kinds` — `created|failed|finished|merged` (пусто = все). Event-триггер
не может иметь `action.type=instance` (защита от петли); `in.instance.event`
эмитится при создании, ошибке, finish и merge child.

## Действия

| `action.type` | Что делает |
|---|---|
| `spawn` | Создаёт/пересоздаёт tmux-сессию и отправляет prompt |
| `inject` | Отправляет prompt в живую сессию; `if_missing=spawn|skip` |
| `headless` | Одноразовый `claude -p`, результат в топик |
| `instance` | Создаёт child-worktree, выполняет prompt и применяет finish-политику (slice 2+3) |
| `recipe` | Запускает сценарный прогон (`recipe`, опц. `session`/`workdir`) — см. docs/recipes.md |

## `instance` (контракт)

> Runtime slice 2/3 реализован: создание child и finish по `turn_end`
> через пины/провода. Часть полей (`topic/stream/reuse/max_tokens/
> keep_on_failure`) пока декларативна — см. «Runtime» ниже.

```json
{
  "name": "weekly-report",
  "enabled": true,
  "scope": "project",
  "project": "my-project",
  "trigger": {"type": "time", "days": ["mon"], "at": "10:00"},
  "action": {
    "type": "instance",
    "session": "my-project",
    "prompt": "Собери недельный отчёт",
    "merge": "discard",
    "import": ["vault", "tickets"],
    "topic": "none",
    "stream": "off",
    "notify": "none",
    "permissions": "gated",
    "max_tokens": 200000,
    "keep_on_failure": true,
    "retention_days": 7,
    "reuse": "new",
    "if_running": "skip"
  }
}
```

### Поля

| Поле | Дефолт | Смысл |
|---|---|---|
| `session` | — | родительская сессия (обязательно) |
| `ref` | `HEAD` | git ref/base для child |
| `merge` | `review` | `review` / `auto` / `discard` |
| `import` | `[]` | `vault`, `tickets` или `all` |
| `topic` | `none` | `none` / `child` / `on-failure` (пишет в parent) |
| `stream` | `off` | `off` / `summary` / `live` |
| `notify` | `none` | `none` / `parent` / `child` / `both` |
| `permissions` | `gated` | `gated` / `inherit` / `full` |
| `max_tokens` | — | обязательный cost guard; `0` — явно без лимита |
| `keep_on_failure` | `true` | сохранить worktree/trace при ошибке |
| `retention_days` | `7` | сколько дней хранить worktree упавшего child |
| `reuse` | `new` | `new` / `same-task` / `reset` / `kill` |
| `max_age_hours` | `24` | срок жизни child для reuse; `0` — без лимита |
| `max_reuse_runs` | `5` | сколько раз переиспользовать; `0` — без лимита |
| `reset_force` | `false` | разрешить reset при коммитах/грязном worktree |
| `if_running` | `skip` | `skip` / `queue` |

### Runtime (slices 2–3)

1. Тик автоматизации вызывает тот же `request → claim → create`, что
   `/instance`; prompt становится bootstrap-задачей child, `ref` —
   `action.ref` (default `HEAD`).
2. Child получает tmux-окно и topic (slice 2 всегда создаёт child-topic:
   сессия с `TopicID=0` уводила бы hook-уведомления в general-тред).
3. `in.agent.event` `turn_end` от хука/opencode проходит через
   встроенный провод `child-turn-end-finish` →
   `out.instance.finish[instances]`.
4. Провайдер находит automation-child в registry и применяет политику:
   - `merge=review` (дефолт) — parent получает review-prompt, child
     остаётся до решения родителя (`finish_state=review_requested`);
   - `merge=auto` — async merge/QA/harvest/finish (`finish_state=merging`);
   - `merge=discard` — finish без merge, с `import` и cleanup
     (`finish_state=finished`).
   Ручные `/instance` (без `Automation`) провод игнорирует.

Ошибочный child определяется проводами `child-transcript-error-finish` /
`child-agent-error-finish` → `out.instance.finish {failed:true}`:
провайдер пишет `~/.godpack-logs/instances/<child>/trace.json`, ставит
`finish_state=failed` и шлёт короткую карточку в parent; при
`keep_on_failure=false` worktree удаляется.

`max_tokens` проверяется usage-воркером после каждого дозаписанного
батча: при превышении child останавливается, пишется trace,
`finish_state=failed`, parent получает карточку. Worktree сохраняется для
разбора; retention/GC — slice 6.

`if_running=skip` (дефолт) уже работает: если active-child этой
автоматизации занят, второй не создаётся. `if_running=queue` пока
логируется как skip.

`reuse` работает так:
- `new` (дефолт) — finish после каждого запуска;
- `same-task` — child остаётся idle между запусками (`turn_end` не
  завершает его), следующий запуск отправляет prompt в тот же worktree;
  нужны task-hash, clean/`HEAD==last_head`;
- `reset` — то же, но worktree сбрасывается на `base` (при расхождении
  нужен `reset_force`; backup-ref `refs/godpack/reuse-backup/...`);
- `kill` — старый child удаляется, создаётся новый.
Финальный finish для same-task/reset — при `max_age_hours`/
`max_reuse_runs`, смене task-hash или грязном worktree.

Retention/GC: упавший child с `finish_state=failed` живёт
`retention_days` (nil=7, 0=сразу), затем GC удаляет worktree/tmux/
session/claim; trace `~/.godpack-logs/instances/<child>/` — 90 дней.

Пока не реализовано в runtime: `topic=none|on-failure` и `stream`
(логируются, slice 6), token roll-up child→parent (slice 6d). `notify`
уже поддерживает `parent|child|both` для summary создания.

### Правила

- `workdir` для `instance` не используется: child создаётся из
  `session.path`.
- `same-task` требует совпадения task-hash (`automation + prompt + ref +
  backend`), `HEAD == last_head`, idle/clean и лимитов.
- `reset` без `reset_force` отказывается терять коммиты/грязный
  worktree; с force создаётся backup-ref.
- Сейчас — один child на запуск, без fan-out.
- `on-failure` пишет короткую карточку в parent-топик со ссылкой на
  child и trace; полный trace — в файл.
- Validation: `max_tokens` обязателен для `instance`; enum-поля
  проверяются при загрузке конфига.

## Схема для агентов и UI

`GET /api/automations/schema` (owner-токен) отдаёт
`schema_version`, поля, типы, enum, дефолты, `required_for` и
`applies_to`. Схема генерируется из Go-типов; человеческие описания —
из metadata. Advanced JSON в web UI остаётся доступным.

## Web UI: пресеты и schema-driven форма (slice 7)

В панели «Расписания» (Настройки → «Открыть панель расписаний») форма
добавления строится из `GET /api/automations/schema`:

- поля показываются по `applies_to` для выбранного `action.type`;
- `enum` → select, `item_enum` → чекбоксы, `boolean` → да/нет,
  `integer` → число; `default` — в подсказке/пустом пункте, `required`
  и `required_for` — звёздочкой и клиентской проверкой;
- пресеты над формой заполняют `action` дефолтами сценария:

| Пресет | `action` |
|---|---|
| Родительский дайджест | `inject`, `if_missing=spawn` — prompt в живую сессию проекта |
| Child + review | `instance`, `merge=review`, `topic=none`, `stream=off`, `notify=none`, `max_tokens=200000`, `reuse=new` |
| Child + discard | `instance`, `merge=discard`, `import=[vault,tickets]`, `max_tokens=200000` |
| Headless silent | `instance`, `merge=discard`, `topic=none`, `stream=off`, `notify=parent`, `max_tokens=200000` — без child-топика и стрима, короткий итог в parent |

- advanced JSON всегда доступен: textarea показывает тот же черновик,
  правки JSON применяются к форме (debounce 350 мс), правки формы
  обновляют JSON. Неизвестные поля сохраняются в редакторе и показываются
  предупреждением.
- клиентская валидация повторяет required/enum/типы схемы; серверная
  валидация (`ParseJSON`) остаётся обязательной.
- JSON с триггером не-`time` (например, event) не ломает форму: время
  блокируется, триггер сохраняется как есть при синхронизации действия;
  вернуться к `time` — кнопкой «Вернуться к time».
- **Ограничение backend:** `ParseJSON` отклоняет неизвестные поля
  (`DisallowUnknownFields`), поэтому «будущее» поле из advanced JSON
  нельзя сохранить до расширения схемы/парсера. UI сохраняет такие поля
  в редакторе и предупреждает; расширение — отдельное согласование с
  parent (slice 7).
