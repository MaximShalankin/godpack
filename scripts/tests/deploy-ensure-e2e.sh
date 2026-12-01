#!/bin/bash
# deploy-ensure-e2e.sh — scratch-тест: деплой через единый
# EnsureJob + гейт verify_services. Сценарий: шлюз и listener
# перезапускаются через `godpack platform ensure-job`, деплой зелёный,
# живой launchd не трогается (launchctl/pgrep — фейки, HOME и
# GODPACK_HOME — mktemp).
#
#   scripts/tests/deploy-ensure-e2e.sh
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
TMP="$(mktemp -d "${TMPDIR:-/tmp}/deploy-ensure-e2e.XXXXXX")"
cleanup() {
  if [ -f "$TMP/http.pid" ]; then
    kill "$(cat "$TMP/http.pid")" 2>/dev/null || true
    wait "$(cat "$TMP/http.pid")" 2>/dev/null || true
  fi
  rm -rf "$TMP"
}
trap cleanup EXIT

fail() {
  echo "FAIL: $*" >&2
  echo "--- launchctl.log:" >&2
  cat "$LAUNCHCTL_LOG" >&2 2>/dev/null || true
  exit 1
}
ok() { echo "ok: $*"; }

export HOME="$TMP/home"
export GODPACK_HOME="$HOME"
mkdir -p "$HOME/bin" "$HOME/Library/LaunchAgents" "$TMP/bin"
export PATH="$TMP/bin:$PATH"

# launchctl-фейк: логирует вызовы и ведёт мини-домен (маркеры job'ов),
# print отдаёт path/pid загруженного job'а или exit 1. BOOTSTRAP_FAIL=1 —
# ветка негативного прогона (bootstrap-гонка → деплой откатывается).
export LAUNCHCTL_LOG="$TMP/launchctl.log"
export FAKE_DOM="$TMP/launchd-domain"
mkdir -p "$FAKE_DOM"
cat >"$TMP/bin/launchctl" <<'EOS'
#!/bin/bash
printf '%s\n' "$*" >>"$LAUNCHCTL_LOG"
case "$1" in
  bootstrap)
    if [ "${BOOTSTRAP_FAIL:-0}" = "1" ]; then exit 1; fi
    label="$(basename "$3" .plist)"
    printf '%s' "$3" >"$FAKE_DOM/${2//\//_}__$label"
    exit 0 ;;
  bootout)
    if [ $# -eq 2 ]; then dom="${2%/*}"; label="${2##*/}";
    else dom="$2"; label="$(basename "$3" .plist)"; fi
    rm -f "$FAKE_DOM/${dom//\//_}__${label}"
    exit 0 ;;
  print)
    dom="${2%/*}"; label="${2##*/}"
    marker="$FAKE_DOM/${dom//\//_}__${label}"
    if [ -f "$marker" ]; then
      printf 'path = %s\npid = 4242\n' "$(cat "$marker")"
      exit 0
    fi
    exit 1 ;;
esac
exit 0
EOS
chmod +x "$TMP/bin/launchctl"
export LAUNCHCTL="$TMP/bin/launchctl"

# pgrep-фейк для health_check листенера.
cat >"$TMP/bin/pgrep" <<'EOS'
#!/bin/bash
echo 4242
EOS
chmod +x "$TMP/bin/pgrep"

# --- fake LiteLLM health ----------------------------------------------------
PORT="$(python3 - <<'PY'
import socket
s = socket.socket(); s.bind(('127.0.0.1', 0)); print(s.getsockname()[1]); s.close()
PY
)"
mkdir -p "$TMP/www/health"
printf 'I am alive!\n' >"$TMP/www/health/liveliness"
python3 -m http.server "$PORT" --bind 127.0.0.1 --directory "$TMP/www" \
  >/dev/null 2>&1 &
echo $! >"$TMP/http.pid"
URL="http://127.0.0.1:$PORT"
for _ in $(seq 1 50); do
  curl -fsS "$URL/health/liveliness" >/dev/null 2>&1 && break
  sleep 0.1
done

# --- scratch-конфиг: один launchd-managed proxy -----------------------------
CFG="$HOME/.godpack.json"
python3 - "$CFG" "$URL" <<'PY'
import json, sys
cfg = {
  "backends": {"glm": {"ANTHROPIC_BASE_URL": sys.argv[2],
                        "ANTHROPIC_AUTH_TOKEN": "master-key"}},
  "default_backend": "glm", "sessions": {},
  "proxies": {"litellm": {"command": "/bin/true",
              "health_url": sys.argv[2] + "/health/liveliness",
              "env": {"LITELLM_MASTER_KEY": "master-key"}}},
}
json.dump(cfg, open(sys.argv[1], "w"), indent=2); open(sys.argv[1], "a").write("\n")
PY
chmod 600 "$CFG"
# plist'ы обоих job'ов (listener + шлюз) — как их видит launchdProxyJobs.
touch "$HOME/Library/LaunchAgents/com.godpack.plist"
touch "$HOME/Library/LaunchAgents/com.godpack.litellm.plist"

UID_N="$(id -u)"

# --- 1. зелёный деплой (сценарий: шлюз + listener через EnsureJob) --
: >"$LAUNCHCTL_LOG"
"$ROOT/scripts/deploy.sh" >/dev/null
[ -x "$HOME/bin/godpack" ] || fail "бинарь не установлен"
# путь plist'а может отличаться дубль-слэшем (bash vs filepath.Join),
# поэтому грепаем по label, а не по полному пути.
grep -q "bootstrap gui/$UID_N .*com\.godpack\.litellm\.plist" "$LAUNCHCTL_LOG" \
  || fail "шлюз не bootstrap'нут через EnsureJob"
grep -q "bootstrap gui/$UID_N .*Library/LaunchAgents/com\.godpack\.plist" "$LAUNCHCTL_LOG" \
  || fail "listener не bootstrap'нут через EnsureJob"
# шлюз — ДО listener'а (слушатель зависит от шлюзов)
first_gw="$(grep -n "kickstart gui/$UID_N/com.godpack.litellm" "$LAUNCHCTL_LOG" | head -1 | cut -d: -f1)"
first_li="$(grep -n "kickstart gui/$UID_N/com\.godpack$" "$LAUNCHCTL_LOG" | head -1 | cut -d: -f1)"
[ -n "$first_gw" ] && [ -n "$first_li" ] && [ "$first_gw" -lt "$first_li" ] \
  || fail "порядок рестартов: шлюз должен идти до listener'а (gw=$first_gw li=$first_li)"
ok "deploy: шлюз и listener через EnsureJob, гейт зелёный"

# --- 2. провал bootstrap → авто-rollback бинаря --------------------
MD5_BEFORE="$(md5 -q "$HOME/bin/godpack" 2>/dev/null || md5sum "$HOME/bin/godpack" | awk '{print $1}')"
: >"$LAUNCHCTL_LOG"
BOOTSTRAP_FAIL=1 "$ROOT/scripts/deploy.sh" >/dev/null 2>&1 \
  && fail "деплой с падающим bootstrap обязан провалиться"
MD5_AFTER="$(md5 -q "$HOME/bin/godpack" 2>/dev/null || md5sum "$HOME/bin/godpack" | awk '{print $1}')"
[ "$MD5_BEFORE" = "$MD5_AFTER" ] \
  || fail "провал гейта не откатил бинарь (до=$MD5_BEFORE после=$MD5_AFTER)"
ok "deploy: провал bootstrap → non-zero exit + откат бинаря"

echo "PASS: deploy ensure-job e2e"
