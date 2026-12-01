# Слои памяти godpack (memory layers)

Документ E1: какая память есть у агента под godpack, что
общее между harness'ами, что instance-local, и как система деградирует
без внешних зависимостей.

## Карта слоёв

| Слой | Где живёт | Scope | Что даёт |
|---|---|---|---|
| **Vault-заметки** | `<project>/vault/` | проект (+ наследуется child'ами через harvest) | Долговременная курируемая память проекта: решения, гайды, STATE.md. Схема — `vault/00_System/vault_schema.json` |
| **Тикеты** | `<project>/tickets/` | проект | Работа и её статусы (канбан в web UI); контракт заголовка — спека vault-core |
| **Event log** | `~/.godpack-logs/events/<sid>.jsonl` | сессия | Append-only журнал событий сессии (tool/assistant/вопросы/статусы); читают фида, web UI, пины, backfill |
| **Транскрипты harness'а** | `~/.claude/projects/...` (claudecode), сервер (opencode) | сессия | Полная история ходов; из них — метрики токенов, `/last`, backfill в event log |
| **Интерпретатор** | очередь + лог listener'а | сессия | Короткие 💭-заметки «что агент делает» поверх hook-событий; drop-policy при недоступности LLM |
| **Inbox (h2h)** | `<project>/inbox/` | проект ↔ проект | Входящие сообщения других проектов/harness'ов с квитанциями; после прочтения — архив |
| **PAPERCUTS.md / GODPACK.md** | корень проекта | проект (+ реестр) | Мелкое трение → backlog; краткая карточка проекта для других сессий |

## Что общее между harness'ами

Граница `internal/harness` делает слои **harness-нейтральными**:

- **Event log, пины, фида, web UI** работают для любого harness'а —
  события пишет адаптер (claudecode — хуками, opencode — SSE, generic —
  не пишет вовсе, деградация к `/screen`).
- **Vault/тикеты/inbox** — файловые контракты проекта, harness их читает
  через свои инструкции (AGENTS.md-скелет создаётся scaffold'ом).
- **Транскрипты и метрики** — harness-специфичны: парсер Claude-
  транскрипта знает формат claudecode; для opencode — свои события;
  generic — без метрик (честный beta).

## Что instance-local

У subharness-экземпляра (worktree `<project>--iNNN`) изолированы:
`inbox/`, `tickets/`, `memory/`, `telegram_out/`, `vault/`,
`PAPERCUTS.md` (local-state, не чекаутится из parent). Знание, которое
ребёнок произвёл, возвращается родителю **knowledge-harvest'ом** при
merge/finish — разбор и импорт ценного в parent-vault. Код и доки —
общие через git merge.

## Интеграция с vault-agents (RAG/MCP/KG)

Внешний проект [`MaximShalankin/vault-agents`](https://github.com/MaximShalankin/vault-agents)
(пакет `vault-core`) — **опциональная** надстройка:

- **Контракты** tickets/inbox (спека, `vault-core spec|check`) — единый
  источник правил для хук-гейтов godpack.
- **RAG/KG:** если установлен `~/bin/vault-core`, scaffold досоздаёт
  rag-конфиг и `.mcp.json`; PostToolUse-хук после записи в `vault/`
  запускает детачем `vault-core reindex --changed` — заметка сразу
  находима (и через MCP, и без него).

**Деградация без vault-core:** всё базовое работает — валидация
тикетов/inbox'а идёт по встроенным правилам, гейт молчит (контракт
«недоступный валидатор не блокирует»), поиск по vault — обычный
grep/чтение. Потеря — только семантический поиск и MCP.

## Чего нет (roadmap)

- Единой векторной памяти между harness'ами (сейчас — файловые слои +
  опциональный RAG в vault-agents).
- Cross-project памяти «из коробки» — обмен идёт через inbox (явно) и
  harvest (по merge), не через общее хранилище.

## Связанные документы

- `docs/architecture.md` — ядро, event log, harness-граница.
- `docs/h2h-inbox.md` — протокол входящих сообщений (E3).
- `docs/usage.md` — метрики токенов из транскриптов.
- `vault/00_System/vault_schema.json` — схема заметок (в проекте).
