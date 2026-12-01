#!/bin/bash
# litellm-rollback-direct.sh — аварийный откат live-переезда
# на прямые backend'ы. Использует снимок, снятый до переезда/во время него.
# Пути/launchctl переопределяются GODPACK_CONFIG, GODPACK_CLAUDE_SETTINGS,
# GODPACK_SETTINGS_SNAPSHOT, GODPACK_LITELLM_PLIST, LAUNCHCTL,
# GODPACK_LAUNCHD_INSTALL (scratch-тест).
set -euo pipefail

CFG="${GODPACK_CONFIG:-$HOME/.godpack.json}"
SETTINGS="${GODPACK_CLAUDE_SETTINGS:-$HOME/.claude/settings.json}"
SNAP="${GODPACK_ROLLBACK_SNAPSHOT:-$HOME/.godpack-logs/canary-guard/godpack.direct-rollback.json}"
SETTINGS_SNAP="${GODPACK_SETTINGS_SNAPSHOT:-$HOME/.godpack-logs/canary-guard/settings.pre-litellm.json}"
LAUNCHCTL="${LAUNCHCTL:-launchctl}"
INSTALL_LAUNCHD="${GODPACK_LAUNCHD_INSTALL:-$(dirname "$0")/install-litellm-launchd.sh}"
# Фолбэк для забытого prepare-шага (bookworm, 98e2c660):
# canary-бэкап, если он direct (без proxies). Gateway-бэкап не подходит —
# откат на него оставил бы backend'ы на снятом шлюзе.
CANARY_BAK="${GODPACK_CANARY_BAK:-$(dirname "$SNAP")/godpack.json.bak}"

if [ ! -f "$SNAP" ]; then
  if [ -f "$CANARY_BAK" ] && command -v jq >/dev/null 2>&1 && \
     ! jq -e '(.proxies // {}) | length > 0' "$CANARY_BAK" >/dev/null 2>&1; then
    echo "снимка $SNAP нет — использую direct canary-бэкап $CANARY_BAK" >&2
    SNAP="$CANARY_BAK"
  else
    echo "нет снимка $SNAP (создай scripts/litellm-prepare-direct-rollback.sh до переезда)" >&2
    exit 1
  fi
fi
# P5: снять launchd-агент вместе с plist (иначе KeepAlive вернёт шлюз).
if [ -x "$INSTALL_LAUNCHD" ]; then
  "$INSTALL_LAUNCHD" uninstall >/dev/null 2>&1 || true
fi
# Шага `proxy stop` здесь нет: после bootout state помечен managed_by=launchd
# и Stop корректно откажется; launchd-процесс уже снят uninstall'ом.
if [ -f "$SETTINGS_SNAP" ]; then
  cp -p "$SETTINGS_SNAP" "$SETTINGS"
  chmod 600 "$SETTINGS"
  echo "global settings restored from $SETTINGS_SNAP"
fi
cp -p "$SNAP" "$CFG"
chmod 600 "$CFG"
# рестарт listener'а — через единый владелец launchd-хирургии.
BIN="${GODPACK_BIN:-$HOME/bin/godpack}"
"$BIN" platform ensure-job com.godpack --restart >/dev/null 2>&1 || true
echo "rolled back to direct backends from $SNAP"
