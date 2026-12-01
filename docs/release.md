# Протокол релиза

Релиз — воспроизводимый процесс, а не ручной набор файлов. Публичный
репозиторий, тег и GitHub Release создаются **только с явного разрешения
владельца**. До этого протокол можно проверять локально
и на тестовых ветках.

## Версии

- SemVer: `MAJOR.MINOR.PATCH`, сейчас `0.1.0`.
- Тег — `v0.1.0`; версия в бинаре — без `v`.
- `main.version` и `main.buildHash` подставляются через ldflags:
  - `-X main.version=<tag без v>`
  - `-X main.buildHash=<short sha>`
- Дефолт без ldflags: `godpack version 0.1.0 (build dev)`.

## CHANGELOG

`CHANGELOG.md` ведётся по Keep a Changelog. Перед тегом:

- секция `[Unreleased]` переименовывается в `[X.Y.Z] — YYYY-MM-DD`;
- перечисляются Added/Changed/Fixed/Notes **с точки зрения
  пользователя**, без внутренних тикетов в заголовках;
- отдельно фиксируются ограничения релиза (например, generic harness —
  beta без хуков/транскриптов).

## Flow

1. **Разрешение владельца** на публикацию/тег. Без него — стоп.
2. `./scripts/check.sh` и `./scripts/check-race.sh` зелёные.
3. CHANGELOG обновлён; версия в `cmd/godpack/main.go` совпадает.
4. Локальная проверка всех целей:

   ```bash
   for os in darwin linux; do
     for arch in arm64 amd64; do
       CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath \
         -ldflags "-X main.version=0.1.0 -X main.buildHash=test" \
         -o /tmp/godpack-$os-$arch ./cmd/godpack
       /tmp/godpack-$os-$arch --version
     done
   done
   ```

5. Тег `vX.Y.Z` и push тега (только с разрешения). Запускается
   `.github/workflows/release.yml`:
   - 4 бинаря: darwin/linux × arm64/amd64;
   - проверка `--version` = версия тега;
   - `checksums.txt` (SHA-256);
   - GitHub Release с artifacts и release notes.
6. Проверка релиза: скачать один бинарь, сверить checksum,
   `godpack --version`, `godpack doctor`.

## Откат

- GitHub Release: снять с публикации/удалить тег — только с разрешения
  владельца.
- Локальный listener: `./scripts/deploy.sh --rollback` (предыдущий
  бинарь из `~/bin/godpack.tmp.bak`).

## Release-ready check (H4, 29.11, без freeze)

Выполняется на актуальном HEAD; изменения после чек-листа — только с
перепроверкой затронутого пункта.

1. **Гейты:** `./scripts/check.sh` + `./scripts/check-race.sh` зелёные;
   CI (gate/race/gitleaks) зелёный на релизном коммите.
2. **Публичный срез:** `scripts/public_slice.sh /tmp/slice` →
   `./scripts/check.sh` внутри зелёный; gitleaks по срезу чист;
   ручной диф на личные данные (имена проектов, пути, chat_id).
3. **Quickstart:** чистый HOME — харнесс F2 (19/19); чистая машина —
   владелец/репетиция (H1).
4. **Демо:** сценарий docs/demo.md проходит на релизном бинаре (H2) —
   2 harness'а, 2 backend'а, топик, web UI, subharness-цикл, inbox,
   token-отчёт.
5. **Версия/CHANGELOG:** `main.version` = 0.1.0; CHANGELOG — секция
   релиза + известные ограничения (generic harness beta, Windows —
   backlog, Ф4+ — post-0.1).
6. **Матрица:** darwin/linux × arm64/amd64 собираются (flow ниже),
   `--version` совпадает с тегом.
7. **Security:** docs/security-review-0.1.md актуален (перепроверить
   пп. 2/3/5 после последних коммитов).
8. **Откат:** `./scripts/deploy.sh --rollback` проверен локально; план
   «репозиторий обратно в private + демо с локального бинаря»
   подтверждён владельцем.
9. **Разрешения:** тег/публикация/публичный репозиторий — только с
   явного разрешения владельца (G6/H5).

## История и публичный репозиторий

Решение владельца 2026-11-11: публичный релиз ещё не скоро. При
публикации git-история будет **обнулена одним init-коммитом**; это
отдельное действие, требующее явного одобрения. Release-flow,
CHANGELOG, semver, checksums и матрица платформ при обнулении истории
**не меняются** — меняется только носитель истории.

Решение владельца 2026-11-25 (по дайджесту bookworm-root, P6): путь
публикации — **новый репозиторий из среза** `scripts/public_slice.sh`,
локально — **новая отдельная папка** (по образцу vault-core и
vault-agents). Flip этого owner-репозитория в публичный **отклонён**:
здесь остаются протокол godpack и хозяйство (см. «Корневой layout» в
AGENTS.md). Исполнение — позже, отдельным действием с явного разрешения:
создание папки/репозитория, init-коммит, push. До этого — только
готовность среза: гейт `check-public-slice.sh` в CI,
отсутствие приватных имён и путей.

## Что не входит

- Homebrew/npm-пакеты, Docker-образы, автообновление.
- Windows-бинарь (compile-only, не релизим).
- Публикация `tickets/`, `vault/`, `inbox/`, `bugs/`, `PAPERCUTS.md`.
