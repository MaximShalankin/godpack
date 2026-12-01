#!/usr/bin/env bash
# Гейт качества: gofmt → vet → build → test.
# Одна команда для проверки перед закрытием любой порции; тот же набор
# позже крутится в CI (Phase 3). Пустой вывод gofmt = пусто
# незачёсанных файлов, ветка чистая.

set -euo pipefail
cd "$(dirname "$0")/.."

echo "== gofmt =="
UNFORMATTED=$(gofmt -l .)
if [ -n "$UNFORMATTED" ]; then
  echo "❌ не отформатированы:" >&2
  echo "$UNFORMATTED" >&2
  exit 1
fi
echo "OK (gofmt -l пуст)"

echo "== go vet =="
go vet ./...
echo "OK"

echo "== lint импортов (Р1.3) =="
./scripts/lint_imports.sh

echo "== CHANGELOG.md =="
# срез обязан нести CHANGELOG (docs/release.md), протокол —
# Keep a Changelog: файл существует и содержит секцию [Unreleased].
if [[ ! -f CHANGELOG.md ]]; then
  echo "❌ CHANGELOG.md отсутствует (требует docs/release.md и public_slice.sh)" >&2
  exit 1
fi
if ! grep -q '^## \[Unreleased\]' CHANGELOG.md; then
  echo "❌ CHANGELOG.md без секции [Unreleased] (Keep a Changelog)" >&2
  exit 1
fi
echo "OK (CHANGELOG.md + [Unreleased])"

echo "== docs/pins.md =="
PINS_DOC_TMP=$(mktemp)
go run ./cmd/godpack pins list --markdown --offline >"$PINS_DOC_TMP"
if ! diff -q docs/pins.md "$PINS_DOC_TMP" >/dev/null; then
  echo "❌ docs/pins.md устарел; обновите:" >&2
  echo "   go run ./cmd/godpack pins list --markdown --offline > docs/pins.md" >&2
  diff -u docs/pins.md "$PINS_DOC_TMP" | head -40 >&2
  rm -f "$PINS_DOC_TMP"
  exit 1
fi
rm -f "$PINS_DOC_TMP"
echo "OK (каталог пинов синхронен)"

echo "== go build =="
go build ./...
echo "OK"

echo "== go test =="
# -p 1: параллельный прогон пакетов убивает vault-core check под нагрузкой
# (signal: killed в internal/contracts, PAPERCUTS 2026-11-07). Гейт должен
# быть стабильным — жертвуем скоростью.
go test -count=1 -p 1 ./...
echo "OK"

echo "✅ гейт пройден: gofmt/vet/build/test"
