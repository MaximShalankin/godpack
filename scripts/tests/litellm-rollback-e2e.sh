#!/bin/bash
# litellm-rollback-e2e.sh — end-to-end scratch-тест:
# prepare-direct snapshot → gateway config → switch-global → canary
# snapshot/arm/commit/restore → launchd install → rollback-direct.
#
# Всё происходит в mktemp: HOME, GODPACK_HOME, plist, launchctl — фейковые.
# Живой ~/.godpack.json, ~/.claude/settings.json и launchd не трогаются.
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
TMP="$(mktemp -d "${TMPDIR:-/tmp}/litellm-rollback-e2e.XXXXXX")"
cleanup() {
  if [ -f "$TMP/http.pid" ]; then
    kill "$(cat "$TMP/http.pid")" 2>/dev/null || true
    wait "$(cat "$TMP/http.pid")" 2>/dev/null || true
  fi
  rm -rf "$TMP"
}
trap cleanup EXIT

fail() { echo "FAIL: $*" >&2; exit 1; }
ok() { echo "ok: $*"; }

export HOME="$TMP/home"
export GODPACK_HOME="$HOME"
mkdir -p "$HOME/bin" "$HOME/.claude" "$TMP/bin" "$TMP/canary" "$TMP/plist" "$TMP/www/health"
export PATH="$TMP/bin:$PATH"

# launchctl-заглушка: логирует вызовы, ничего не делает.
export LAUNCHCTL_LOG="$TMP/launchctl.log"
cat >"$TMP/bin/launchctl" <<'EOS'
#!/bin/bash
printf '%s\n' "$*" >>"$LAUNCHCTL_LOG"
exit 0
EOS
chmod +x "$TMP/bin/launchctl"
export LAUNCHCTL="$TMP/bin/launchctl"

# godpack-заглушка: логирует вызовы; `platform ensure-job/stop-job`
# транслирует в эквивалентные вызовы launchctl-заглушки,
# чтобы грейпы ниже проверяли реальную последовательность хирургии.
export GODPACK_STUB_LOG="$TMP/godpack.log"
cat >"$HOME/bin/godpack" <<'EOS'
#!/bin/bash
printf '%s\n' "$*" >>"$GODPACK_STUB_LOG"
if [ "$1" = "platform" ]; then
  cmd="$2"; label=""; plist=""
  shift 2
  while [ $# -gt 0 ]; do
    case "$1" in
      --plist) plist="$2"; shift 2 ;;
      --restart|--sudo) shift ;;
      --domain) shift 2 ;;
      *) label="${label:-$1}"; shift ;;
    esac
  done
  case "$cmd" in
    ensure-job)
      printf 'bootout gui/501/%s\n' "$label" >>"$LAUNCHCTL_LOG"
      printf 'bootstrap gui/%s %s\n' "$(id -u)" "${plist:-?}" >>"$LAUNCHCTL_LOG"
      printf 'kickstart gui/501/%s\n' "$label" >>"$LAUNCHCTL_LOG"
      ;;
    stop-job)
      printf 'bootout gui/501/%s\n' "$label" >>"$LAUNCHCTL_LOG"
      ;;
  esac
fi
exit 0
EOS
chmod +x "$HOME/bin/godpack"

# --- fake LiteLLM health (127.0.0.1, случайный порт) -----------------------
PORT="$(python3 - <<'PY'
import socket
s = socket.socket(); s.bind(('127.0.0.1', 0)); print(s.getsockname()[1]); s.close()
PY
)"
printf 'I am alive!\n' >"$TMP/www/health/liveliness"
python3 -m http.server "$PORT" --bind 127.0.0.1 --directory "$TMP/www" \
  >/dev/null 2>&1 &
echo $! >"$TMP/http.pid"
URL="http://127.0.0.1:$PORT"
for _ in $(seq 1 50); do
  curl -fsS "$URL/health/liveliness" >/dev/null 2>&1 && break
  sleep 0.1
done
curl -fsS "$URL/health/liveliness" >/dev/null || fail "health server не поднялся"

# --- direct config + settings "до переезда" --------------------------------
CFG="$HOME/.godpack.json"
SETTINGS="$HOME/.claude/settings.json"
SETTINGS_SNAP="$TMP/canary/settings.pre-litellm.json"
DIRECT_SNAP="$TMP/direct-rollback.json"
python3 - "$CFG" "$SETTINGS" <<'PY'
import json, sys
cfg = {
  "backends": {"ds": {"ANTHROPIC_BASE_URL": "https://api.deepseek.com/anthropic",
                       "ANTHROPIC_AUTH_TOKEN": "direct-ds"}},
  "default_backend": "ds", "sessions": {},
}
st = {"env": {"ANTHROPIC_BASE_URL": "https://api.deepseek.com/anthropic",
              "ANTHROPIC_AUTH_TOKEN": "direct-ds", "KEEP_ME": "1"},
      "hooks": {}}
json.dump(cfg, open(sys.argv[1], "w"), indent=2); open(sys.argv[1], "a").write("\n")
json.dump(st, open(sys.argv[2], "w"), indent=2); open(sys.argv[2], "a").write("\n")
PY
chmod 600 "$CFG" "$SETTINGS"

# --- 1. prepare-direct-rollback -------------------------------------------
GODPACK_CONFIG="$CFG" GODPACK_DIRECT_ROLLBACK="$DIRECT_SNAP" \
  "$ROOT/scripts/litellm-prepare-direct-rollback.sh" >/dev/null
cmp -s "$CFG" "$DIRECT_SNAP" || fail "direct snapshot != config"
[ "$(stat -f '%Lp' "$DIRECT_SNAP")" = "600" ] || fail "direct snapshot mode != 600"
ok "prepare-direct-rollback: snapshot + mode"

# --- 2. gateway config -----------------------------------------------------
write_gateway_cfg() {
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
}
write_gateway_cfg
# prepare после переезда обязан отказать.
if GODPACK_CONFIG="$CFG" GODPACK_DIRECT_ROLLBACK="$TMP/should-not-exist.json" \
  "$ROOT/scripts/litellm-prepare-direct-rollback.sh" >/dev/null 2>&1; then
  fail "prepare-direct must refuse gateway config"
fi
ok "prepare-direct refuses after migration"

# --- 3. switch-global apply ------------------------------------------------
GODPACK_CONFIG="$CFG" GODPACK_CLAUDE_SETTINGS="$SETTINGS" \
GODPACK_SETTINGS_SNAPSHOT="$SETTINGS_SNAP" GODPACK_LITELLM_URL="$URL" \
  "$ROOT/scripts/litellm-switch-global.sh" apply >/dev/null
python3 - "$SETTINGS" "$URL" <<'PY'
import json, sys
env = json.load(open(sys.argv[1]))["env"]
assert env["ANTHROPIC_BASE_URL"] == sys.argv[2], env
assert env["ANTHROPIC_AUTH_TOKEN"] == "master-key", env
assert env["KEEP_ME"] == "1", env
assert env["ANTHROPIC_DEFAULT_HAIKU_MODEL"] == "kimi-k2.6", env
PY
[ -f "$SETTINGS_SNAP" ] || fail "settings snapshot missing"
[ "$(stat -f '%Lp' "$SETTINGS_SNAP")" = "600" ] || fail "settings snapshot mode != 600"
ok "switch-global apply: base/token/models + snapshot"

# --- 4. canary snapshot/arm/commit ----------------------------------------
CANARY_ENV=(GODPACK_CANARY_CONFIG="$CFG" GODPACK_CANARY_DIR="$TMP/canary"
  GODPACK_CANARY_HEALTH="$URL/health/liveliness" GODPACK_CANARY_NO_RESTART=1
  GODPACK_SETTINGS_SNAPSHOT="$SETTINGS_SNAP" GODPACK_CLAUDE_SETTINGS="$SETTINGS"
  GODPACK_LAUNCHD_INSTALL="$ROOT/scripts/install-litellm-launchd.sh"
  GODPACK_LITELLM_PLIST="$TMP/plist/com.godpack.litellm.plist"
  LAUNCHCTL="$LAUNCHCTL")
env "${CANARY_ENV[@]}" "$ROOT/scripts/litellm-canary-guard.sh" snapshot >/dev/null
cmp -s "$CFG" "$TMP/canary/godpack.json.bak" || fail "canary snapshot != config"
env "${CANARY_ENV[@]}" "$ROOT/scripts/litellm-canary-guard.sh" arm 30 >/dev/null
GPID="$(cat "$TMP/canary/guard.pid")"
env "${CANARY_ENV[@]}" "$ROOT/scripts/litellm-canary-guard.sh" commit >/dev/null
# Сторож просыпается раз в 10s (sleep в run_guard) — ждём с запасом.
for _ in $(seq 1 130); do kill -0 "$GPID" 2>/dev/null || break; sleep 0.1; done
if kill -0 "$GPID" 2>/dev/null; then kill "$GPID" 2>/dev/null || true; fail "guard still alive after commit"; fi
ok "canary snapshot/arm/commit"

# --- 5. canary restore: gateway backup → шлюз перезапускается, не снимается
: >"$LAUNCHCTL_LOG"
env "${CANARY_ENV[@]}" "$ROOT/scripts/litellm-canary-guard.sh" restore >/dev/null
cmp -s "$CFG" "$TMP/canary/godpack.json.bak" || fail "canary restore config mismatch"
cmp -s "$SETTINGS" "$SETTINGS_SNAP" || fail "canary restore settings mismatch"
#: ensure-job = полный рестарт (bootout → bootstrap →
# kickstart), а не uninstall: bootstrap обязан вернуть job в домен.
grep -q 'kickstart.*com.godpack.litellm' "$LAUNCHCTL_LOG" || fail "gateway restore must kickstart litellm"
grep -q 'bootstrap.*com\.godpack\.litellm\.plist' "$LAUNCHCTL_LOG" || \
  fail "gateway restore must re-bootstrap litellm (not uninstall)"
ok "canary restore (gateway): config/settings, launchd restarted"

# --- 5b. canary restore: direct backup → launchd снимается ----------------
DIRECT_CANARY="$TMP/canary-direct"
mkdir -p "$DIRECT_CANARY"
cp "$DIRECT_SNAP" "$DIRECT_CANARY/godpack.json.bak"
: >"$LAUNCHCTL_LOG"
env GODPACK_CANARY_CONFIG="$CFG" GODPACK_CANARY_DIR="$DIRECT_CANARY" \
  GODPACK_CANARY_NO_RESTART=1 GODPACK_SETTINGS_SNAPSHOT="$SETTINGS_SNAP" \
  GODPACK_CLAUDE_SETTINGS="$SETTINGS" \
  GODPACK_LAUNCHD_INSTALL="$ROOT/scripts/install-litellm-launchd.sh" \
  GODPACK_LITELLM_PLIST="$TMP/plist/com.godpack.litellm.plist" \
  LAUNCHCTL="$LAUNCHCTL" \
  "$ROOT/scripts/litellm-canary-guard.sh" restore >/dev/null
cmp -s "$CFG" "$DIRECT_SNAP" || fail "direct canary restore config mismatch"
grep -q 'bootout.*com.godpack.litellm' "$LAUNCHCTL_LOG" || fail "direct restore must uninstall launchd litellm"
# uninstall = stop-job: только bootout, без возврата в домен.
if grep -q 'bootstrap.*com\.godpack\.litellm' "$LAUNCHCTL_LOG"; then
  fail "direct restore must not re-bootstrap litellm"
fi
ok "canary restore (direct): config direct, launchd uninstalled"

# --- 6. install launchd + rollback-direct ---------------------------------
PLIST="$TMP/plist/com.godpack.litellm.plist"
GODPACK_BIN="$HOME/bin/godpack" GODPACK_LITELLM_PLIST="$PLIST" \
GODPACK_LITELLM_LOG="$TMP/litellm-launchd.log" LAUNCHCTL="$LAUNCHCTL" \
  "$ROOT/scripts/install-litellm-launchd.sh" install >/dev/null
[ -f "$PLIST" ] || fail "launchd install did not create plist"
grep -q '<key>KeepAlive</key>' "$PLIST" || fail "plist has no KeepAlive"
if grep -q 'master-key' "$PLIST"; then fail "plist contains secret"; fi

# Для проверки rollback ставим gateway-конфиг и снова proxy-settings.
write_gateway_cfg
python3 - "$SETTINGS" "$URL" <<'PY'
import json, sys
s = json.load(open(sys.argv[1])); env = s.setdefault("env", {})
env["ANTHROPIC_BASE_URL"] = sys.argv[2]; env["ANTHROPIC_AUTH_TOKEN"] = "master-key"
json.dump(s, open(sys.argv[1], "w"), indent=2); open(sys.argv[1], "a").write("\n")
PY
GODPACK_CONFIG="$CFG" GODPACK_CLAUDE_SETTINGS="$SETTINGS" \
GODPACK_SETTINGS_SNAPSHOT="$SETTINGS_SNAP" GODPACK_ROLLBACK_SNAPSHOT="$DIRECT_SNAP" \
GODPACK_LITELLM_PLIST="$PLIST" LAUNCHCTL="$LAUNCHCTL" \
GODPACK_LAUNCHD_INSTALL="$ROOT/scripts/install-litellm-launchd.sh" \
  "$ROOT/scripts/litellm-rollback-direct.sh" >/dev/null
cmp -s "$CFG" "$DIRECT_SNAP" || fail "rollback config != direct snapshot"
cmp -s "$SETTINGS" "$SETTINGS_SNAP" || fail "rollback settings != pre-litellm snapshot"
[ ! -f "$PLIST" ] || fail "rollback did not remove plist"
grep -q 'bootout.*com.godpack.litellm' "$LAUNCHCTL_LOG" || fail "rollback did not bootout litellm"
grep -q 'kickstart gui/501/com\.godpack$' "$LAUNCHCTL_LOG" || fail "rollback did not kickstart listener"
ok "rollback-direct: config/settings/plist/launchctl"

# --- 7. rollback-direct: фолбэк на direct canary-бэкап -------
# Снимок prepare не создавался; canary-бэкап direct → откат по фолбэку.
write_gateway_cfg
GODPACK_CONFIG="$CFG" GODPACK_CLAUDE_SETTINGS="$SETTINGS" \
GODPACK_SETTINGS_SNAPSHOT="$SETTINGS_SNAP" \
GODPACK_ROLLBACK_SNAPSHOT="$TMP/no-such-snapshot.json" \
GODPACK_CANARY_BAK="$DIRECT_SNAP" \
GODPACK_LITELLM_PLIST="$PLIST" LAUNCHCTL="$LAUNCHCTL" \
GODPACK_LAUNCHD_INSTALL="$ROOT/scripts/install-litellm-launchd.sh" \
  "$ROOT/scripts/litellm-rollback-direct.sh" >/dev/null 2>&1
cmp -s "$CFG" "$DIRECT_SNAP" || fail "fallback rollback config != direct backup"
ok "rollback-direct: fallback to direct canary backup"

# Фолбэк на gateway-бэкап запрещён (backend'ы остались бы на снятом шлюзе).
if GODPACK_CONFIG="$CFG" GODPACK_CLAUDE_SETTINGS="$SETTINGS" \
GODPACK_SETTINGS_SNAPSHOT="$SETTINGS_SNAP" \
GODPACK_ROLLBACK_SNAPSHOT="$TMP/no-such-snapshot.json" \
GODPACK_CANARY_BAK="$TMP/canary/godpack.json.bak" \
GODPACK_LITELLM_PLIST="$PLIST" LAUNCHCTL="$LAUNCHCTL" \
GODPACK_LAUNCHD_INSTALL="$ROOT/scripts/install-litellm-launchd.sh" \
  "$ROOT/scripts/litellm-rollback-direct.sh" >/dev/null 2>&1; then
  fail "fallback to gateway canary backup must refuse"
fi
ok "rollback-direct: gateway canary backup refused"

echo "PASS: litellm rollback e2e"
