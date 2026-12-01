# Project features (v2)

Знание агента = функция включённых возможностей проекта. Включённые фичи
приходят в контекст при старте сессии; выключенные не объявляются и
закрываются runtime-gate. **AGENTS.md не правится** — он остаётся
собственностью проекта.

## Настройки

`<project>/godpack.features.json` в корне (tracked, без секретов; **не**
в `.godpack/` — это control path экземпляров):

```json
{"version": 1, "features": {"instances": {"enabled": false}}}
```

Приоритет: project `enabled` → `~/.godpack.json → features.defaults.<id>`
→ `Feature.Default` из реестра. Отсутствующий или битый файл — fail-open
к дефолтам (хук не падает).

## Доставка

- **claudecode:** SessionStart-хук (`sessionStartLines`) добавляет блок
  `godpack features: …` в additionalContext; срабатывает на старте/резюме,
  переживает компакцию.
- **generic/opencode:** тот же блок — преамбулой спавна
  (`features.WithPreamble` в `spawnSessionImpl`).
- Ребёнок sub-harness не получает `instances` (детей не создаёт).

Выключенная фича → её строк нет; если в AGENTS.md осталась её секция
(по алиасам заголовков), SessionStart добавляет одну строку
`⚠ godpack: секция … неактуальна (фича отключена)`.

## Проверка

```bash
godpack scaffold check [--cwd DIR] [--json]
```

Exit 0 — ок (`missing-section` — info: динамическая инъекция покрывает);
exit 1 — `stale-section` / `unknown-feature` / битый конфиг.
`godpack doctor` печатает строку `features…` для cwd-проекта, но exit-код
не меняет.

## Пилот

- `instances` (default on) — `godpack instance new/request`, не запускать
  второй Claude в том же checkout.
- `recipes` (default on) — `godpack run start <имя>`, bookworm.

Vault/inbox остаются на своих механизмах (`vault_schema.json`,
`inbox_mode`): не всякая инструкция обязана иметь action-gate.

## Runtime-gate

Выключенная фича `instances` закрыта не только в контексте агента, но и
по исполнению. Единая точка — `instances.Service.Request`
(`instances.RequestGate`, вайринг из cmd/godpack): покрывает CLI
`instance new|request`, automation `action.type=instance`, recipe
`spawn: instance`, пины `out.instance.request` и spawn-маркер хука
`.godpack/spawn.request.json`. Воркер (`processPendingInstance`)
повторяет проверку на claim — файл заявки мог быть подложен на диск
в обход Request. Отказ: ошибка вызывающему; в воркере — `RecordFailed`
+ `in.instance.event` (kind=failed).

## Ограничения

- Статические секции AGENTS.md не управляются и не версионируются:
  «соответствие шаблону» проверяется по заголовкам/алиасам, без контроля
  содержимого.
- Runtime-gate (P4) реализован в общей точке instance-сервиса, а не только в action registry. Для остальных фич гейт
  добавляется по мере перевода их в реестр.
