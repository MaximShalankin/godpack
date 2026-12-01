#!/bin/bash
# litellm-pool-add.sh — добавить duplicate deployment с тем же model_name
# для второго ключа провайдера: LiteLLM распределяет запросы
# между deployment'ами пула, ключ одного можно отозвать без простоя.
#
#   scripts/litellm-pool-add.sh --model k3 --key-env KIMI_API_KEY_2
#   [--dry-run] [--no-restart]
#
# Второй ключ должен лежать в ~/.godpack.json -> proxies.litellm.env;
# значение не читается в вывод и не печатается.
set -euo pipefail

DIR="$(cd "$(dirname "$0")" && pwd)"
YAML_FILE="${LITELLM_YAML:-$HOME/.godpack-services/litellm.yaml}"
CFG="${GODPACK_CONFIG:-$HOME/.godpack.json}"
VALIDATOR="$DIR/litellm-fallback-validate.py"
LAUNCHCTL="${LAUNCHCTL:-launchctl}"
LITELLM_LABEL="${GODPACK_LITELLM_LABEL:-com.godpack.litellm}"
PY="${LITELLM_PYTHON:-$HOME/.venvs/litellm/bin/python}"
[ -x "$PY" ] || PY="python3"

MODEL=""
KEY_ENV=""
DRY_RUN=0
NO_RESTART=0
while [ $# -gt 0 ]; do
  case "$1" in
    --model) MODEL="${2:-}"; shift 2 ;;
    --key-env) KEY_ENV="${2:-}"; shift 2 ;;
    --dry-run) DRY_RUN=1; shift ;;
    --no-restart) NO_RESTART=1; shift ;;
    *) echo "usage: $0 --model <model_name> --key-env <ENV> [--dry-run] [--no-restart]" >&2; exit 2 ;;
  esac
done
[ -n "$MODEL" ] && [ -n "$KEY_ENV" ] || { echo "нужны --model и --key-env" >&2; exit 2; }
[ -f "$YAML_FILE" ] || { echo "нет $YAML_FILE" >&2; exit 2; }
[ -f "$CFG" ] || { echo "нет $CFG" >&2; exit 2; }

# Ключ обязан быть в proxies.litellm.env (проверяем наличие, не печатаем).
if ! CFG="$CFG" KEY_ENV="$KEY_ENV" python3 - <<'PY'
import json, os, sys
cfg = json.load(open(os.environ["CFG"], encoding="utf-8"))
env = (cfg.get("proxies", {}).get("litellm", {}) or {}).get("env") or {}
v = env.get(os.environ["KEY_ENV"], "")
sys.exit(0 if str(v).strip() else 1)
PY
then
  echo "ERROR: $KEY_ENV не задан в $CFG -> proxies.litellm.env" >&2
  exit 1
fi

restart_litellm() {
  if [ "$NO_RESTART" = "1" ]; then
    echo "NO_RESTART: перезапустите LiteLLM вручную"
    return 0
  fi
  #: launchd-хирургия — через единый владелец (EnsureJob).
  BIN="${GODPACK_BIN:-$HOME/bin/godpack}"
  "$BIN" platform ensure-job "$LITELLM_LABEL" --restart
  echo "LiteLLM restarted via launchd ($LITELLM_LABEL)"
}

TS="$(date +%Y%m%d-%H%M%S)"
BACKUP="$YAML_FILE.bak.pool-$TS"
TMP="$(mktemp "${TMPDIR:-/tmp}/litellm-pool.XXXXXX")"
trap 'rm -f "$TMP"' EXIT

MODEL="$MODEL" KEY_ENV="$KEY_ENV" "$PY" - "$YAML_FILE" "$TMP" <<'PY'
import os, re, sys

src, dst = sys.argv[1], sys.argv[2]
model = os.environ["MODEL"]
key_env = os.environ["KEY_ENV"]
ref = "os.environ/" + key_env
lines = open(src, encoding="utf-8").read().splitlines()

dep_re = re.compile(r"^  - model_name:\s*(\S.*?)\s*$")
start_re = re.compile(r"^  - ")
top_re = re.compile(r"^\S")

# Есть ли уже deployment этой модели с нужным ключом (идемпотентность).
existing = False
ii = 0
n = len(lines)
while ii < n:
    mm = dep_re.match(lines[ii])
    if not mm:
        ii += 1
        continue
    jj = ii + 1
    while jj < n and not start_re.match(lines[jj]) and not top_re.match(lines[jj]):
        jj += 1
    if mm.group(1) == model and ref in "\n".join(lines[ii:jj]):
        existing = True
        break
    ii = jj

if existing:
    sys.stderr.write("noop: deployment %r с ключом %s уже есть\n" % (model, key_env))
    open(dst, "w", encoding="utf-8").write("\n".join(lines) + "\n")
    sys.exit(0)

out = []
dup_done = False
changed = False
i = 0
while i < n:
    m = dep_re.match(lines[i])
    if not m:
        out.append(lines[i])
        i += 1
        continue
    j = i + 1
    while j < n and not start_re.match(lines[j]) and not top_re.match(lines[j]):
        j += 1
    block = lines[i:j]
    out.extend(block)
    name = m.group(1)
    if name != model:
        i = j
        continue
    body = "\n".join(block)
    if ref in body:
        # уже есть deployment с этим ключом — идемпотентный no-op
        i = j
        continue
    key_lines = [k for k, l in enumerate(block) if re.match(r"^      api_key:\s*os\.environ/", l)]
    if not key_lines:
        sys.stderr.write("ERROR: у deployment %r нет api_key: os.environ/... — пул невозможен\n" % model)
        sys.exit(1)
    dup = list(block)
    dup[key_lines[0]] = "      api_key: " + ref
    out.append("  # key pool: дубль deployment с другим ключом")
    out.extend(dup)
    dup_done = True
    changed = True
    i = j

if not any(dep_re.match(l) and dep_re.match(l).group(1) == model for l in lines):
    sys.stderr.write("ERROR: model_name %r отсутствует в %s\n" % (model, src))
    sys.exit(1)
if not dup_done:
    sys.stderr.write("noop: deployment %r с ключом %s уже есть\n" % (model, key_env))
if changed:
    open(dst, "w", encoding="utf-8").write("\n".join(out) + "\n")
else:
    open(dst, "w", encoding="utf-8").write("\n".join(lines) + "\n")
PY

if [ "$DRY_RUN" = "1" ]; then
  "$PY" "$VALIDATOR" "$TMP"
  echo "dry-run: $MODEL + $KEY_ENV (изменения не применены)"
  exit 0
fi

if cmp -s "$TMP" "$YAML_FILE"; then
  echo "без изменений: пул $MODEL/$KEY_ENV уже настроен"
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
echo "applied: $MODEL получил второй deployment с $KEY_ENV (backup $BACKUP)"
restart_litellm
