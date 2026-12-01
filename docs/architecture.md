# Архитектура godpack

godpack — локальный демон, который связывает coding-agent CLI (Claude
Code, OpenCode, generic TUI) с Telegram-топиками, web UI и
автоматизациями. Ядро не знает «зачем» подключён агент; оно
гарантирует транспорт, состояние и контракты.

```
Telegram ─┐
Web UI ───┼─→ listener (godpack listen) ─→ tmux / harness adapters
CLI ──────┘        │                          │
                   │                          ├─ hooks/SSE → event log
                   ├─ config store            │
                   ├─ action registry         └─ transcripts → metrics
                   ├─ automation engine
                   ├─ instances / inbox / vault contracts
                   └─ pins + wires + addons
```

## 1. Ядро

- **listener** (`godpack listen`) — единственный долгоживущий процесс.
  Держит flock, Telegram polling, web UI, event log, status feed,
  автоматизации, inbox-watcher, outbox и инстансы.
- **config store** — единственный писатель `~/.godpack.json`
  (load → mutate → atomic save под локом). Lookup-функции только
  читают; нормализация — один раз при загрузке.
- **action registry** — общий реестр slash-команд (`/pwd`, `/schedule`,
  `/tokens`, …). Telegram, web и пины вызывают один и тот же обработчик.
- **event log** — append-only JSONL на сессию (`~/.godpack-logs/events/`).
  Источники: хуки Claude, SSE OpenCode, автоматизации, система. Тип
  `telegram_sent` — аудит исходящих в Telegram: `meta.message_id` +
  `chat_id`/`thread_id`/`chars`; дублируется строкой
  `[telegram] delivered …` в основном логе (`~/.godpack.log`), так что
  «дошло ли сообщение» проверяется по постоянным логам.
- **status feed** — снимок состояния (`~/.godpack-status.json`) для
  web UI, консоли и аддонов; writer — listener.
- **web UI** — локальный `127.0.0.1`, токен, SSE. Не внешний сервис.
- **pins** — универсальная шина входов/выходов (`in.*`/`out.*`) и
  wires; контракт stdlib-only.
- **automation engine** — расписания и действия (`spawn`, `inject`,
  `headless`, `instance`).
- **instances** — sub-harness worktree, ветки, claims, merge review,
  knowledge import.
- **inbox/vault contracts** — межпроектные сообщения и заметки;
  проверяются внешним `vault-core`/`vault-agents`, ядро остаётся fail-open.

## 2. Граница harness

`internal/harness` — шов «ядро ↔ агент-CLI»:

- `Harness`: `Name`, `Detect`, `Health`, `TranscriptDir`.
- `Session`: `Start`, `Send`, `Stop`, `Interrupt`, `TranscriptSource`,
  `ContextInfo`.

First-class: **Claude Code** (хуки, транскрипты, permissions) и
**OpenCode** (server/SSE). **Generic** — конфиг-профиль `bin/args/
ready_regex`, T0/T1 без хуков и метрик. Ядро не содержит
`.claude`-путей вне `internal/harness` (кроме user-facing текстов).

## 3. Потоки

### Ввод

```
Telegram/web/CLI → action registry → deliverUserText → tmux/opencode
                                     ↘ event log / prompt-mirror
```

### Вывод агента

```
Claude hooks ─┐
OpenCode SSE ─┼→ event log → status feed → web UI / Telegram / pins
system events ┘
```

### Автоматизация

```
tick → due-check → busy/peak/late → действие → session / instance
                                  ↘ state + event log + notify
```

### Sub-harness

```
parent → instance request/claim → worktree inst/iNNN + tmux
       → работа → merge review | auto | discard
       → knowledge import → finish/delete
```

## 4. Инварианты

- **Один path = одна сессия.** Два имени на один каталог делают
  hook-резолв недетерминированным.
- **Конфиг не переписывается lookup'ами.** Мутации — только через
  store/withConfigUpdate.
- **Event log append-only**, seq на сессию; потребители не переписывают.
- **Пины stdlib-only**; ядро не зависит от внешних SDK.
- **Web UI только localhost**, токен на старте.
- **Нет телеметрии**; внешние сервисы не используются.
- **Child не создаёт child** (одна ступень sub-harness).

## 5. Точки расширения

| Точка | Что добавить |
|---|---|
| Harness | реализация `internal/harness/<name>` по playbook `docs/harness.md` |
| Pins/wires | новый `in.*`/`out.*` + провайдер; каталог `docs/pins.md` |
| Аддоны | манифест v2 + панель/ручки; `docs/addons.md` |
| Автоматизации | новый action/trigger в `internal/automation` |
| Контракты | `vault-core`/`vault-agents` `spec|check` для tickets/inbox |
| Новый домен ядра | контракт в `internal/<domain>` (типы, валидация, тесты) + тонкая склейка в `cmd/godpack`; строка в карте `scripts/lint_imports.sh` (гейт fail-closed) |
| CLI-подкоманда | запись в `cmd/godpack/cmd_table.go` + обработчик в `cmd_<area>.go` |

Граница `cmd/godpack` ↔ `internal/*` **заморожена** (закрыт;
подтверждено bookworm-root 2026-11-25): `package main` — оркестратор и
сохраняет остаточную доменную логику; массовая распилка не планируется.
Шимы `*_shim.go` — стабильный шов; удаление шима — только отдельным
тикетом с доказательством «0 ссылок вне шима».

## 6. Ограничения 0.1

- Generic-harness — T0/T1: нет хуков, метрик и автоответов; `/screen`.
- Windows native — backlog; macOS stable, Linux beta, WSL2 supported.
- Публичный репозиторий и тег — только по решению владельца.
