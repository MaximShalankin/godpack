#!/bin/bash
# litellm-fallback-apply.sh — идемпотентно включает fallback/пул в
# LiteLLM-шлюзе: аннотации возможностей в model_info,
# управляемый блок router_settings (fallbacks/retries/cooldown), backup,
# валидация и рестарт launchd.
#
#   scripts/litellm-fallback-apply.sh [--dry-run] [--no-restart] [--no-guard]
#   scripts/litellm-fallback-apply.sh --rollback [--no-restart]
#
# После рестарта launchd-агента health_guard ждёт /health/liveliness
# (GODPACK_LITELLM_HEALTH, таймаут GODPACK_FALLBACK_HEALTH_TIMEOUT=60s);
# не поднялся — dead-hand возвращает backup и рестартует шлюз.
#
# Живой YAML по умолчанию ~/.godpack-services/litellm.yaml; ключи не
# читаются и не печатаются. Backup: <yaml>.bak.fallback-<ts>.
set -euo pipefail

DIR="$(cd "$(dirname "$0")" && pwd)"
YAML_FILE="${LITELLM_YAML:-$HOME/.godpack-services/litellm.yaml}"
VALIDATOR="$DIR/litellm-fallback-validate.py"
LAUNCHCTL="${LAUNCHCTL:-launchctl}"
LITELLM_LABEL="${GODPACK_LITELLM_LABEL:-com.godpack.litellm}"
VISION_MODELS="${GODPACK_VISION_MODELS:-gemini-4-carbon}"
PY="${LITELLM_PYTHON:-$HOME/.venvs/litellm/bin/python}"
[ -x "$PY" ] || PY="python3"

DRY_RUN=0
NO_RESTART=0
ROLLBACK=0
NO_GUARD=0
for arg in "$@"; do
  case "$arg" in
    --dry-run) DRY_RUN=1 ;;
    --no-restart) NO_RESTART=1 ;;
    --rollback) ROLLBACK=1 ;;
    --no-guard) NO_GUARD=1 ;;
    *) echo "usage: $0 [--dry-run|--rollback] [--no-restart] [--no-guard]" >&2; exit 2 ;;
  esac
done

[ -f "$YAML_FILE" ] || { echo "нет $YAML_FILE" >&2; exit 2; }

CFG="${GODPACK_CONFIG:-$HOME/.godpack.json}"
HEALTH_URL="${GODPACK_LITELLM_HEALTH:-}"
if [ -z "$HEALTH_URL" ] && [ -f "$CFG" ]; then
  HEALTH_URL="$(CFG="$CFG" python3 - <<'PY' 2>/dev/null || true
import json, os
try:
    cfg = json.load(open(os.environ["CFG"], encoding="utf-8"))
except Exception:
    raise SystemExit(0)
print(((cfg.get("proxies", {}).get("litellm", {}) or {}).get("health_url") or "").strip())
PY
)"
fi
HEALTH_URL="${HEALTH_URL:-http://127.0.0.1:4000/health/liveliness}"
HEALTH_TIMEOUT="${GODPACK_FALLBACK_HEALTH_TIMEOUT:-60}"

restarted=0
restart_litellm() {
  if [ "$NO_RESTART" = "1" ]; then
    echo "NO_RESTART: перезапустите LiteLLM вручную"
    return 0
  fi
  #: launchd-хирургия — через единый владелец (EnsureJob).
  BIN="${GODPACK_BIN:-$HOME/bin/godpack}"
  "$BIN" platform ensure-job "$LITELLM_LABEL" --restart
  restarted=1
  echo "LiteLLM restarted via launchd ($LITELLM_LABEL)"
}

# health_guard — dead-hand для YAML: если после рестарта шлюз не поднялся
# (битый конфиг), вернуть backup и рестартовать. Только если реально
# перезапускали launchd-агент.
health_guard() {
  local backup="$1"
  [ "$restarted" = "1" ] || return 0
  [ "$NO_GUARD" = "1" ] && { echo "NO_GUARD: health-проверка пропущена"; return 0; }
  local n=$((HEALTH_TIMEOUT * 2))
  for _ in $(seq 1 "$n"); do
    if curl -fsS -m 1 -o /dev/null "$HEALTH_URL" 2>/dev/null; then
      echo "health ok: $HEALTH_URL"
      return 0
    fi
    sleep 0.5
  done
  echo "ERROR: шлюз не поднялся за ${HEALTH_TIMEOUT}s — dead-hand rollback $HEALTH_URL" >&2
  cp -p "$backup" "$YAML_FILE"
  chmod 600 "$YAML_FILE"
  "$BIN" platform ensure-job "$LITELLM_LABEL" --restart >/dev/null 2>&1 || true
  return 1
}

if [ "$ROLLBACK" = "1" ]; then
  latest="$(ls -1t "$YAML_FILE".bak.fallback-* 2>/dev/null | head -1 || true)"
  [ -n "$latest" ] || { echo "нет backup'ов $YAML_FILE.bak.fallback-*" >&2; exit 1; }
  "$PY" "$VALIDATOR" "$latest" -q || { echo "backup не прошёл валидацию — откат отменён" >&2; exit 1; }
  cp -p "$latest" "$YAML_FILE"
  chmod 600 "$YAML_FILE"
  echo "rollback: $YAML_FILE <- $latest"
  restart_litellm
  exit 0
fi

TS="$(date +%Y%m%d-%H%M%S)"
BACKUP="$YAML_FILE.bak.fallback-$TS"
TMP="$(mktemp "${TMPDIR:-/tmp}/litellm-fallback.XXXXXX")"
trap 'rm -f "$TMP"' EXIT

YAML_FILE="$YAML_FILE" VISION_MODELS="$VISION_MODELS" "$PY" - "$YAML_FILE" "$TMP" <<'PY'
import os, re, sys

src, dst = sys.argv[1], sys.argv[2]
vision = {m.strip() for m in os.environ.get("VISION_MODELS", "").split(",") if m.strip()}
text = open(src, encoding="utf-8").read()
lines = text.splitlines()

BLOCK = """# >>> godpack fallback — managed by scripts/litellm-fallback-apply.sh
router_settings:
  routing_strategy: simple-shuffle
  num_retries: 1
  retry_after: 1
  timeout: 600
  allowed_fails: 3
  cooldown_time: 60
  fallbacks:
    - k3: [glm-5.1, deepseek-flash]
    - kimi-k2.6: [glm-5.1, deepseek-flash]
    - glm-5.1: [deepseek-flash]
    - glm-4.7-flash: [deepseek-flash]
    - qwen3.7-plus: [glm-5.1, deepseek-flash]
    - qwen/qwen3.8-27b: [glm-5.1, deepseek-flash]
    - qwen38-nvfp4: [glm-5.1, deepseek-flash]
# <<< godpack fallback
"""

dep_re = re.compile(r"^  - model_name:\s*(\S.*?)\s*$")
start_re = re.compile(r"^  - ")
top_re = re.compile(r"^\S")

def caps_for(model):
    caps = ["text", "tools"]
    if model in vision:
        caps.append("vision")
    return "[" + ", ".join('"%s"' % c for c in caps) + "]"

# --- 1. godpack_capabilities в каждый deployment -------------------------
out = []
i = 0
n = len(lines)
while i < n:
    line = lines[i]
    m = dep_re.match(line)
    if not m:
        out.append(line)
        i += 1
        continue
    model = m.group(1)
    # границы блока deployment
    j = i + 1
    while j < n and not start_re.match(lines[j]) and not top_re.match(lines[j]):
        j += 1
    block = lines[i:j]
    already = any("godpack_capabilities" in l for l in block)
    info_idx = next((k for k, l in enumerate(block) if re.match(r"^    model_info:\s*$", l)), None)
    if already:
        out.extend(block)
    elif info_idx is not None:
        out.extend(block[: info_idx + 1])
        out.append("      godpack_capabilities: " + caps_for(model))
        out.extend(block[info_idx + 1 :])
    else:
        tail = []
        while block and not block[-1].strip():
            tail.insert(0, block.pop())
        out.extend(block)
        out.append("    model_info:")
        out.append("      godpack_capabilities: " + caps_for(model))
        out.extend(tail)
    i = j

text = "\n".join(out) + ("\n" if text.endswith("\n") else "")

# --- 2. управляемый блок router_settings --------------------------------
start_marker = "# >>> godpack fallback"
end_marker = "# <<< godpack fallback"
if start_marker in text and end_marker in text:
    a = text.index(start_marker)
    b = text.index(end_marker) + len(end_marker)
    if text[b:b + 1] == "\n":
        b += 1
    text = text[:a] + BLOCK + text[b:]
elif re.search(r"^router_settings:", text, re.M):
    sys.stderr.write("ERROR: в YAML уже есть router_settings вне управляемого блока — "
        "вмержите fallbacks вручную или удалите ключ\n"
    )
    sys.exit(1)
else:
    idxs = [text.find("\n" + k) for k in ("litellm_settings:", "general_settings:")]
    idxs = [x for x in idxs if x >= 0]
    if idxs:
        at = min(idxs) + 1
        text = text[:at] + BLOCK + "\n" + text[at:]
    else:
        text = text.rstrip() + "\n\n" + BLOCK

open(dst, "w", encoding="utf-8").write(text)
PY

if [ "$DRY_RUN" = "1" ]; then
  "$PY" "$VALIDATOR" "$TMP"
  echo "dry-run: изменения не применены (tmp $TMP)"
  exit 0
fi

if cmp -s "$TMP" "$YAML_FILE"; then
  "$PY" "$VALIDATOR" "$YAML_FILE"
  echo "без изменений: fallback-конфиг уже актуален"
  exit 0
fi

cp -p "$YAML_FILE" "$BACKUP"
chmod 600 "$BACKUP"
if ! "$PY" "$VALIDATOR" "$TMP"; then
  echo "валидация не прошла — $YAML_FILE не изменён (backup $BACKUP)" >&2
  exit 1
fi
cp "$TMP" "$YAML_FILE"
chmod 600 "$YAML_FILE"
echo "applied: $YAML_FILE (backup $BACKUP)"
restart_litellm
health_guard "$BACKUP" || exit 1
