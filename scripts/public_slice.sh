#!/usr/bin/env bash
# public_slice.sh — собрать чистый публичный срез репозитория. В срез входят только публичные поверхности: cmd/,
# internal/, docs/ (без design-mockups), scripts/ (без owner-specific
# миграций), .github/ и корневые README/LICENSE/Makefile/go.mod/go.sum.
# tickets/, vault/, inbox/, bugs/, PAPERCUTS.md, CLAUDE.md и runtime-данные
# не копируются.
#
# Usage: scripts/public_slice.sh <dest-dir>
# Проверка: cd <dest-dir> && ./scripts/check.sh

set -euo pipefail

dest=${1:-}
if [[ -z "$dest" ]]; then
  echo "usage: $0 <dest-dir>" >&2
  exit 2
fi

src=$(cd "$(dirname "$0")/.." && pwd)
mkdir -p "$dest"
dest=$(cd "$dest" && pwd)
if [[ "$src" == "$dest" ]]; then
  echo "refusing to slice into the source tree" >&2
  exit 2
fi

echo "→ cmd/"
rsync -a --delete "$src/cmd/" "$dest/cmd/"

echo "→ internal/"
# аддоны вынесены из ядра —
# internal/addons/ содержит только встроенные instances/tickets/waves;
# city-спрайты с приватными именами (C4/G5) в ядре больше
# не живут, персонализация — owner-local ~/.godpack-addons/city/.
rsync -a --delete "$src/internal/" "$dest/internal/"

echo "→ docs/ (без mockups и owner-процессных доков)"
# owner-процессные доки в публичный срез не входят —
# они описывают workflow владельца (приёмка с детьми-инстансами,
# симулятор не в срезе) либо разовые инциденты.
# --delete-excluded: исключённые файлы удаляются и из dest — иначе файл,
# попавший в старый срез до появления исключения, остаётся навсегда.
rsync -a --delete --delete-excluded \
  --exclude 'mockups/' \
  --exclude 'acceptance.md' \
  --exclude 'instance-acceptance.md' \
  --exclude 'frontend-child.md' \
  --exclude 'user-simulation.md' \
  --exclude 'litellm-cold-start-*.md' \
  "$src/docs/" "$dest/docs/"

echo "→ scripts/ (без owner-specific миграций и деплоя)"
rsync -a --delete --delete-excluded \
  --exclude '__pycache__/' \
  --exclude 'migrate_drive.py' \
  --exclude 'migrate_request.md' \
  --exclude 'deploy_mini.sh' \
  --exclude 'public-slice-known-leaks.txt' \
  --exclude 'deploy.local.env' \
  "$src/scripts/" "$dest/scripts/"

echo "→ .github/"
rsync -a --delete "$src/.github/" "$dest/.github/"

echo "→ images/ (образы контейнерных сессий)"
rsync -a --delete "$src/images/" "$dest/images/"

echo "→ examples/ (demo-project, backends.example.json)"
rsync -a --delete "$src/examples/" "$dest/examples/"

echo "→ tools/tts (скрипт /audio; ref-голос и venv не публикуются)"
mkdir -p "$dest/tools"
rsync -a --delete --delete-excluded \
  --exclude '.venv/' \
  --exclude 'ref_voice.m4a' \
  "$src/tools/" "$dest/tools/"

echo "→ корневые файлы"
for f in README.md README.ru.md LICENSE CHANGELOG.md CONTRIBUTING.md \
         SECURITY.md CODE_OF_CONDUCT.md Makefile go.mod go.sum .gitignore; do
  cp "$src/$f" "$dest/$f"
done

echo "public slice: $dest"
