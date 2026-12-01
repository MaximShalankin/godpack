# Сценарии (рецепты)

Рецепт — декларативный протокол **одного агентного прогона**: стадии,
ожидаемые артефакты, гейты. Один спавн — одна сущность:
рецепт не порождает цепочек агентов; всё, что между стадиями нужно
решить или преобразовать, делает сам агент, а протокол у него в промпте.

Прогон виден на странице web UI «Автоматизация и сценарии» (аддон
`runs`) и в пинах `in.run.event`/`in.run.state`.

## Файл рецепта

`recipes/<имя>.json` в корне проекта (в git; данные прогона — нет).
Строгий JSON-импорт: неизвестное поле — ошибка; семантика — warn-only.

```json
{
  "name": "bookworm",
  "title": "Bookworm — гигиена проекта",
  "trigger": {"type": "time", "days": ["sun"], "at": "09:00"},
  "run": {"spawn": "tmux", "backend": "ds", "if_running": "skip", "session": "bookworm"},
  "enforcement": "soft",
  "caps": {"max_problems": 30, "max_attempts": 3},
  "stages": [
    {"name": "scan", "goal": "что должно быть сделано",
     "artifacts": ["out/report.md"],
     "gates": [{"id": "fmt", "check": "godpack run check-ledger", "on_fail": "nudge"}]},
    {"name": "promote", "goal": "решение владельца",
     "gates": [{"id": "owner", "human": true, "on_fail": "ask"}]}
  ],
  "notify": {"done": "digest", "fail": "card"}
}
```

### Поля

| Поле | Дефолт | Смысл |
|---|---|---|
| `trigger` | manual | инфо для человека; фактический запуск — автоматизация с `action.type=recipe` или кнопка |
| `run.spawn` | `tmux` | tmux / headless / instance |
| `run.backend` | — | бэкенд сессии прогона (рекомендуется дешёвый) |
| `run.if_running` | `skip` | живой прогон рецепта блокирует новый |
| `run.session` | — | имя сессии/топика; при запуске кнопкой — фолбэк-сессия проекта |
| `enforcement` | `soft` | декларативно: действует только soft (nudge+страница); gated/strict — резерв схемы, поведения пока не меняют |
| `caps.max_problems` | 30 | лимит находок прогона (анти-шум) |
| `caps.max_attempts` | 3 | попытки на гейт до провала прогона |
| `stages[].gates[].check` | — | shell-команда в каталоге проекта; exit 0 = pass |
| `stages[].gates[].human` | — | кнопки ✅/❌ в Telegram (топик сессии) + `godpack run gate` |
| `stages[].gates[].on_fail` | `nudge` | nudge / ask / fail |

## Прогон

- Каталог: `~/.godpack-runs/<рецепт>/<run-id>/` — `meta.json`,
  `progress.jsonl` (маркеры), `gate-results.jsonl`.
- Маркеры ставит **агент** CLI-командами (единственный честный канал,
  работает и headless, и без listener'а — файл пишется всегда):

```
godpack run start <рецепт> [--project DIR] [--sid S]   # регистрация + протокол
godpack run stage <run|@last> start|done|skip <имя> [--note T]
godpack run artifact <run> --path P [--stage S]
godpack run problem  <run> --text T [--severity info|warn|error]
godpack run finish  <run> [--status done|failed]
godpack run gate    <run> <gate-id> pass|fail           # решение human-гейта
godpack run resume  <run|@last> [--reason T]             # продолжить без analyze
godpack run status | list [--recipe R] [--json]
godpack run check-ledger [--path P]                      # гейт ledger'а находок
```

- Порядок стадий жёсткий на уровне маркеров: предыдущие стадии должны
  быть done|skipped, их гейты — зелёные (pending/fail блокируют).
- `stage done` исполняет гейты стадии: красный → non-zero exit с
  деталью (агент чинит и повторяет); попытки сверх кэпа → прогон
  **failed** + карточка в топик; human → pending + кнопки.
- Human-гейт с пунктами (`items-file`): доставка подтверждается
  (`message_id` в ответе команды), факт пишется в `gate-delivery.jsonl`
  рядом с `gate-results.jsonl`, сообщение закрепляется в топике. Если
  доставку подтвердить не удалось — `stage done` падает с «кнопки НЕ
  подтверждены», повторный вызов отправляет заново.
- Попытка (attempt) — серия fail гейта с последнего pass; pending
  попыткой не считается.
- Watchdog (listener): tmux-сессия исчезла и нет прогресса >10 мин →
  прогон закрывается failed + карточка; зависшие >24 ч закрываются при
  следующем запуске рецепта.
- **Парковка human-гейта.** Pending human-гейт ставит прогон
  в `awaiting-owner` с `parked_until` (по умолчанию 24 ч): watchdog не
  валит его, даже если tmux-сессия умерла. Кнопки «⏰ 1ч / 4ч / завтра»
  продлевают срок; ответ владельца снимает парковку и возвращает агента
  в прогон (`inject`, а при мёртвой сессии — resume). По истечении срока
  watchdog делает auto-unpark и даёт обычный grace 10 мин; «припарковано
  навсегда» не бывает. `godpack run resume <run>` поднимает сессию и
  продолжает с текущей стадии/гейта, не повторяя analyze.
- **Владелец прогона.** Прогон выполняет одна сессия-воркер
  (`run.session`), она же пишется в `meta.sid`; `meta.started_by` —
  инициатор. `run start` печатает передачу роли: инициатор (и любая
  другая сессия в том же checkout) не разбирает артефакты running-прогона
  и не правит код по его находкам до `finish`. Мутирующие подкоманды
  (`stage/problem/artifact/finish/gate/ask/resume`) принимают вызов
  только от владельца: `GODPACK_SESSION == meta.sid` (выставляется при
  спавне панели) или `$TMUX_PANE == pane` tmux-сессии воркера; listener и
  ручной терминал без идентичности — разрешены; чужая идентифицированная
  сессия получает отказ, ручное вмешательство — `--force`. `run status`
  печатает строку `owner <sid> (<pane>) started_by …`.

## Наблюдаемость

| Пин | Что |
|---|---|
| `in.run.event` | события прогона (stage/artifact/problem/gate/status) |
| `in.run.state` | снапшот флота прогонов (лениво, при подписчиках) |

Провода (builtin): `run-gate-ask` (pending human-гейта → кнопки),
`run-failed-card` / `run-done-card` (карточки в топик сессии).

## Запуск

- **Расписание:** автоматизация `{"action": {"type": "recipe",
  "recipe": "bookworm", "session": "…", "workdir": "…"}}` — workdir
  опционален (берётся путь сессии).
- **Кнопка «Прогнать сейчас»** на странице (POST `/api/runs`) и ручной
  `godpack run start` — единый путь: спавн сессии-воркера,
  доставка протокола, передача роли инициатору.
- HTTP: `GET /api/runs`, `GET /api/runs/<run-id>`, `GET /api/recipes`,
  `PUT /api/recipes` (редактор с серверной валидацией; ошибки контента —
  `200 {ok:false}`, не HTTP-4xx).

## Bookworm

Эталонный архетип рецепта (в ядро не входит — ставится рецепто-паком
`godpack run install <git-url>`): пассивное ревью проекта,
«выведение до идеала существующего». 7 стадий: recheck (перепроверка
прошлых находок) → scope (ночной диф / ротация зон) → mechanical →
analyze (LLM: противоречия тикеты↔доки↔код, находка = две проверяемые
ссылки) → ledger (дедуп по sha256(where+title), гейт check-ledger) →
digest → promote (human-гейт; черновики тикетов по контракту vault-core).

Ledger находок — `bookworm/ledger.jsonl` в проекте (gitignore): память
между прогонами; повторная находка обновляет только `last_seen`,
повышение в тикет — только кнопкой владельца.
