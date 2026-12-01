#!/bin/bash
# litellm-prepare-direct-rollback.sh — снять direct-снимок ДО переезда на
# LiteLLM. Позже rollback-direct.sh восстановит его.
set -euo pipefail

CFG="${GODPACK_CONFIG:-$HOME/.godpack.json}"
OUT="${GODPACK_DIRECT_ROLLBACK:-$HOME/.godpack-logs/canary-guard/godpack.direct-rollback.json}"

[ -f "$CFG" ] || { echo "нет $CFG" >&2; exit 1; }
if jq -e '(.proxies // {}) | length > 0' "$CFG" >/dev/null 2>&1; then
  echo "конфиг уже gateway (есть proxies) — direct-снимок нужно было снять до переезда" >&2
  echo "если есть проверенный direct-конфиг, передай GODPACK_CONFIG=<path> или восстанови вручную" >&2
  exit 1
fi
mkdir -p "$(dirname "$OUT")"; chmod 700 "$(dirname "$OUT")"
cp -p "$CFG" "$OUT"
chmod 600 "$OUT"
echo "direct rollback snapshot: $OUT"
