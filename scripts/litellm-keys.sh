#!/bin/bash
# litellm-keys.sh — виртуальные ключи LiteLLM per-backend.
#
# Заменяет общий master key в backends.<name>.ANTHROPIC_AUTH_TOKEN на
# виртуальный ключ с allowlist моделей этого backend'а: агент в контейнере
# с filtered config больше не может жечь квоту чужих провайдеров.
#
#   scripts/litellm-keys.sh generate <backend|--all> [--strict] [--dry-run]
#   scripts/litellm-keys.sh list
#   scripts/litellm-keys.sh revoke <backend|--all> [--dry-run]
#   scripts/litellm-keys.sh migrate [--dry-run]
#   scripts/litellm-keys.sh migrate --rollback [--dry-run]
#
# Allowlist backend'а = значения его ANTHROPIC_*MODEL*/SUBAGENT_MODEL env
# (суффикс "[1m]" и т.п. отрезается), пересечённые с model_list шлюза.
# По умолчанию добавляются fallback-цели из router_settings (иначе
# fallback'и для scoped-ключа молча откажут 403); --strict —
# только свои модели. Backend'и с ANTHROPIC_BASE_URL не на этот шлюз
# (напр. omlx → :8001) пропускаются — им ключ не нужен.
#
# Идемпотентность: alias = godpack-backend-<name>. Alias есть + ключ в
# state + модели совпадают → no-op. Alias есть, ключа нет (state утерян;
# LiteLLM значение ключа не отдаёт — token хэширован) → revoke+regenerate.
#
# State (сгенерированные ключи): $LITELLM_STATE
#   (по умолчанию ~/.godpack-services/litellm-keys.json, 0600) — источник
#   для migrate. Секреты в вывод не печатаются (только префикс).
#
# Env-оверрайды: GODPACK_CONFIG, LITELLM_YAML, LITELLM_URL, LITELLM_STATE,
# LITELLM_MASTER_KEY, LITELLM_PYTHON.
set -euo pipefail

CFG="${GODPACK_CONFIG:-$HOME/.godpack.json}"
YAML_FILE="${LITELLM_YAML:-$HOME/.godpack-services/litellm.yaml}"
STATE="${LITELLM_STATE:-$HOME/.godpack-services/litellm-keys.json}"
PY="${LITELLM_PYTHON:-$HOME/.venvs/litellm/bin/python}"
[ -x "$PY" ] || PY="python3"

ALIAS_PREFIX="godpack-backend-"

# (аудит beta r3 L-1): виртуальные ключи — только
# инференс-роуты. Зеркалирует squid gateway_paths (^/v1/); управляющая
# поверхность (/key*, /model*, /ui, /sso) ключу недоступна даже в обход
# прокси. Меняется синхронно с egress_policy.go. Отсортирован — ensure
# сравнивает с remote (sorted) строкой.
ALLOWED_ROUTES='["/v1/chat/completions","/v1/embeddings","/v1/messages","/v1/messages/count_tokens","/v1/models"]'

die() { echo "ERROR: $*" >&2; exit 1; }

[ -f "$CFG" ] || die "нет $CFG"
[ -f "$YAML_FILE" ] || die "нет $YAML_FILE"

# URL шлюза: из LITELLM_URL или health_url конфига (обрезаем path).
GATEWAY_URL="${LITELLM_URL:-}"
if [ -z "$GATEWAY_URL" ]; then
  GATEWAY_URL="$(CFG="$CFG" python3 - <<'PY'
import json, os
cfg = json.load(open(os.environ["CFG"], encoding="utf-8"))
h = ((cfg.get("proxies", {}).get("litellm", {}) or {}).get("health_url") or "").strip()
print(h.split("/health")[0] if h else "")
PY
)"
fi
GATEWAY_URL="${GATEWAY_URL:-http://127.0.0.1:4000}"

MASTER_KEY="${LITELLM_MASTER_KEY:-}"
if [ -z "$MASTER_KEY" ]; then
  MASTER_KEY="$(CFG="$CFG" python3 - <<'PY'
import json, os
cfg = json.load(open(os.environ["CFG"], encoding="utf-8"))
print(((cfg.get("proxies", {}).get("litellm", {}) or {}).get("env", {}) or {}).get("LITELLM_MASTER_KEY", ""))
PY
)"
fi
[ -n "$MASTER_KEY" ] || die "LITELLM_MASTER_KEY не найден (env или proxies.litellm.env в $CFG)"

# backend_models <backend> — allowlist моделей (строка JSON-массива).
# $1 = backend, $2 = "strict"|"with-fallbacks".
backend_models() {
  CFG="$CFG" YAML_FILE="$YAML_FILE" GATEWAY_URL="$GATEWAY_URL" "$PY" - "$1" "$2" <<'PY'
import json, os, re, sys
import yaml

backend, mode = sys.argv[1], sys.argv[2]
cfg = json.load(open(os.environ["CFG"], encoding="utf-8"))
gw = os.environ["GATEWAY_URL"].rstrip("/")
gw_hostport = gw.split("://", 1)[-1]

b = (cfg.get("backends", {}) or {}).get(backend)
if b is None:
    sys.stderr.write(f"нет backend'а {backend}\n")
    sys.exit(1)
base = (b.get("ANTHROPIC_BASE_URL") or "").rstrip("/")
if base.split("://", 1)[-1] != gw_hostport:
    # Backend ходит не через этот шлюз — ключ не нужен.
    print(json.dumps({"skip": True, "models": []}))
    sys.exit(0)

MODEL_KEYS = ("ANTHROPIC_MODEL",
    "ANTHROPIC_DEFAULT_HAIKU_MODEL",
    "ANTHROPIC_DEFAULT_SONNET_MODEL",
    "ANTHROPIC_DEFAULT_OPUS_MODEL",
    "ANTHROPIC_SMALL_FAST_MODEL",
    "CLAUDE_CODE_SUBAGENT_MODEL",
)
models = set()
for k in MODEL_KEYS:
    v = (b.get(k) or "").strip()
    if v:
        models.add(re.sub(r"\[.*\]$", "", v))

y = yaml.safe_load(open(os.environ["YAML_FILE"], encoding="utf-8"))
known = {d.get("model_name") for d in (y.get("model_list") or [])}
unknown = sorted(m for m in models if m not in known)
if unknown:
    sys.stderr.write(f"WARNING: backend {backend}: модели не в model_list шлюза: {unknown}\n")
models &= known

if mode != "strict":
    fb = {}
    for item in ((y.get("router_settings") or {}).get("fallbacks") or []):
        for src, dsts in item.items():
            fb.setdefault(src, set()).update(dsts or [])
    # Замыкание fallback-цепочки (k3 → glm-5.1 → deepseek-flash).
    frontier = list(models)
    while frontier:
        cur = frontier.pop()
        for tgt in fb.get(cur, ()):
            if tgt in known and tgt not in models:
                models.add(tgt)
                frontier.append(tgt)

print(json.dumps({"skip": False, "models": sorted(models)}))
PY
}

# gateway_bound_backends — имена backend'ов, привязанных к этому шлюзу.
gateway_bound_backends() {
  CFG="$CFG" GATEWAY_URL="$GATEWAY_URL" python3 - <<'PY'
import json, os
cfg = json.load(open(os.environ["CFG"], encoding="utf-8"))
gw = os.environ["GATEWAY_URL"].rstrip("/").split("://", 1)[-1]
for name, b in sorted((cfg.get("backends", {}) or {}).items()):
    base = ((b or {}).get("ANTHROPIC_BASE_URL") or "").rstrip("/")
    if base.split("://", 1)[-1] == gw:
        print(name)
PY
}

gw_api() { # $1=METHOD $2=PATH $3=[json-body]
  local args=(-fsS -X "$1" -H "Authorization: Bearer $MASTER_KEY" -H "Content-Type: application/json")
  [ -n "${3:-}" ] && args+=(-d "$3")
  curl "${args[@]}" "$GATEWAY_URL$2"
}

# remote_key_info <alias> — JSON {"found":bool,"token":..,"models":[..],"routes":[..]}
remote_key_info() {
  gw_api GET "/key/list?key_alias=$1&return_full_object=true" | python3 -c '
import json, sys
d = json.load(sys.stdin)
for k in d.get("keys", []):
    if isinstance(k, dict):
        print(json.dumps({"found": True, "token": k.get("token", ""),
                          "models": sorted(k.get("models") or []),
                          "routes": sorted(k.get("allowed_routes") or [])}))
        break
else:
    print(json.dumps({"found": False}))
'
}

state_read() { # $1=backend → key или пусто
  [ -f "$STATE" ] || return 0
  STATE="$STATE" python3 - "$1" <<'PY'
import json, os, sys
try:
    st = json.load(open(os.environ["STATE"], encoding="utf-8"))
except Exception:
    sys.exit(0)
print(((st.get("backends", {}) or {}).get(sys.argv[1], {}) or {}).get("key", ""))
PY
}

state_write() { # $1=backend $2=key $3=models-json
  STATE="$STATE" python3 - "$1" "$2" "$3" <<'PY'
import json, os, stat, sys, tempfile, time
path = os.environ["STATE"]
backend, key, models = sys.argv[1], sys.argv[2], json.loads(sys.argv[3])
try:
    st = json.load(open(path, encoding="utf-8"))
except Exception:
    st = {}
st.setdefault("backends", {})[backend] = {
    "key": key,
    "key_alias": "godpack-backend-" + backend,
    "models": models,
    "created_at": time.strftime("%Y-%m-%dT%H:%M:%S%z"),
}
os.makedirs(os.path.dirname(path), exist_ok=True)
fd, tmp = tempfile.mkstemp(dir=os.path.dirname(path), prefix=".keys.")
with os.fdopen(fd, "w", encoding="utf-8") as f:
    json.dump(st, f, ensure_ascii=False, indent=2)
os.chmod(tmp, stat.S_IRUSR | stat.S_IWUSR)
os.replace(tmp, path)
PY
}

state_drop() { # $1=backend
  [ -f "$STATE" ] || return 0
  STATE="$STATE" python3 - "$1" <<'PY'
import json, os, sys
path = os.environ["STATE"]
try:
    st = json.load(open(path, encoding="utf-8"))
except Exception:
    sys.exit(0)
(st.get("backends", {}) or {}).pop(sys.argv[1], None)
json.dump(st, open(path, "w", encoding="utf-8"), ensure_ascii=False, indent=2)
PY
}

cmd_generate() {
  local target="" strict=0 dry=0
  for a in "$@"; do
    case "$a" in
      --all) target="--all" ;;
      --strict) strict=1 ;;
      --dry-run) dry=1 ;;
      *) [ -z "$target" ] && target="$a" || die "лишний аргумент: $a" ;;
    esac
  done
  [ -n "$target" ] || die "generate <backend|--all> [--strict] [--dry-run]"
  local mode="with-fallbacks"; [ "$strict" = 1 ] && mode="strict"
  local backends=()
  if [ "$target" = "--all" ]; then
    while IFS= read -r b; do backends+=("$b"); done < <(gateway_bound_backends)
  else
    backends=("$target")
  fi
  [ "${#backends[@]}" -gt 0 ] || die "нет backend'ов, привязанных к $GATEWAY_URL"

  for b in "${backends[@]}"; do
    local info skip models alias
    info="$(backend_models "$b" "$mode")"
    skip="$(printf '%s' "$info" | python3 -c 'import json,sys; print(json.load(sys.stdin)["skip"])')"
    if [ "$skip" = "True" ]; then
      echo "== $b: пропуск (BASE_URL не на этот шлюз)"
      continue
    fi
    models="$(printf '%s' "$info" | python3 -c 'import json,sys; print(json.dumps(json.load(sys.stdin)["models"]))')"
    alias="$ALIAS_PREFIX$b"
    local remote rfound rmodels
    remote="$(remote_key_info "$alias")"
    rfound="$(printf '%s' "$remote" | python3 -c 'import json,sys; print(json.load(sys.stdin)["found"])')"
    if [ "$rfound" = "True" ]; then
      rmodels="$(printf '%s' "$remote" | python3 -c 'import json,sys; print(json.dumps(json.load(sys.stdin)["models"]))')"
      local rroutes; rroutes="$(printf '%s' "$remote" | python3 -c 'import json,sys; print(json.dumps(json.load(sys.stdin)["routes"]))')"
      local have_key; have_key="$(state_read "$b")"
      #: модели совпадают, но routes устарели/пусты — сужаем
      # in place через /key/update (без ротации ключа и правки конфига).
      if [ -n "$have_key" ] && [ "$rmodels" = "$models" ] && [ "$rroutes" != "$ALLOWED_ROUTES" ]; then
        if [ "$dry" = 1 ]; then
          echo "== $b: [dry-run] alias $alias routes $rroutes → lockdown ($ALLOWED_ROUTES)"
          continue
        fi
        local token0
        token0="$(printf '%s' "$remote" | python3 -c 'import json,sys; print(json.load(sys.stdin)["token"])')"
        gw_api POST "/key/update" "{\"key\":\"$token0\",\"allowed_routes\":$ALLOWED_ROUTES}" >/dev/null
        echo "== $b: routes сужены до инференса (ключ без ротации)"
        continue
      fi
      if [ -n "$have_key" ] && [ "$rmodels" = "$models" ]; then
        echo "== $b: ключ $alias уже есть, модели совпадают — no-op"
        continue
      fi
      if [ "$dry" = 1 ]; then
        echo "== $b: [dry-run] alias $alias существует ($([ -n "$have_key" ] && echo 'модели изменились' || echo 'нет ключа в state')) — revoke+regenerate"
        continue
      fi
      local token
      token="$(printf '%s' "$remote" | python3 -c 'import json,sys; print(json.load(sys.stdin)["token"])')"
      echo "== $b: alias $alias существует — отзываю старый и пересоздаю"
      gw_api POST "/key/delete" "{\"keys\":[\"$token\"]}" >/dev/null
    fi
    if [ "$dry" = 1 ]; then
      echo "== $b: [dry-run] создал бы $alias models=$models"
      continue
    fi
    local resp key
    resp="$(gw_api POST "/key/generate" "{\"models\":$models,\"key_alias\":\"$alias\",\"allowed_routes\":$ALLOWED_ROUTES,\"metadata\":{\"managed_by\":\"godpack\",\"backend\":\"$b\",\"ticket\":\"164\"}}")"
    key="$(printf '%s' "$resp" | python3 -c 'import json,sys; print(json.load(sys.stdin)["key"])')"
    state_write "$b" "$key" "$models"
    echo "== $b: создан $alias (key ${key:0:8}…, models=$models)"
  done
}

cmd_list() {
  echo "шлюз: $GATEWAY_URL"
  echo "state: $STATE"
  local backends=()
  while IFS= read -r b; do backends+=("$b"); done < <(gateway_bound_backends)
  for b in "${backends[@]}"; do
    local alias="$ALIAS_PREFIX$b" remote rfound key
    remote="$(remote_key_info "$alias")"
    rfound="$(printf '%s' "$remote" | python3 -c 'import json,sys; print(json.load(sys.stdin)["found"])')"
    key="$(state_read "$b")"
    printf "%-10s alias=%s шлюз=%s state=%s" "$b" "$alias" \
      "$([ "$rfound" = "True" ] && echo '✓' || echo '✗')" \
      "$([ -n "$key" ] && echo "${key:0:8}…" || echo '—')"
    if [ "$rfound" = "True" ]; then
      printf " models=%s" "$(printf '%s' "$remote" | python3 -c 'import json,sys; print(",".join(json.load(sys.stdin).get("models",[])))')"
    fi
    echo
  done
  # backend'ы в state, но не привязанные к шлюзу (мусор/переименование)
  if [ -f "$STATE" ]; then
    STATE="$STATE" python3 - "${backends[@]}" <<'PY'
import json, os, sys
st = json.load(open(os.environ["STATE"], encoding="utf-8"))
bound = set(sys.argv[1:])
for name in sorted((st.get("backends", {}) or {}).keys() - bound):
    print(f"в state, но не на шлюзе: {name}")
PY
  fi
}

cmd_revoke() {
  local target="" dry=0
  for a in "$@"; do
    case "$a" in
      --all) target="--all" ;;
      --dry-run) dry=1 ;;
      *) [ -z "$target" ] && target="$a" || die "лишний аргумент: $a" ;;
    esac
  done
  [ -n "$target" ] || die "revoke <backend|--all> [--dry-run]"
  local backends=()
  if [ "$target" = "--all" ]; then
    while IFS= read -r b; do backends+=("$b"); done < <(gateway_bound_backends)
  else
    backends=("$target")
  fi
  for b in "${backends[@]}"; do
    local alias="$ALIAS_PREFIX$b" remote rfound
    remote="$(remote_key_info "$alias")"
    rfound="$(printf '%s' "$remote" | python3 -c 'import json,sys; print(json.load(sys.stdin)["found"])')"
    if [ "$rfound" != "True" ]; then
      echo "== $b: alias $alias на шлюзе не найден"
      [ "$dry" = 1 ] || state_drop "$b"
      continue
    fi
    if [ "$dry" = 1 ]; then
      echo "== $b: [dry-run] отозвал бы $alias"
      continue
    fi
    local token
    token="$(printf '%s' "$remote" | python3 -c 'import json,sys; print(json.load(sys.stdin)["token"])')"
    gw_api POST "/key/delete" "{\"keys\":[\"$token\"]}" >/dev/null
    state_drop "$b"
    echo "== $b: отозван $alias"
  done
}

cmd_migrate() {
  local dry=0 rollback=0
  for a in "$@"; do
    case "$a" in
      --dry-run) dry=1 ;;
      --rollback) rollback=1 ;;
      *) die "лишний аргумент: $a" ;;
    esac
  done

  if [ "$rollback" = 1 ]; then
    local latest
    latest="$(ls -1t "$CFG".bak.keys-* 2>/dev/null | head -1 || true)"
    [ -n "$latest" ] || die "нет backup'ов $CFG.bak.keys-*"
    if [ "$dry" = 1 ]; then
      echo "[dry-run] вернул бы $CFG <- $latest"
      exit 0
    fi
    cp -p "$latest" "$CFG"
    chmod 600 "$CFG"
    echo "rollback: $CFG <- $latest"
    exit 0
  fi

  [ -f "$STATE" ] || die "нет $STATE — сначала generate"

  local plan
  plan="$(CFG="$CFG" STATE="$STATE" python3 - <<'PY'
import json, os
cfg = json.load(open(os.environ["CFG"], encoding="utf-8"))
st = json.load(open(os.environ["STATE"], encoding="utf-8"))
skeys = st.get("backends", {}) or {}
plan = []
for name in sorted(skeys):
    b = (cfg.get("backends", {}) or {}).get(name)
    if b is None:
        continue
    cur = b.get("ANTHROPIC_AUTH_TOKEN", "")
    new = skeys[name]["key"]
    plan.append({"backend": name, "same": cur == new,
                 "new_prefix": new[:8], "changed": bool(cur) and cur != new})
print(json.dumps(plan))
PY
)"
  [ "$plan" != "[]" ] || die "в $STATE нет ключей под backends $CFG"

  local ts backup
  ts="$(date +%Y%m%d-%H%M%S)"
  backup="$CFG.bak.keys-$ts"

  echo "$plan" | python3 -c '
import json, sys
for p in json.load(sys.stdin):
    mark = "уже свой ключ" if p["same"] else ("замена master/старого" if p["changed"] else "установка")
    print("  %-10s → key %s… (%s)" % (p["backend"], p["new_prefix"], mark))
'
  if [ "$dry" = 1 ]; then
    echo "[dry-run] backup был бы $backup; конфиг не изменён"
    exit 0
  fi

  cp -p "$CFG" "$backup"
  chmod 600 "$backup"
  CFG="$CFG" STATE="$STATE" python3 - <<'PY'
import json, os, stat
cpath, spath = os.environ["CFG"], os.environ["STATE"]
cfg = json.load(open(cpath, encoding="utf-8"))
st = json.load(open(spath, encoding="utf-8"))
for name, rec in (st.get("backends", {}) or {}).items():
    b = (cfg.get("backends", {}) or {}).get(name)
    if b is not None:
        b["ANTHROPIC_AUTH_TOKEN"] = rec["key"]
json.dump(cfg, open(cpath, "w", encoding="utf-8"), ensure_ascii=False, indent=2)
os.chmod(cpath, stat.S_IRUSR | stat.S_IWUSR)
PY
  echo "applied: $CFG (backup $backup)"
  echo "откат: $0 migrate --rollback"
}

CMD="${1:-help}"; shift || true
case "$CMD" in
  generate) cmd_generate "$@" ;;
  list)     cmd_list ;;
  revoke)   cmd_revoke "$@" ;;
  migrate)  cmd_migrate "$@" ;;
  *) sed -n '2,25p' "$0"; exit 2 ;;
esac
