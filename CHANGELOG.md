# Changelog

Формат — [Keep a Changelog](https://keepachangelog.com/ru/1.1.0/),
версии — [SemVer](https://semver.org/lang/ru/). Публичный репозиторий и
git-тег создаются только с явного одобрения владельца; при публикации
история будет обнулена одним init-коммитом, но этот протокол и
release-flow сохраняются.

## [Unreleased]

### Added

- Generic CLI/tmux harness — в работе.
- `godpack tokens` / `/tokens` — учёт токенов по API-вызовам из
  Claude-транскриптов, агрегат project × backend за today/7d/30d/all.
- `CHANGELOG.md` и протокол релиза `docs/release.md`.

## [0.1.0] — 2026-12-01 (запланировано)

### Added

- **Pins** — универсальный контракт ядра: входы `in.*`, выходы `out.*`,
  wires, HTTP+SSE API, CLI `godpack pins`, audit и токен-файл.
- **Wires** — декларативные соединения `in → out`, встроенные провода и
  хранение в конфиге.
- **Аддоны v2** — манифест с `pins.uses/provides`, панели слотов,
  настройки и гранты; встроенные tickets/instances/waves + дисковые
  JS-аддоны и внешние Go-воркеры (docs/delivery.md).
- **Sub-harness** — worktree-экземпляры `<project>--iNNN`, spawn, merge
  review, knowledge import, finish и inbox-квитанции.
- **Права и gated-режим** — `permissions`, CLI/Web «Доступы», внешние
  токены со скоупами, pending-разрешения в Telegram/web, audit
  `access.jsonl`.
- **Учёт токенов** — `godpack tokens`, `/tokens`, `GET /api/usage`, web
  «Настройки → Токены».
- **Web UI** — обзор/сессии/инспектор, метрики, расписания, настройки,
  темы, вложения; только localhost.
- **Inbox/interproj** — контракт сообщений, watcher-политика
  off/lazy/force/queue, квитанции.
- **Vault-контракт** — схема заметок, wake STATE.md, интеграция
  vault-core (RAG/MCP/KG).
- **Планировщик автоматизаций** — время/событие → spawn/inject/headless,
  область `project|personal`, карточки в Telegram/web.
- **Мультибэкенды** — Anthropic-совместимые провайдеры в конфиге.
- **Мультиharness** — Claude Code (stable) и OpenCode (beta); generic
  tmux-адаптер — beta/в работе.
- **Наблюдаемость** — event log, status feed, консоль оператора,
  интерпретатор действий, транскрипт-бэкфилл.

### Changed

- Проект переименован в **godpack**: module path, `cmd/godpack`, конфиг
  `~/.godpack.json`, данные `~/.godpack-*`, launchd-лейбл `com.godpack`.
  Legacy-пути читаются миграцией.
- Версия — `0.1.0`; сборка передаёт версию и build hash через ldflags.

### Fixed

- Workdir `~/…` не раскрывался, tmux открывался в `$HOME` и хуки
  уводили промпт в чужой топик.
- Кнопка удаления автоматики в web UI не удаляла.
- Callback удаления автоматики хранил индекс и ломался после удаления
  соседней.
- Длинные сообщения теряли часть при 429, HTML-разметка
  резалась на границе тегов.
- Sub-harness: tracked generated control paths (`vault/.index`,
  `vault/.kg`) блокировали auto-commit; preflight теперь проверяет HEAD.
- Несколько исправлений gated-карточек, pane-детекта и внешних токенов.

### Notes

- Публичный репозиторий, тег `v0.1.0`, GitHub Release и бинарные
  артефакты создаются **только 30.11.2026 и только с явного разрешения
  владельца**.
- До публикации история будет обнулена одним init-коммитом; release-flow
  (CHANGELOG, semver, checksums, четыре платформы) при этом не меняется.
- Generic tmux-адаптер в 0.1 — beta: транспорт и ввод, без хуков и
  транскриптов; GitHub-релиз не обещает больше, чем матрица README.
