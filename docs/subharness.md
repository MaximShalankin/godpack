# Harness mutations — subharness-цикл (E4)

Subharness — дочерний экземпляр harness'а, созданный godpack: изолированный
worktree `<project>--iNNN`, ветка `inst/iNNN`, свой Telegram-топик и своя
сессия агента. Parent и child работают параллельно в одном
репозитории, не мешая друг другу; слияние — всегда через parent.

Полный контракт — `docs/instance-contract.md`. Здесь — практический
гид по циклу.

## Цикл

### 1. Создание

```bash
godpack instance new --reason "модуль оплат: форма + тесты" \
  --backend glm --wait          # синхронно, с ожиданием результата
# или асинхронно (listener создаст в фоне):
godpack instance request --reason "…" --json
```

- Child получает worktree, ветку, топик и стартовый промпт с контрактом
  (зоны, QA, отчётность).
- Зоны (`--zone/--read`) — для режима `guarded`; в дефолтном `open`
  full-write, claims advisory.
- Заявка `request` без спавна — когда создавать решает listener/parent
  (например, из автоматизации `action.type=instance`).

### 2. Работа ребёнка

Child — обычная сессия godpack в своём worktree: правит код, гоняет
тесты, пишет в свой local-state (`inbox/`, `tickets/`, `vault/` — не
пересекается с parent). Статус — `godpack instance list`, claims —
`godpack instance claims`. Вопросы parent'у — inbox-протокол (interproj).

### 3. Merge review (родителем)

```
/instance merge            # из топика ребёнка: отправить parent задачу на review diff
/instance merge --auto     # автоматический merge+QA+удаление
```

Parent смотрит **дифф ребёнка сам** (отчёту ребёнка без диффа не верим),
гоняет `godpack instance qa <id>` в worktree, мержит только parent
(в parent-репо установлен pre-merge-commit guard: случайный merge
`inst/*` напрямую блокируется — см. `godpack instance guard`).
Найденный дефект — `bugs/bug-NNN.md`, ребёнку — доработка.

### 4. Knowledge import

```bash
godpack instance harvest <id> --import vault,tickets
```

Разбор knowledge-харвеста ребёнка: ценное импортируется в parent-vault
(финальный шаг цикла merge/finish), local-state архивируется в
`harvest/<instance>/`.

### 5. Finish

```bash
godpack instance finish <id> --import vault,tickets
```

Parent QA → archive tag → остановка tmux → удаление worktree. После
приёмки scratch убран, в реестре/фиде следов нет.

## Режимы

| | `open` (default) | `guarded` |
|---|---|---|
| Записи | full-write весь harness/content | только `--zone` |
| Коллизии | git + QA/merge review | gate блокирует до коммита |
| Когда | обычная разработка | строгая изоляция зон |

`instance.cross_session` (`off|inbound|on`) — политика cross-session
сообщений ребёнка (см. `docs/permissions.md`, E7).

## Демо-сценарий (из docs/demo.md)

1. `godpack instance new --reason "demo: seeded bug в examples/demo-project"`.
2. Ребёнок чинит seeded bug, parent в это время ведёт другую задачу.
3. `merge` по диффу → `harvest --import vault` → `finish`.
4. В чате — карточки стадий; в parent-vault — заметка ребёнка.

## Известные ограничения (v0.1)

- Retention/GC экземпляров, topic close, shared venv — post-0.1.
- Light-sparse исключает heavy-пути (`video_maps/`, `node_modules/`,
  venv, файлы > `instance.heavy_max_mb`, default 10 MB) — `--full` или
  `--read PATH` при необходимости.
