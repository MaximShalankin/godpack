# Схемы JSONL-журналов

Версионирование машинно-читаемых журналов godpack: event log сессий и
usage-учёт токенов. Оба формата — JSONL, одна строка = одна запись.

## Политика версионирования

- У каждой записи есть аддитивное поле **`v`** (int). Текущая версия обеих
  схем — **1** (`eventlog.SchemaVersion`, `usage.SchemaVersion`).
- **`v` отсутствует (`v=0`)** — legacy-запись до версионирования, валидна;
  читатели обязаны её принимать.
- **Версии растут только аддитивно**: новые поля — новая версия; удаление
  или смена смысла поля запрещены без нового журнала.
- Читатели пропускают неизвестные поля и битые строки (event log —
  `Skipped`, не падает).
- Писатели проставляют `v` автоматически: `eventlog.Append`,
  `usage.AppendTo`/`AppendManyTo`.

## Валидатор

```bash
godpack schema check
```

Проверяет хвост (последние 2000 строк) каждого файла
`~/.godpack-logs/events/*.jsonl*` и `~/.godpack-logs/usage/2*.jsonl`:

- строка не парсится → **bad**;
- `v > SchemaVersion` (записано более новым кодом, читатель может не
  понять) → **bad**;
- `v=0` → **legacy** (норма, в отчёте отдельной колонкой).

Exit 0 при нулевом bad. Пакетные функции: `eventlog.ValidateFile`,
`usage.ValidateFile` — для тестов и будущего SIEM-хендоффа
(фаза 1).

## Event log (`~/.godpack-logs/events/<sid>.jsonl`)

| Поле | Тип | Описание |
|---|---|---|
| `v` | int | версия схемы (с 2026-11-25; до — отсутствует) |
| `seq` | int64 | монотонный курсор в пределах сессии |
| `ts` | RFC3339 | время события |
| `session` | string | имя сессии (`_system` — действия вне сессий) |
| `source` | string | hook / telegram / ui / tmux / backfill / system / budget (A) |
| `type` | string | user_message, assistant_message, tool_started, …; `action` — аудит действий |
| `role` | string | user / assistant / system (опц.) |
| `text` | string | текст (обрезается head+tail, ≤64 KiB) |
| `fp` | string | отпечаток для дедупликации (опц.) |
| `meta` | object | произвольные поля; строки ≤8 KiB |

### type=action (аудит действий)

Единый writer — `eventlog.AppendAction`; вызывается из
`actions.LogAction` (Telegram + web UI + гейты). Meta-контракт
(закрытый набор, без секретов и полного текста команд):

| Ключ | Тип | Описание |
|---|---|---|
| `action` | string | имя действия (`stop`, `backend`, `permission:deny`, …) |
| `ok` | bool | итог |
| `duration_ms` | int64 | длительность |
| `error` | string | короткая выжимка ошибки (≤200 симв., опц.) |
| `verdict` | string | allow / deny / warn — для гейтов; degrade — деградация backend по бюджету (A) (опц.) |
| `actor` | string | субъект действия; пустой не пишется — старые записи без ключа валидны |

Формат `action` для гейтов PreToolUse — `gate:<гейт>
tool:<тул>` (`tool-policy`, `instance-zone`, `inbox`, `tickets`, `vault`);
провал резолва проекта — `resolve=miss`. Отказы входящим (не-owner
сообщения/колбэки, чат наблюдателя) — `incoming-deny:<message|callback>`
и `observer-tg: …`, `verdict=deny`, без текста сообщения.

### Каноническая грамматика актора

Одна на все аудиты; конструкторы — `eventlog.TGActor/TokenActor/
SystemActor/AddonActor`, проверка — `eventlog.ValidActor`:

```
owner                                       — владелец (web owner-токен, single-owner)
owner:<id>                                  — pins.Principal.String() для owner с id
token:<id>                                  — web/внешний токен (ID, не секрет)
tg:<chatID>:<fromID>                        — Telegram: серверные id апдейта
hook                                        — PreToolUse-гейты, pane
system:<budget|scheduler|instance|recipe>   — внутренние подсистемы
addon:<id>                                  — аддон
external:<id>                               — pins.Principal.String() для external
```

Actor — серверный: `fromID`/токен id/`hook`, никогда не пользовательский
текст (подделка через сообщение невозможна). PII — только Telegram id.

### Три словаря субъектов (маппинг для SIEM)

| Журнал | Поле | Что это | Формы |
|---|---|---|---|
| `pins.jsonl` | `caller` | `pins.Principal.String()` — субъект вызова шины | `owner`, `owner:<id>`, `hook`, `addon:<id>`, `external:<id>` |
| `~/.godpack-logs/access.jsonl` | `actor` | канал доступа, не человек | `cli`, `ui`, `test` |
| `events/<sid>.jsonl` (`type=action`) | `meta.actor` | субъект действия (человек/система) | грамматика выше |

Маппинг одного субъекта между журналами: `owner` → `owner` (или
`owner:<id>`) → `owner`; внешний/наблюдательский токен → `external:<id>`
(pins) → `token:<id>` (eventlog); аддон → `addon:<id>` → `addon:<id>`;
хук → `hook` → `hook`; Telegram — только в eventlog →
`tg:<chat>:<from>`; подсистемы — `system:<kind>` в eventlog, в access —
`ui`/`cli` по каналу вызова.


## Usage (`~/.godpack-logs/usage/YYYY-MM-DD.jsonl`)

Состав полей — `docs/usage.md` (таблица «Что считается»); с 2026-11-25
добавлено аддитивное поле `v`. Старые дневные файлы без `v` — legacy,
валидны; retention 180 дней вытеснит их естественно.
