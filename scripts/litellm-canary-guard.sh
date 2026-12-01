#!/bin/bash
# litellm-canary-guard.sh — локальная «мёртвая рука» для live-переезда
# godpack на LiteLLM. Это не GRUB-boot-trial из GPU_SERVER
# (там защищают удалённый ребут); здесь — конфиг-канарейка:
#   snapshot  — снять копию ~/.godpack.json (0600)
#   arm [ttl] — взвести таймер; detached-сторож проверяет health
#   commit    — подтвердить успех (сторож выходит)
#   restore   — немедленно вернуть снимок и restart listener
#   status    — состояние
# Если health падает 3 раза подряд или истекает ttl без commit —
# конфиг восстанавливается и listener перезапускается.
set -euo pipefail

CFG="${GODPACK_CANARY_CONFIG:-$HOME/.godpack.json}"
ROOT="${GODPACK_CANARY_DIR:-$HOME/.godpack-logs/canary-guard}"
BACKUP="$ROOT/godpack.json.bak"
DEADLINE="$ROOT/deadline"
COMMIT="$ROOT/commit"
PIDFILE="$ROOT/guard.pid"
LOG="$ROOT/guard.log"
HEALTH="${GODPACK_CANARY_HEALTH:-http://127.0.0.1:4000/health/liveliness}"
LABEL="${GODPACK_CANARY_LABEL:-com.godpack}"
TTL="${GODPACK_CANARY_TTL:-900}"
NO_RESTART="${GODPACK_CANARY_NO_RESTART:-0}"
SETTINGS="${GODPACK_CLAUDE_SETTINGS:-$HOME/.claude/settings.json}"
SETTINGS_SNAP="${GODPACK_SETTINGS_SNAPSHOT:-$HOME/.godpack-logs/canary-guard/settings.pre-litellm.json}"
LAUNCHCTL="${LAUNCHCTL:-launchctl}"
INSTALL_LAUNCHD="${GODPACK_LAUNCHD_INSTALL:-$(dirname "$0")/install-litellm-launchd.sh}"
LITELLM_LABEL="${GODPACK_LITELLM_LABEL:-com.godpack.litellm}"
mkdir -p "$ROOT"; chmod 700 "$ROOT"

log() { printf '%s %s\n' "$(date '+%Y-%m-%d %H:%M:%S')" "$*" >>"$LOG"; }

restart_listener() {
  if [ "$NO_RESTART" = "1" ]; then
    log "NO_RESTART=1: listener не перезапускаю"
    return 0
  fi
  #: launchd-хирургия — через единый владелец (EnsureJob).
  BIN="${GODPACK_BIN:-$HOME/bin/godpack}"
  if "$BIN" platform ensure-job "$LABEL" --restart >/dev/null 2>&1; then
    log "listener restarted via godpack platform ensure-job $LABEL"
  else
    log "listener restart failed (godpack platform ensure-job $LABEL)"
  fi
}

snapshot() {
  [ -f "$CFG" ] || { echo "нет $CFG" >&2; exit 1; }
  cp -p "$CFG" "$BACKUP"
  chmod 600 "$BACKUP"
  log "snapshot $CFG -> $BACKUP (md5=$(md5 -q "$BACKUP" 2>/dev/null || md5sum "$BACKUP" | awk '{print $1}'))"
  echo "snapshot ready: $BACKUP"
}

arm() {
  [ -f "$BACKUP" ] || { echo "сначала snapshot" >&2; exit 1; }
  ttl="${1:-$TTL}"
  now=$(date +%s)
  echo $((now + ttl)) >"$DEADLINE"
  rm -f "$COMMIT"
  log "armed ttl=${ttl}s deadline=$((now + ttl)) health=$HEALTH"
  if [ -f "$PIDFILE" ] && kill -0 "$(cat "$PIDFILE")" 2>/dev/null; then
    echo "guard already armed (pid $(cat "$PIDFILE"))"
    return 0
  fi
  nohup bash "$0" run >/dev/null 2>&1 &
  echo $! >"$PIDFILE"
  echo "guard armed (pid $!) ttl=${ttl}s"
}

commit() {
  touch "$COMMIT"
  rm -f "$DEADLINE"
  log "commit: canary accepted; backup kept at $BACKUP"
  echo "committed; backup kept at $BACKUP"
}

restore() {
  [ -f "$BACKUP" ] || { echo "нет снимка $BACKUP — restore невозможен" >&2; exit 1; }
  cp -p "$BACKUP" "$CFG"
  chmod 600 "$CFG"
  # P5: если глобальный settings уже смотрел в шлюз — вернуть «до переезда».
  if [ -f "$SETTINGS_SNAP" ]; then
    cp -p "$SETTINGS_SNAP" "$SETTINGS"
    chmod 600 "$SETTINGS"
    log "RESTORE: settings <- $SETTINGS_SNAP"
  fi
  # Мёртвая рука возвращает либо gateway-, либо direct-конфиг.
  # Gateway-снимок: launchd-шлюз обязан остаться (иначе все backend'ы без
  # прокси) — только kickstart агента. Direct-снимок: агент снимаем.
  gateway=0
  if command -v jq >/dev/null 2>&1; then
    if jq -e '(.proxies // {}) | length > 0' "$CFG" >/dev/null 2>&1; then
      gateway=1
    fi
  else
    # Без jq не можем отличить gateway от direct — не снимаем launchd
    # (консервативно: лучше оставить шлюз, чем сломать gateway-конфиг).
    gateway=1
    log "RESTORE: jq не найден — launchd не снимаю"
  fi
  if [ "$gateway" = "1" ]; then
    BIN="${GODPACK_BIN:-$HOME/bin/godpack}"
    # --plist пустой строкой → EnsureJob возьмёт путь по умолчанию.
    "$BIN" platform ensure-job "$LITELLM_LABEL" --restart \
      --plist "${GODPACK_LITELLM_PLIST:-}" >/dev/null 2>&1 || true
    log "RESTORE: gateway config — ensure-job $LITELLM_LABEL (uninstall не нужен)"
  else
    if [ -x "$INSTALL_LAUNCHD" ]; then
      "$INSTALL_LAUNCHD" uninstall >/dev/null 2>&1 || true
      log "RESTORE: direct config — launchd agent uninstalled via $INSTALL_LAUNCHD"
    fi
  fi
  log "RESTORE: $CFG <- $BACKUP"
  restart_listener
  rm -f "$DEADLINE" "$COMMIT"
  echo "restored $CFG"
}

status() {
  echo "config:   $CFG"
  echo "backup:   $BACKUP"
  [ -f "$DEADLINE" ] && echo "deadline: $(date -r "$(cat "$DEADLINE")" 2>/dev/null || cat "$DEADLINE")"
  [ -f "$COMMIT" ] && echo "commit:   yes"
  [ -f "$PIDFILE" ] && echo "guard pid: $(cat "$PIDFILE")" || echo "guard pid: -"
  echo "health:   $(curl -s -m 2 "$HEALTH" 2>/dev/null || echo down)"
}

run_guard() {
  fails=0
  while :; do
    if [ -f "$COMMIT" ]; then
      log "guard: commit found, exiting"
      exit 0
    fi
    now=$(date +%s)
    if [ -f "$DEADLINE" ] && [ "$now" -ge "$(cat "$DEADLINE")" ]; then
      [ -f "$COMMIT" ] && exit 0
      log "guard: deadline expired without commit — rollback"
      restore
      exit 0
    fi
    if curl -fsS -m 2 -o /dev/null "$HEALTH"; then
      fails=0
    else
      fails=$((fails + 1))
      log "guard: health fail #$fails ($HEALTH)"
      if [ "$fails" -ge 3 ]; then
        [ -f "$COMMIT" ] && exit 0
        log "guard: 3 health failures — rollback"
        restore
        exit 0
      fi
    fi
    sleep 10
  done
}

case "${1:-}" in
  snapshot) snapshot ;;
  arm) shift; arm "${1:-}" ;;
  commit) commit ;;
  restore) restore ;;
  status) status ;;
  run) run_guard ;;
  *) echo "usage: $0 snapshot|arm [ttl]|commit|restore|status" >&2; exit 1 ;;
esac
