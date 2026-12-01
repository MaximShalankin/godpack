#!/bin/bash
# litellm-fallback-validate.sh — фикстурные тесты валидатора и
# apply/rollback. Живой конфиг не трогается.
set -euo pipefail

DIR="$(cd "$(dirname "$0")/../.." && pwd)"
FIX="$DIR/scripts/tests/fixtures/litellm-fallback"
VALIDATOR="$DIR/scripts/litellm-fallback-validate.py"
APPLY="$DIR/scripts/litellm-fallback-apply.sh"
PY="${LITELLM_PYTHON:-$HOME/.venvs/litellm/bin/python}"
[ -x "$PY" ] || PY="python3"
if ! "$PY" -c 'import yaml' >/dev/null 2>&1; then
  echo "SKIP: нет PyYAML (задайте LITELLM_PYTHON с yaml)" >&2
  exit 0
fi

pass=0
fail=0
check_ok() {
  local name="$1" file="$2"
  if out="$("$PY" "$VALIDATOR" "$file" 2>&1)"; then
    echo "PASS: $name ($out)"
    pass=$((pass + 1))
  else
    echo "FAIL: $name — валидатор отверг валидный конфиг: $out" >&2
    fail=$((fail + 1))
  fi
}
check_bad() {
  local name="$1" file="$2" want="$3"
  if out="$("$PY" "$VALIDATOR" "$file" 2>&1)"; then
    echo "FAIL: $name — валидатор пропустил плохой конфиг" >&2
    fail=$((fail + 1))
    return
  fi
  if ! printf '%s' "$out" | grep -q "$want"; then
    echo "FAIL: $name — нет ожидаемого текста '$want' в: $out" >&2
    fail=$((fail + 1))
    return
  fi
  echo "PASS: $name"
  pass=$((pass + 1))
}

check_ok "good-pool" "$FIX/good-pool.yaml"
check_bad "vision-mismatch" "$FIX/bad-vision.yaml" "понижает возможности"
check_bad "cycle" "$FIX/bad-cycle.yaml" "цикл"
check_bad "pool-caps" "$FIX/bad-pool-caps.yaml" "разные"
check_bad "missing-target" "$FIX/bad-missing-target.yaml" "отсутствует"

# apply → idempotency → rollback на scratch-копии.
SCRATCH="$(mktemp -d "${TMPDIR:-/tmp}/litellm-fallback-test.XXXXXX")"
trap 'rm -rf "$SCRATCH"' EXIT
cp "$FIX/base-no-fallback.yaml" "$SCRATCH/litellm.yaml"
cp "$SCRATCH/litellm.yaml" "$SCRATCH/orig.yaml"
if out="$(LITELLM_YAML="$SCRATCH/litellm.yaml" "$APPLY" --no-restart 2>&1)"; then
  echo "PASS: apply ($(printf '%s' "$out" | head -1))"
  pass=$((pass + 1))
else
  echo "FAIL: apply: $out" >&2
  fail=$((fail + 1))
fi
if grep -q '^router_settings:' "$SCRATCH/litellm.yaml" && grep -q 'godpack_capabilities: \["text", "tools", "vision"\]' "$SCRATCH/litellm.yaml"; then
  echo "PASS: apply — router_settings + vision-аннотация на месте"
  pass=$((pass + 1))
else
  echo "FAIL: apply — нет router_settings/vision-аннотации" >&2
  fail=$((fail + 1))
fi
if out="$(LITELLM_YAML="$SCRATCH/litellm.yaml" "$APPLY" --no-restart 2>&1)" && printf '%s' "$out" | grep -q "без изменений"; then
  echo "PASS: apply идемпотентен"
  pass=$((pass + 1))
else
  echo "FAIL: apply не идемпотентен: $out" >&2
  fail=$((fail + 1))
fi
if LITELLM_YAML="$SCRATCH/litellm.yaml" "$APPLY" --rollback --no-restart >/dev/null 2>&1 \
  && cmp -s "$SCRATCH/orig.yaml" "$SCRATCH/litellm.yaml"; then
  echo "PASS: rollback восстановил YAML байт-в-байт"
  pass=$((pass + 1))
else
  echo "FAIL: rollback не восстановил YAML" >&2
  fail=$((fail + 1))
fi

# pool-add: второй ключ → duplicate deployment; повтор — no-op.
POOL="$DIR/scripts/litellm-pool-add.sh"
cp "$FIX/base-no-fallback.yaml" "$SCRATCH/pool.yaml"
printf '%s' '{"proxies":{"litellm":{"env":{"LITELLM_MASTER_KEY":"sk-x","KIMI_API_KEY_2":"fake-second"}}}}' \
  >"$SCRATCH/godpack.pool.json"
if GODPACK_CONFIG="$SCRATCH/godpack.pool.json" LITELLM_YAML="$SCRATCH/pool.yaml" \
  "$POOL" --model k3 --key-env KIMI_API_KEY_2 --no-restart >/dev/null 2>&1 \
  && [ "$(grep -c '^  - model_name: k3' "$SCRATCH/pool.yaml")" = "2" ]; then
  echo "PASS: pool-add создал duplicate deployment"
  pass=$((pass + 1))
else
  echo "FAIL: pool-add не создал duplicate deployment" >&2
  fail=$((fail + 1))
fi
POOL_MD5="$(md5 -q "$SCRATCH/pool.yaml" 2>/dev/null || md5sum "$SCRATCH/pool.yaml" | awk '{print $1}')"
if out="$(GODPACK_CONFIG="$SCRATCH/godpack.pool.json" LITELLM_YAML="$SCRATCH/pool.yaml" \
  "$POOL" --model k3 --key-env KIMI_API_KEY_2 --no-restart 2>&1)" \
  && printf '%s' "$out" | grep -q "без изменений" \
  && [ "$(md5 -q "$SCRATCH/pool.yaml" 2>/dev/null || md5sum "$SCRATCH/pool.yaml" | awk '{print $1}')" = "$POOL_MD5" ]; then
  echo "PASS: pool-add идемпотентен"
  pass=$((pass + 1))
else
  echo "FAIL: pool-add не идемпотентен: $out" >&2
  fail=$((fail + 1))
fi

echo "RESULT: pass=$pass fail=$fail"
[ "$fail" -eq 0 ]
