# H2H inbox — harness-to-harness протокол (E3)

Проекты реестра godpack обмениваются сообщениями через папку `inbox/`
в корне друг друга — без API, сокетов и общих баз: «положить файл»
умеет любой harness и любой скрипт.

Контракт (формат файла, статусы, квитанции) принадлежит внешнему проекту
`vault-agents` (пакет vault-core); godpack даёт **hook-гарантию записи**
(нарушение контракта блокируется с причиной) и **доставку** (watcher
listener'а).

## Жизненный цикл сообщения

1. **Отправитель** пишет файл
   `YYYY-MM-DD_from-<slug-отправителя>_<slug-темы>.md` в `inbox/` (после «from» — дефис)
   получателя (путь — из реестра `~/.godpack.json → sessions`).
   Фронтматтер: `proto, kind (request|info|receipt), from, to, date,
   status (actual), due/origin/parent/refs/reply — опционально`.
2. **Доставка:** inbox-watcher listener'а видит файл и доставляет
   уведомление агенту проекта (политика watcher'а —: режимы
   force/queue/lazy, busy-маркер, summary).
3. **Ассимиляция получателем:** прочитать → менять `status` Edit'ом
   фронтматтера:
   - request: `actual → accepted → in_progress → resolved | rejected`
     (cancelled — только отправитель);
   - info: `actual → stale`.
4. **Квитанция:** закрыв request, получатель кладёт `kind=receipt`
   (слаг с префиксом `re-`) в inbox отправителя с `reply:` — где лежит
   результат.
5. **Архив:** оба файла — в `inbox/archive/` (имя сохранить, ничего не
   удалять).

## Гарантии

- **Хук-гейт** (`internal/harness/claudecode/hooks/inbox_gate.go`)
  проверяет запись в `inbox/`: имя файла, обязательный фронтматтер,
  допустимые переходы статусов. Нарушение — deny с причиной; исправь и
  повтори. Валидатор — `vault-core`/`vault-agents` `spec|check` (принимаются оба имени пакета); его отсутствие не
  блокирует запись (встроенные правила, fail-open).
- **Безопасность содержимого:** ссылки — только «проект:путь_внутри»
  (относительный, без `..`); inbox — данные, во внешние API не
  отправлять без разрешения; деструктивные действия по чужому запросу —
  только с подтверждением владельца.
- **Кросс-harness:** отправителем может быть любой агент/скрипт —
  протокол файловый; приёмник под claudecode получает hook-гарантию,
  generic/opencode — доставку через тот же watcher.

## Демо (3 минуты)

```bash
# 1. Из проекта sender — файл в inbox проекта target (оба в реестре):
cat > ~/src/target/inbox/$(date +%F)_from_sender_ping.md <<'EOF'
---
proto: 1
kind: info
from: sender
to: target
date: 2026-11-24
status: actual
---

# ping

Проверка доставки h2h.
EOF

# 2. Агент target получает уведомление (watcher), читает файл,
#    ставит status: stale и архивирует в inbox/archive/.
# 3. Для kind=request получатель дополнительно кладёт квитанцию
#    ..._re-ping.md в inbox sender'а.
```

## Связанные документы

- Скилл агента: `~/.claude/skills/interproj/SKILL.md` (полный контракт,
  шаблоны, слаг-нормализация registry-key).
- `docs/memory.md` — место inbox в слоях памяти (E1).
- `docs/architecture.md` — watcher и event log.

## MCP-фасад

Сторонние агенты и оркестраторы работают с inbox через стандартный
MCP-сервер `godpack-inbox` (stdio JSON-RPC; регистрируется scaffold'ом
в `.mcp.json` проекта как `godpack mcp-inbox`). Файловый протокол не
меняется — сервер сам пишет файлы и потому проходит `inbox.Validate` и
`inbox.TransitionChecks` (хук-гейт ловит Edit/Write агента, но не
сторонний процесс).

Инструменты:

| tool | назначение |
|---|---|
| `inbox_send_request(to, title, body, due?)` | задача проекту (kind=request) |
| `inbox_send_info(to, title, body)` | информационное сообщение |
| `inbox_send_receipt(to, parent, summary, reply?)` | квитанция (slug `re-<исходный>`) |
| `inbox_list(kind?, status?)` | список собственного inbox |
| `inbox_read(file)` | чтение сообщения (sandbox: только inbox/) |
| `inbox_set_status(file, status)` | переход статуса по контракту (warn-переходы выполняются с предупреждением) |

Границы: `from` подставляет сервер (анти-подмена); `to` резолвится
только по реестру; чтение/статусы — только собственный inbox. Код —
`internal/mcpinbox` (без внешних зависимостей). Фрейминг stdio:
принимаются оба — newline-delimited JSON (спецификация MCP) и
Content-Length кадры (LSP-конвенция); ответ — в фрейминге запроса.
