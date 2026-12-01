# Совместимость и стабильность (0.1)

Документ фиксирует, на что могут опираться внешние потребители и
аддоны, а что является внутренним и может меняться без предупреждения.
Связан с (версионирование пинов) и (тест-
этап, объявление stable-подмножества).

## Уровни

| Уровень | Значение |
|---|---|
| **stable** | Контракт 0.1: ломать нельзя, только аддитивные изменения; удаление — через deprecation (минимум один минорный релиз). |
| **beta** | Работает и документирован, но форма может уточняться; потребитель обязан переживать новые/неизвестные поля. |
| **internal** | Внутренний контракт web UI/ядра; может меняться без версии. |

## Поверхности

| Поверхность | Уровень 0.1 | Правила |
|---|---|---|
| Пины (`in.*`/`out.*`): id, `v`, схемы, семантика доставки, error-коды | **stable** (id/`v`/схемы) | В пределах `v1` — только аддитивные поля; ломающее — `v2` с параллельной поддержкой. `stable`-пометка конкретных пинов — после (golden-тесты). |
| `docs/pins.md` (генерация из дескрипторов) | stable | Проверяется в гейте; дрейф невозможен. |
| CLI `godpack pins list|schema|watch|call|emit|ops` | **stable** | JSON-вывод аддитивен; текстовый — для человека. |
| HTTP `/api/pins*` (каталог, вызов, эмит, SSE-кадры `ready/snapshot/delta/event/gap`) | **stable** | Формат кадров и конверта — контракт; новые типы кадров аддитивны. Внешние токены: `X-Godpack-Token: <id>.<secret>`, скоупы проектов/пинов; управление проводами — owner-only. |
| HTTP `/api/*` (сессии, фида, настройки, аддоны, инстансы) | **beta** | Внутренний контракт web UI; внешним потребителям не обещан. |
| JS API панелей (`api.get/post`, `api.sessions`, `api.subscribe`, `api.act`, `api.on/call/state/settings`) | **beta** | `api.sessions()` — алиас пина; `api.subscribe` — event-log API с курсором; `api.act` — до Ф4. |
| Манифест аддона v2 (`pins`, `capabilities`, `settings`) | **stable** | Новые поля аддитивны; v2-валидация при загрузке. |
| `config.pins.wires` | **beta** | Формат `WireConfig`; встроенные провода — только `enabled`-оверрайд. |
| Конфиг (`~/.godpack.json`), `config_version` | **beta** | Новые ключи аддитивны, старые не удаляются; миграции — `godpack migrate`. |
| `config.harness.generic` (bin/args/ready_regex/startup_*) | **beta** | Профиль generic-адаптера; отсутствие ключа = прежнее поведение. `transcript_dir` зарезервирован под будущие метрики. |
| `automation.action` schema (`/api/automations/schema`) | **beta** | Контракт полей с `schema_version`, enum/default/required; генерируется из Go-типов. Runtime `type=instance` работает. |
| Event log (JSONL) | **stable** | Схема не меняется; пины читают, не переписывают. |

## Правила

1. **Неизвестные поля игнорируются.** Потребитель не падает на новых
   полях/типах событий.
2. **Неизвестное enum-значение** → `unknown` + счётчик, без падения.
3. **Продюсеры не переиспользуют и не переименовывают enum-значения в
   пределах `v1`.**
4. **Deprecation:** пин/поле помечается `deprecated: true` и живёт
   минимум один минорный релиз; удаление — только в `v2`/1.0.
5. **`in.sessions.snapshot` — UI-projection (beta).** Presentation-поля
   (`name`, `current_activity`, `last_result` ≤220 симв., `metrics`)
   могут меняться аддитивно; `path` в пин не отдаётся. Внешним
   потребителям для деталей — HTTP-ручки ядра, для изменений —
   `in.session.state`.
6. **Kill-switch `pins.enabled`** управляет hook-ingress и headless-
   стартом сервера; локальный token-API доступен, пока поднят сервер
   (`ui.enabled || pins.enabled`) — см. docs/webui-security.md.

## Оффлайн-установка на Linux

Для Linux-контуров без доступа в сеть (банковский сегмент) собирается
оффлайн-бандл: `make offline-bundle` →
`out/offline/godpack-offline-<ver>-linux-{amd64,arm64}.tar.gz`. Внутри:
бинарь godpack, `install.sh` (бинарь в `~/bin`, systemd user unit по
шаблону `internal/platform`, финальный `godpack doctor`), нативный
Claude CLI (platform-tarball; ставится извлечением, node/npm на целевой
машине не нужны) и SHA256SUMS. tmux в бандл не входит — ставится пакетом
ОС. Установка на чистую Ubuntu без сети проходит e2e-стенд
(`scripts/tests/offline-linux-stand.sh`, docker `--network none`,
Telegram — loopback-stub через `TGTMUX_TELEGRAM_API_BASE`).

Гарантии: поведение идентично сетевой установке из исходников; сеть нужна
только на этапе сборки бандла (`npm pack`). Платформенный Claude CLI —
glibc-сборка; musl (alpine) в бандл не входит.

## Что считается стабильным подмножеством

Объявляется после (T1 golden-тесты + T2 внешний клиент) и
фиксируется в `docs/pins.md` колонкой `stability`. До этого все пины —
`beta`, кроме явно помеченных.
