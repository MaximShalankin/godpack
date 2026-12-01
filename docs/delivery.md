# Архитектура поставки: core + аддоны + рецепто-паки

Модель: пользователь ставит **godpack core** — бинарник с
контрактами, — а расширения выбирает отдельно: каждый аддон и каждый
рецепто-пак — **отдельный репозиторий** в группе репозиториев godpack.
Core никогда не пересобирается ради аддона.

## godpack core

Бинарник + контракты, без чего пакет не работает:

- listener, tmux-сессии, Telegram, actions, config;
- inbox-протокол, vault-контракт, event log/фид, web UI;
- harness-граница (claudecode/opencode), automation engine, interpreter,
  proxy/backends, container-сессии, permissions, usage;
- **розетки расширений**: реестры панелей/пинов/воркеров, загрузчик
  дисковых JS-аддонов (`~/.godpack-addons/<id>/`), шина пинов;
- движок recipes (`godpack run`) — в core;
- витрины core-протоколов: канбан тикетов, панель instances.

Причина такой модели: darwin/arm64 не поддерживает `-buildmode=plugin`,
runtime-плагины Go недоступны; «выбрал → поставил» = дисковые аддоны +
внешние процессы поверх шины пинов.

## Аддон-репозиторий `godpack-addon-<id>`

```
godpack-addon-<id>/
├── manifest.json      # id (совпадает с именем репо), title, version,
│                      # min_core_version, pins, capabilities, worker?
├── panel.js           # ES-модуль панели (mount(el, api) → cleanup)
└── assets/            # .css/.png/... — отдаются по /addons/<id>/<файл>
```

- **id** — источник истины `manifest.json` (`"id"` обязателен);
  репо называется `godpack-addon-<id>` по конвенции.
- **min_core_version** — семвер; при install сверяется с `godpack --version`,
  несовместимо → отказ до установки.
- Если нужна Go-сторона (фоновый сбор, свои зависимости) — каталог
  `worker/` с **отдельным go.mod** (только stdlib, без импортов
  `internal/*` godpack); бинарник собирается в репо аддона и стартует
  LaunchAgent'ом (`godpack addons services install <id> --bin …`),
  общаясь с core по REST+SSE (`docs/addons.md`, раздел «Внешний
  Go-воркер»).
- Пишется README: что делает аддон, пины, настройки, как собрать воркер.

## Рецепто-пак `godpack-recipe-<name>`

JSON-рецепты (`<name>.json`, поля как у project-recipes) + README/скиллы.
`godpack run install <git-url>` кладёт пак в `~/.godpack-recipes/<pkg>/`;
резолв имён: project `recipes/<name>.json` выигрывает у global.
Рецепто-пак — данные, не код: владелец прогона — сессия, которая его
запускает.

## Установка и удаление

```
godpack addons install <git-url> [--name <id>]   # дисковый аддон
godpack addons remove <id>
godpack run install <git-url> [--name <pkg>]     # рецепто-пак
```

Аутентификация git — на пользователе (SSH-ключ или credential helper);
для HTTP(S)-URL env `GODPACK_GIT_TOKEN` подставляется в URL (если там
нет `@`). Публикация — публичные репо; приватные работают так же.

## Чеклист выноса аддона из core

1. Репо `godpack-addon-<id>`: манифест с явным `id`, панель, ассеты.
2. Убрать blank-import из `cmd/godpack/webui_shim.go` и правило из
   `scripts/lint_imports.sh`.
3. Обновить `scripts/public_slice.sh` и доки (AGENTS.md, docs/addons.md).
4. Встроенный и внешний с одним id не сосуществуют — внешний отключается.
