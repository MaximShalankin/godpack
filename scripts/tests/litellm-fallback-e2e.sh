#!/bin/bash
# litellm-fallback-e2e.sh — scratch e2e fallback/пула LiteLLM.
#
# Сценарий: primary deployment получает 401 от upstream («убитый ключ»),
# router_settings.fallbacks уводит запрос на запасной deployment; метрика
# successful_fallbacks растёт; два deployment одного model_name видны в
# /model/info; живой конфиг, launchd и провайдер-ключи не участвуют.
#
# Требуется: LiteLLM venv (~/.venvs/litellm), curl, python3, prometheus
# callback. Запуск: bash scripts/tests/litellm-fallback-e2e.sh
set -euo pipefail

DIR="$(cd "$(dirname "$0")/../.." && pwd)"
ECHO_PY="$DIR/scripts/litellm-preflight/echo_upstream.py"
LITELLM_BIN="${LITELLM_BIN:-$HOME/.venvs/litellm/bin/litellm}"
MASTER="sk-fallback-e2e-$(openssl rand -hex 8)"
ROOT="$(mktemp -d "${TMPDIR:-/tmp}/litellm-fallback-e2e.XXXXXX")"

ECHO_PID=""
LL_PID=""
cleanup() {
  [ -n "$LL_PID" ] && kill "$LL_PID" 2>/dev/null || true
  [ -n "$ECHO_PID" ] && kill "$ECHO_PID" 2>/dev/null || true
  wait 2>/dev/null || true
  if [ "${KEEP_ROOT:-0}" = "1" ]; then
    echo "kept: $ROOT"
  else
    rm -rf "$ROOT"
  fi
}
trap cleanup EXIT

fail() { echo "FAIL: $*" >&2; echo "--- litellm.log (tail) ---" >&2; tail -40 "$ROOT/litellm.log" 2>/dev/null >&2 || true; exit 1; }

free_port() {
  python3 - <<'PY'
import socket
s = socket.socket()
s.bind(("127.0.0.1", 0))
print(s.getsockname()[1])
s.close()
PY
}

[ -x "$LITELLM_BIN" ] || { echo "SKIP: нет $LITELLM_BIN" >&2; exit 0; }
command -v curl >/dev/null || { echo "SKIP: нет curl" >&2; exit 0; }

PORT="$(free_port)"
ECHO_PORT="$(free_port)"
BASE="http://127.0.0.1:$PORT"
ECHO="http://127.0.0.1:$ECHO_PORT"

# 1. Echo upstream: 401 для model=echo-401, 200 для остальных.
ECHO_LOG="$ROOT/echo.jsonl" ECHO_PORT="$ECHO_PORT" python3 -I "$ECHO_PY" >"$ROOT/echo.log" 2>&1 &
ECHO_PID=$!
for _ in $(seq 1 40); do
  curl -s -m 1 -o /dev/null "$ECHO/v1/models" 2>/dev/null && break
  sleep 0.25
done

# 2. Scratch-конфиг: пул из двух deployment + fallback.
cat >"$ROOT/config.yaml" <<YAML
model_list:
  - model_name: pool-primary
    litellm_params:
      model: openai/echo-401
      api_base: $ECHO
      api_key: sk-dead-key
    model_info:
      supported_endpoints: ["/v1/chat/completions", "/v1/messages"]
      godpack_capabilities: ["text", "tools"]
  - model_name: pool-fallback
    litellm_params:
      model: openai/echo-good
      api_base: $ECHO
      api_key: sk-backup-key
    model_info:
      supported_endpoints: ["/v1/chat/completions", "/v1/messages"]
      godpack_capabilities: ["text", "tools"]
  - model_name: pool-keys
    litellm_params:
      model: openai/echo-401
      api_base: $ECHO
      api_key: sk-pool-dead
    model_info:
      supported_endpoints: ["/v1/chat/completions", "/v1/messages"]
      godpack_capabilities: ["text", "tools"]
  - model_name: pool-keys
    litellm_params:
      model: openai/echo-good
      api_base: $ECHO
      api_key: sk-pool-b
    model_info:
      supported_endpoints: ["/v1/chat/completions", "/v1/messages"]
      godpack_capabilities: ["text", "tools"]

litellm_settings:
  callbacks: ["prometheus"]

general_settings:
  master_key: os.environ/LITELLM_MASTER_KEY

router_settings:
  routing_strategy: simple-shuffle
  num_retries: 1
  retry_after: 1
  timeout: 30
  allowed_fails: 3
  cooldown_time: 30
  fallbacks:
    - pool-primary: [pool-fallback]
YAML
chmod 600 "$ROOT/config.yaml"

# 3. Валидатор принимает scratch-конфиг.
PY="${LITELLM_PYTHON:-$HOME/.venvs/litellm/bin/python}"
[ -x "$PY" ] || PY="python3"
"$PY" "$DIR/scripts/litellm-fallback-validate.py" "$ROOT/config.yaml" >/dev/null || fail "валидатор отверг scratch-конфиг"

# 4. Scratch LiteLLM.
env LITELLM_MASTER_KEY="$MASTER" "$LITELLM_BIN" \
  --config "$ROOT/config.yaml" --host 127.0.0.1 --port "$PORT" \
  >"$ROOT/litellm.log" 2>&1 &
LL_PID=$!
ready=0
for _ in $(seq 1 120); do
  if curl -fsS -m 1 -o /dev/null "$BASE/health/liveliness"; then ready=1; break; fi
  kill -0 "$LL_PID" 2>/dev/null || fail "LiteLLM завершился при старте"
  sleep 0.5
done
[ "$ready" = "1" ] || fail "LiteLLM health не поднялся"

# 5. Запрос к primary: ключ «мёртв» (401), должен сработать fallback.
HTTP="$(curl -sS -m 30 -o "$ROOT/resp.json" -D "$ROOT/resp.hdr" -w '%{http_code}' \
  -X POST "$BASE/v1/messages" \
  -H "Authorization: Bearer $MASTER" \
  -H "anthropic-version: 2023-06-01" \
  -H "content-type: application/json" \
  -d '{"model":"pool-primary","max_tokens":16,"messages":[{"role":"user","content":"hi"}]}')"
[ "$HTTP" = "200" ] || fail "fallback не спас запрос: HTTP $HTTP ($(cat "$ROOT/resp.json" 2>/dev/null))"

attempted="$(awk 'BEGIN{IGNORECASE=1} /^x-litellm-attempted-fallbacks:/ {gsub(/\r/,""); print $2}' "$ROOT/resp.hdr")"
[ -n "$attempted" ] && [ "$attempted" -gt 0 ] || fail "нет заголовка x-litellm-attempted-fallbacks>0 (got '$attempted')"

# 6. Метрика successful_fallbacks: pool-primary → pool-fallback.
metrics="$(curl -sS -m 5 -H "Authorization: Bearer $MASTER" "$BASE/metrics/")"
line="$(printf '%s\n' "$metrics" | grep -E '^litellm_deployment_successful_fallbacks(_total)?\{' | grep 'requested_model="pool-primary"' | grep 'fallback_model="pool-fallback"' || true)"
if [ -z "$line" ]; then
  printf '%s\n' "$metrics" | grep 'fallback' >&2 || true
  fail "нет метрики successful_fallbacks pool-primary→pool-fallback"
fi
value="$(printf '%s' "$line" | awk '{print $NF}')"
awk -v v="$value" 'BEGIN{exit !(v+0 >= 1)}' || fail "successful_fallbacks=$value < 1"

# 7. Пул: два deployment одного model_name.
info="$(curl -sS -m 5 -H "Authorization: Bearer $MASTER" "$BASE/model/info")"
count="$(printf '%s' "$info" | MODEL=pool-keys python3 -c '
import json, os, sys
data = json.load(sys.stdin).get("data", [])
print(sum(1 for d in data if d.get("model_name") == os.environ["MODEL"]))
')"
[ "$count" = "2" ] || fail "pool-keys deployments=$count, want 2"

# 8. Пул: один deployment с мёртвым ключом; router обязан уйти на второй
#    deployment той же model_name (все 20 запросов — 200).
retried=0
for _ in $(seq 1 20); do
  code="$(curl -sS -m 30 -o /dev/null -D "$ROOT/pool.hdr" -w '%{http_code}' \
    -X POST "$BASE/v1/messages" \
    -H "Authorization: Bearer $MASTER" \
    -H "anthropic-version: 2023-06-01" \
    -H "content-type: application/json" \
    -d '{"model":"pool-keys","max_tokens":8,"messages":[{"role":"user","content":"hi"}]}')"
  [ "$code" = "200" ] || fail "pool-keys: HTTP $code при мёртвом ключе одного deployment"
  r="$(awk 'BEGIN{IGNORECASE=1} /^x-litellm-attempted-retries:/ {gsub(/\r/,""); print $2}' "$ROOT/pool.hdr")"
  [ -n "$r" ] && [ "$r" -gt 0 ] && retried=$((retried + 1))
done
[ "$retried" -gt 0 ] || fail "pool-keys: router ни разу не переключился на живой deployment"

echo "PASS: litellm fallback e2e (primary 401 → fallback 200; attempted=$attempted; metric=$value; pool-keys=2; pool-retries=$retried/20)"
