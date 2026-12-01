#!/usr/bin/env bash
# offline_bundle.sh — сборка оффлайн-бандла godpack для Linux:
#   godpack-offline-<ver>-linux-<arch>.tar.gz
#     ├── godpack            (CGO_ENABLED=0, linux/<arch>)
#     ├── install.sh         (оффлайн-установщик: ~/bin, systemd unit, doctor)
#     ├── claude-code.tgz    (npm-tarball Claude Code; нет при --skip-claude)
#     ├── README.txt         (краткая памятка)
#     └── SHA256SUMS
#
# Сеть нужна на этапе сборки (npm pack); установка из бандла сети не требует
# (кроме tmux — он пакет ОС, в бандл не входит, см. install.sh).
#
# Использование:
#   scripts/offline_bundle.sh [--version V] [--hash H] [--out DIR]
#                             [--arches "amd64 arm64"] [--skip-claude]

set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

HASH="${HASH:-$(git rev-parse --short HEAD 2>/dev/null || echo dev)}"
# Дефолт версии — semver из main.go/Makefile + hash (git describe не
# используем: теги вида archive/… дают нечитаемые имена файлов).
VERSION="${VERSION:-0.1.0-dev.$HASH}"
OUT_DIR="out/offline"
ARCHES="amd64 arm64"
SKIP_CLAUDE=0

while [ $# -gt 0 ]; do
	case "$1" in
	--version) VERSION="$2"; shift 2 ;;
	--hash) HASH="$2"; shift 2 ;;
	--out) OUT_DIR="$2"; shift 2 ;;
	--arches) ARCHES="$2"; shift 2 ;;
	--skip-claude) SKIP_CLAUDE=1; shift ;;
	*) echo "unknown flag: $1" >&2; exit 2 ;;
	esac
done

WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT

sha256() {
	if command -v sha256sum >/dev/null 2>&1; then
		sha256sum "$@"
	else
		shasum -a 256 "$@"
	fi
}

# Claude Code: с 2.x npm-пакет — лаунчер, нативный бинарь живёт в
# платформенных optionalDependencies (см. «Дефекты дизайна» в):
# `npm install` wrapper'а без сети зависает на резолве платформенного
# пакета. Поэтому бандл несёт ОБА tarball'а, а install.sh ставит нативный
# бинарь напрямую из платформенного (детерминированно, node не нужен).
CLAUDE_VERSION="${CLAUDE_VERSION:-latest}"
LAUNCHER_TGZ=""
if [ "$SKIP_CLAUDE" -eq 0 ]; then
	if ! command -v npm >/dev/null 2>&1; then
		echo "npm не найден — пересобери с --skip-claude или установи node/npm" >&2
		exit 1
	fi
	echo "== npm pack @anthropic-ai/claude-code@$CLAUDE_VERSION"
	npm pack "@anthropic-ai/claude-code@$CLAUDE_VERSION" --pack-destination "$WORK" >/dev/null
	packed="$(ls "$WORK"/anthropic-ai-claude-code-*.tgz | head -1)"
	# версия из имени — платформенные пакеты пакуем той же версии
	CLAUDE_VERSION="$(basename "$packed" .tgz | sed 's/^anthropic-ai-claude-code-//')"
	mv "$packed" "$WORK/claude-code.tgz"
	LAUNCHER_TGZ="$WORK/claude-code.tgz"
	echo "   → launcher $CLAUDE_VERSION ($(du -h "$LAUNCHER_TGZ" | cut -f1))"
fi

# linux/<goarch> → платформенный npm-пакет Claude Code (glibc; musl-варианты
# не кладём — см. README.txt бандла).
claude_platform() {
	case "$1" in
	amd64) echo "linux-x64" ;;
	arm64) echo "linux-arm64" ;;
	*) return 1 ;;
	esac
}

mkdir -p "$OUT_DIR"
LDFLAGS="-X main.version=$VERSION -X main.buildHash=$HASH"
# версия из git describe может содержать '/' (теги вида archive/…) —
# в именах файлов заменяем на '-'.
VERSION_SAFE="$(printf '%s' "$VERSION" | tr '/ ' '--')"

for ARCH in $ARCHES; do
	NAME="godpack-offline-$VERSION_SAFE-linux-$ARCH"
	STAGE="$WORK/$NAME"
	mkdir -p "$STAGE"

	echo "== build linux/$ARCH"
	CGO_ENABLED=0 GOOS=linux GOARCH="$ARCH" go build -ldflags "$LDFLAGS" -o "$STAGE/godpack" ./cmd/godpack

	cp scripts/offline/install.sh "$STAGE/install.sh"
	chmod +x "$STAGE/install.sh"
	if [ -n "$LAUNCHER_TGZ" ]; then
		PLAT="$(claude_platform "$ARCH")"
		echo "== npm pack @anthropic-ai/claude-code-$PLAT@$CLAUDE_VERSION"
		npm pack "@anthropic-ai/claude-code-$PLAT@$CLAUDE_VERSION" --pack-destination "$WORK" >/dev/null
		mv "$WORK/anthropic-ai-claude-code-$PLAT-$CLAUDE_VERSION.tgz" "$STAGE/claude-code-$PLAT.tgz"
		cp "$LAUNCHER_TGZ" "$STAGE/claude-code.tgz"
		echo "   → native $PLAT ($(du -h "$STAGE/claude-code-$PLAT.tgz" | cut -f1))"
	fi

	cat >"$STAGE/README.txt" <<-EOF
		godpack offline bundle $NAME
		собран: $(date -u +%Y-%m-%dT%H:%M:%SZ) (hash $HASH)

		Установка (сеть не нужна):
		  tar xzf $NAME.tar.gz
		  cd $NAME
		  ./install.sh

		Что куда ставится:
		  godpack                    → ~/bin/godpack (+ systemd user unit)
		  claude-code-<plat>.tgz     → нативный Claude CLI → ~/bin/claude
		                               (npm wrapper claude-code.tgz лежит для
		                               справки: в 2.x он требует сети при
		                               установке, поэтому ставим напрямую)

		Зависимости пакетов ОС (в бандл не входят):
		  tmux           — обязателен (apt install tmux)
		  systemd --user — для автозапуска listener'а (иначе: godpack listen)

		Ограничение: платформенный Claude CLI — glibc-сборка; для musl
		(alpine) пакуй @anthropic-ai/claude-code-<plat>-musl сам.

		Дальше: ~/bin/godpack setup <bot_token>
	EOF

	SUMS_FILES="godpack install.sh"
	[ -n "$LAUNCHER_TGZ" ] && SUMS_FILES="$SUMS_FILES claude-code.tgz claude-code-$(claude_platform "$ARCH").tgz"
	(cd "$STAGE" && sha256 $SUMS_FILES >SHA256SUMS)

	tar -C "$WORK" -czf "$OUT_DIR/$NAME.tar.gz" "$NAME"
	echo "   → $OUT_DIR/$NAME.tar.gz ($(du -h "$OUT_DIR/$NAME.tar.gz" | cut -f1))"
done

echo "== готово: $OUT_DIR"
