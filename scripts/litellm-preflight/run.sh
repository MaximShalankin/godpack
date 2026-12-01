#!/usr/bin/env bash
# LiteLLM preflight harness. Never prints secrets.
#   ./scripts/litellm-preflight/run.sh start|stop|status|clean
# Keys are read from ~/.godpack.json and ~/.claude/settings.json; the
# scratch proxy listens on 127.0.0.1:4010, echo upstream on 127.0.0.1:4020.
set -euo pipefail

DIR="$(cd "$(dirname "$0")" && pwd)"
ROOT="${GODPACK_PREFLIGHT_DIR:-${TMPDIR:-/tmp}/godpack-litellm-preflight}"
mkdir -p "$ROOT"
CFG="${LITELLM_PREFLIGHT_CONFIG:-$ROOT/config.yaml}"
MASTER_FILE="$ROOT/master.key"
ECHO_LOG="$ROOT/echo-upstream.jsonl"
GODPACK_JSON="${GODPACK_JSON:-$HOME/.godpack.json}"
GLOBAL_SETTINGS="${GLOBAL_SETTINGS:-$HOME/.claude/settings.json}"
LITELLM_BIN="${LITELLM_BIN:-$HOME/.venvs/litellm/bin/litellm}"
PYTHON_BIN="${PYTHON_BIN:-python3}"
PORT="${LITELLM_PORT:-4010}"
ECHO_PORT="${ECHO_PORT:-4020}"

need() { command -v "$1" >/dev/null 2>&1 || { echo "missing $1" >&2; exit 1; }; }
need jq
need curl

key_for() {
  # $1 = proxies.litellm.env key, $2 = backend name. Gateway first; direct fallback.
  local v
  v="$(jq -r --arg k "$1" '.proxies.litellm.env[$k] // empty' "$GODPACK_JSON" 2>/dev/null || true)"
  if [ -z "$v" ]; then
    v="$(jq -r --arg b "$2" '.backends[$b].ANTHROPIC_AUTH_TOKEN // empty' "$GODPACK_JSON" 2>/dev/null || true)"
  fi
  printf '%s' "$v"
}

load_keys() {
  # Values are never echoed. After P5 provider keys live in proxies.env;
  # backend tokens are LiteLLM master keys, so they are only a direct fallback.
  export DS_API_KEY KIMI_API_KEY QWEN_API_KEY LMSTUDIO_API_KEY GPU_API_KEY GLM_API_KEY ECHO_KEY
  DS_API_KEY="$(key_for DS_API_KEY ds)"
  KIMI_API_KEY="$(key_for KIMI_API_KEY kimi)"
  QWEN_API_KEY="$(key_for QWEN_API_KEY qwen)"
  LMSTUDIO_API_KEY="$(key_for LMSTUDIO_API_KEY lmstudio)"
  GPU_API_KEY="$(key_for GPU_API_KEY gpu)"
  GLM_API_KEY="$(key_for GLM_API_KEY glm)"
  if [ -z "$GLM_API_KEY" ] && [ -f "$GLOBAL_SETTINGS" ]; then
    GLM_API_KEY="$(jq -r '.env.ANTHROPIC_AUTH_TOKEN // empty' "$GLOBAL_SETTINGS")"
  fi
  ECHO_KEY="sk-echo-upstream"
}

master_key() {
  if [ ! -s "$MASTER_FILE" ]; then
    printf 'sk-preflight-%s' "$(openssl rand -hex 12)" >"$MASTER_FILE"
    chmod 600 "$MASTER_FILE"
  fi
  export LITELLM_MASTER_KEY="$(cat "$MASTER_FILE")"
}

wait_http() {
  local url="$1" n="${2:-60}"
  for _ in $(seq 1 "$n"); do
    if curl -s -m 1 -o /dev/null "$url"; then return 0; fi
    sleep 1
  done
  return 1
}

start() {
  load_keys
  master_key
  [ -f "$CFG" ] || cp "$DIR/config.example.yaml" "$CFG"
  if curl -s -m 1 -o /dev/null "http://127.0.0.1:${ECHO_PORT}/v1/models"; then
    echo "echo upstream already on :${ECHO_PORT}" >&2
  else
    ECHO_LOG="$ECHO_LOG" ECHO_PORT="$ECHO_PORT" \
      nohup "$PYTHON_BIN" -I "$DIR/echo_upstream.py" >"$ROOT/echo.log" 2>&1 &
    echo $! >"$ROOT/echo.pid"
  fi
  if curl -s -m 1 -o /dev/null "http://127.0.0.1:${PORT}/health/liveliness"; then
    echo "litellm already on :${PORT}" >&2
  else
    nohup "$LITELLM_BIN" --config "$CFG" --host 127.0.0.1 --port "$PORT" \
      >"$ROOT/litellm.log" 2>&1 &
    echo $! >"$ROOT/litellm.pid"
  fi
  if ! wait_http "http://127.0.0.1:${PORT}/health/liveliness" 60; then
    echo "litellm health timeout; see $ROOT/litellm.log" >&2
    exit 1
  fi
  echo "litellm on 127.0.0.1:${PORT}; echo on 127.0.0.1:${ECHO_PORT}"
  echo "master: $MASTER_FILE (0600); provider keys are only in process env"
}

stop() {
  for pidf in "$ROOT/litellm.pid" "$ROOT/echo.pid"; do
    if [ -f "$pidf" ]; then
      kill "$(cat "$pidf")" 2>/dev/null || true
      rm -f "$pidf"
    fi
  done
  for _ in $(seq 1 30); do
    if ! lsof -nP -iTCP:"$PORT" -sTCP:LISTEN >/dev/null 2>&1 \
      && ! lsof -nP -iTCP:"$ECHO_PORT" -sTCP:LISTEN >/dev/null 2>&1; then
      break
    fi
    sleep 0.5
  done
  echo "stopped (state/logs kept in $ROOT)"
}

status() {
  master_key
  echo -n "liveliness: "
  curl -s -m 2 "http://127.0.0.1:${PORT}/health/liveliness" || true
  echo
  echo -n "models: "
  curl -s -m 5 -H "Authorization: Bearer ${LITELLM_MASTER_KEY}" \
    "http://127.0.0.1:${PORT}/v1/models" | jq -c '[.data[].id]' || true
}

clean() {
  stop
  rm -f "$MASTER_FILE" "$ECHO_LOG" "$ROOT/litellm.log" "$ROOT/echo.log"
  echo "preflight state removed"
}

case "${1:-}" in
  start) start ;;
  stop) stop ;;
  status) status ;;
  clean) clean ;;
  *) echo "usage: $0 start|stop|status|clean" >&2; exit 1 ;;
esac
