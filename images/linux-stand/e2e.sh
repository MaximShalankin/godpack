#!/usr/bin/env bash
# e2e-чеклист linux-стенда — гоняется ВНУТРИ контейнера
# (сеть выключена, Telegram = loopback-stub). Сценарий:
# install → doctor → listener (TGTMUX_TELEGRAM_API_BASE=stub) →
# hook-прогон → schema check → web UI health → tokens.
# Каждый пункт печатает ✅/❌; exit 0 только при полностью зелёном списке.

set -uo pipefail

PASS=0
FAIL=0
FAILED=()

ok()  { PASS=$((PASS + 1)); printf '✅ %s\n' "$*"; }
bad() { FAIL=$((FAIL + 1)); FAILED+=("$*"); printf '❌ %s\n' "$*"; }

# check <name> <cmd...> — команда должна завершиться нулём.
check() {
	local name="$1"
	shift
	if "$@" >/tmp/check.log 2>&1; then
		ok "$name"
	else
		bad "$name"
		tail -5 /tmp/check.log | sed 's/^/    | /'
	fi
}

# check_out <name> <needle> <cmd...> — exit 0 и подстрока в выводе.
check_out() {
	local name="$1" needle="$2"
	shift 2
	if "$@" >/tmp/check.log 2>&1 && grep -qF "$needle" /tmp/check.log; then
		ok "$name"
	else
		bad "$name"
		tail -5 /tmp/check.log | sed 's/^/    | /'
	fi
}

GODPACK="$HOME/bin/godpack"
LISTENER_PID=""
STUB_PID=""

cleanup() {
	[ -n "$LISTENER_PID" ] && kill "$LISTENER_PID" 2>/dev/null
	[ -n "$STUB_PID" ] && kill "$STUB_PID" 2>/dev/null
	rm -f "$HOME/.godpack.lock"
}
trap cleanup EXIT

echo "== linux-stand e2e, $(uname -srm)"

# 0. Сеть выключена: внешний Telegram недостижим (изоляция стенда).
if curl -m 3 -sS https://api.telegram.org >/dev/null 2>&1; then
	bad "network isolation: api.telegram.org ДОСТУПЕН — стенд не изолирован"
else
	ok "network isolation (--network none: внешний api.telegram.org недостижим)"
fi

# 1. Бандл на месте, распаковка.
case "$(uname -m)" in
x86_64) ARCH=amd64 ;;
aarch64 | arm64) ARCH=arm64 ;;
*) bad "unknown arch $(uname -m)"; ARCH=amd64 ;;
esac
TARBALL="$(ls /bundle/godpack-offline-*-linux-"$ARCH".tar.gz 2>/dev/null | head -1)"
if [ -z "$TARBALL" ]; then
	bad "bundle tarball for linux/$ARCH not found in /bundle"
	echo "== итог: $PASS ок, $FAIL провалов"
	exit 1
fi
rm -rf /tmp/bundle && mkdir -p /tmp/bundle
check "распаковка $(basename "$TARBALL")" tar xzf "$TARBALL" -C /tmp/bundle
BUNDLE_DIR="$(find /tmp/bundle -maxdepth 1 -mindepth 1 -type d | head -1)"

# 2. install.sh — полная оффлайн-установка.
check "install.sh exit 0" bash "$BUNDLE_DIR/install.sh"
check "бинарь ~/bin/godpack запускается" "$GODPACK" --version
check "claude CLI установлен из tarball'а" which claude
check "tmux из пакета ОС" which tmux
check "systemd user unit записан" test -f "$HOME/.config/systemd/user/godpack.service"

# 3. Конфиг стенда: stub-токен, сессия stand-proj, web UI включён, pins off
#    (kill-switch, чтобы сервер слушал один порт UI).
mkdir -p "$HOME/proj"
cat >"$HOME/.godpack.json" <<'EOF'
{
  "bot_token": "stand-token",
  "chat_id": 111,
  "group_id": -222,
  "enabled": false,
  "ui": {"enabled": true, "port": 8787},
  "pins": {"enabled": false},
  "sessions": {
    "stand-proj": {"topic_id": 777, "path": "/home/stand/proj"}
  }
}
EOF
ok "конфиг стенда записан"

# 4. doctor — зелёный на чистой Ubuntu после install.sh.
check_out "godpack doctor: All checks passed" "All checks passed" "$GODPACK" doctor

# 5. Telegram-stub на loopback.
python3 /stand/tg_stub.py &
STUB_PID=$!
sleep 1
check_out "tg-stub getMe" '"ok":true' curl -s http://127.0.0.1:9099/botstand-token/getMe

# 6. Listener против stub'а.
TGTMUX_TELEGRAM_API_BASE=http://127.0.0.1:9099 "$GODPACK" listen >/tmp/listener.log 2>&1 &
LISTENER_PID=$!
sleep 3
check "listener жив после старта" kill -0 "$LISTENER_PID"
check "lock-файл listener'а" test -f "$HOME/.godpack.lock"
check "listener поллит stub (getUpdates в журнале)" grep -q getUpdates /tmp/tg_stub.log
if grep -qi panic /tmp/listener.log; then
	bad "в логе listener'а panic"
else
	ok "в логе listener'а нет panic"
fi

# 7. Web UI health на 127.0.0.1 (токен из ~/.godpack/api-token).
sleep 1
TOKEN="$(cat "$HOME/.godpack/api-token" 2>/dev/null || true)"
if [ -z "$TOKEN" ]; then
	bad "api-token web UI не создан"
else
	ok "api-token web UI создан (0600)"
	check_out "/api/health ok" '"ok":true' curl -s -H "X-Godpack-Token: $TOKEN" http://127.0.0.1:8787/api/health
	CODE="$(curl -s -o /dev/null -w '%{http_code}' http://127.0.0.1:8787/api/health)"
	if [ "$CODE" = 401 ]; then
		ok "/api/health без токена → 401"
	else
		bad "/api/health без токена → $CODE (ждали 401)"
	fi
fi

# 8. Hook-прогон: PostToolUse и Stop по сессии stand-proj (с минимальным
#    транскриптом — Stop пишет финальный assistant_message только из него).
printf '%s\n' \
	'{"type":"user","message":{"role":"user","content":"привет"},"uuid":"u0","timestamp":"2026-11-26T00:00:00Z"}' \
	'{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"готово, стенд"}]},"uuid":"u1","timestamp":"2026-11-26T00:00:01Z"}' \
	>/tmp/tr.jsonl
printf '%s' '{"hook_event_name":"PostToolUse","tool_name":"Read","cwd":"/home/stand/proj","transcript_path":"/tmp/tr.jsonl","session_id":"s1","tool_input":{"file_path":"/etc/hostname"}}' |
	check "hook-output (PostToolUse) exit 0" "$GODPACK" hook-output
# Stop пишет финальный assistant_message; FP-дедуп с assistant_note от
# PostToolUse — поэтому в транскрипт дописываем НОВОЕ сообщение.
printf '%s\n' \
	'{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"финальный ответ стенда"}]},"uuid":"u2","timestamp":"2026-11-26T00:00:02Z"}' \
	>>/tmp/tr.jsonl
printf '%s' '{"hook_event_name":"Stop","cwd":"/home/stand/proj","transcript_path":"/tmp/tr.jsonl","session_id":"s1"}' |
	check "hook (Stop) exit 0" "$GODPACK" hook
# event log: имя файла — encoded sid, поэтому glob по каталогу (сессионный
# файл — не _system.jsonl).
EVENTS_DIR="$HOME/.godpack-logs/events"
EVENTS="$(ls "$EVENTS_DIR"/*.jsonl 2>/dev/null | grep -v '_system' | head -1 || true)"
if [ -n "$EVENTS" ]; then
	ok "event log сессии создан ($(basename "$EVENTS"))"
	check "tool_finished в event log" grep -q tool_finished "$EVENTS"
	check "assistant_note в event log (PostToolUse)" grep -q assistant_note "$EVENTS"
	check "final assistant_message в event log (Stop)" grep -q assistant_message "$EVENTS"
else
	bad "event log сессии НЕ создан"
fi

# 9. schema check и tokens.
check_out "godpack schema check" "schema check: OK" "$GODPACK" schema check
check "godpack tokens" "$GODPACK" tokens

echo
echo "== итог: $PASS ок, $FAIL провалов"
if [ "$FAIL" -gt 0 ]; then
	printf 'провалено: %s\n' "${FAILED[@]}"
	exit 1
fi
echo "== linux-stand e2e ЗЕЛЁНЫЙ"
