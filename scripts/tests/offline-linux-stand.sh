#!/usr/bin/env bash
# offline-linux-stand.sh — host-драйвер e2e-стенда:
# собирает оффлайн-бандл (если не передан --bundle), строит образ
# images/linux-stand и гоняет чек-лист в контейнере БЕЗ СЕТИ
# (--network none; Telegram — loopback-stub).
#
# Использование:
#   scripts/tests/offline-linux-stand.sh [--bundle DIR] [--arch amd64|arm64]
#                                        [--skip-image-build]
# Контейнер удаляется после прогона (--rm); образ
# godpack-linux-stand:local остаётся для кэша (убрать: --clean-image).

set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "$ROOT"

IMAGE="godpack-linux-stand:local"
BUNDLE_DIR="out/offline"
HOST_ARCH="$(uname -m)"
case "$HOST_ARCH" in
x86_64) ARCH=amd64 ;;
aarch64 | arm64) ARCH=arm64 ;;
*) echo "unsupported host arch: $HOST_ARCH" >&2; exit 2 ;;
esac
SKIP_IMAGE_BUILD=0
CLEAN_IMAGE=0

while [ $# -gt 0 ]; do
	case "$1" in
	--bundle) BUNDLE_DIR="$2"; shift 2 ;;
	--arch) ARCH="$2"; shift 2 ;;
	--skip-image-build) SKIP_IMAGE_BUILD=1; shift ;;
	--clean-image) CLEAN_IMAGE=1; shift ;;
	*) echo "unknown flag: $1" >&2; exit 2 ;;
	esac
done

if ! ls "$BUNDLE_DIR"/godpack-offline-*-linux-"$ARCH".tar.gz >/dev/null 2>&1; then
	echo "== bundle linux/$ARCH не найден в $BUNDLE_DIR — собираю"
	./scripts/offline_bundle.sh --arches "$ARCH" --out "$BUNDLE_DIR"
fi

if [ "$SKIP_IMAGE_BUILD" -eq 0 ]; then
	echo "== docker build $IMAGE (linux/$ARCH)"
	docker build -q --platform "linux/$ARCH" -t "$IMAGE" images/linux-stand
fi

echo "== docker run --network none (linux/$ARCH)"
docker run --rm --network none --platform "linux/$ARCH" \
	-v "$ROOT/$BUNDLE_DIR:/bundle:ro" \
	"$IMAGE" bash /stand/e2e.sh
RC=$?

if [ "$CLEAN_IMAGE" -eq 1 ]; then
	docker image rm "$IMAGE" >/dev/null 2>&1 || true
fi

exit "$RC"
