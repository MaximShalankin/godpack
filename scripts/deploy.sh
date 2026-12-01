#!/usr/bin/env bash
# Деплой godpack (A4): build -> codesign -> backup -> copy ->
# restart launchd -> health-check. Откат: scripts/deploy.sh --rollback
#
# никакой launchd-хирургии inline — вся работа с доменом
# через единый владелец `godpack platform ensure-job` (bootout → ожидание
# домена → bootstrap с ретраями → kickstart). Финальный гейт
# verify_services: listener health + launchd proxy jobs (домен + порты);
# провал гейта → авто-rollback бинаря и сервисов + non-zero exit.
#
# Собираем в /tmp: macOS иногда убивает бинарник, собранный напрямую в ~/bin.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
BIN_DIR="$HOME/bin"
BIN="$BIN_DIR/godpack"
BACKUP="$BIN.tmp.bak"
LOCK="$HOME/.godpack.lock"
LABEL="com.godpack"
PLIST="$HOME/Library/LaunchAgents/$LABEL.plist"
# Owner-local переопределения (gitignored, не публикуется;):
# GODPACK_SIGN_ID / GODPACK_CODESIGN_ID — стабильная codesign-identity,
# чтобы TCC-гранты переживали пересборку. Без файла и без
# env — ad-hoc подпись (для внешних пользователей достаточно).
LOCAL_ENV="$(dirname "${BASH_SOURCE[0]}")/deploy.local.env"
[ -f "$LOCAL_ENV" ] && . "$LOCAL_ENV"
SIGN_ID="${GODPACK_SIGN_ID:-}"
CODESIGN_ID="${GODPACK_CODESIGN_ID:-com.godpack}"

# SVC — бинарь для вызовов `platform`: НОВЫЙ, пока он не
# заменён backup'ом — старый бинарь не знает подкоманду `platform`.
# В rollback-ветке $BIN уже откатан, поэтому шов идёт через $TMP.
SVC_BIN() { [ -x "$TMP" ] && echo "$TMP" || echo "$BIN"; }

# restart_listener — через CLI-шов: ensure-job делает
# bootout → ожидание → bootstrap с ретраями → kickstart.
restart_listener() {
  rm -f "$LOCK"
  "$(SVC_BIN)" platform ensure-job "$LABEL" --plist "$PLIST" --restart
}

# restart_proxies — шлюзы ДО listener'а (слушатель зависит от
# шлюзов, а не наоборот).
# здоровые шлюзы НЕ перезапускаем. Холодный старт LiteLLM
# деградировал до ~3 мин; безусловный --restart на каждом деплое ронял
# живые сессии (ECONNREFUSED), а провал гейта + rollback давали ещё
# рестарты (амплификация). Запущенный шлюз живёт на старом бинаре и
# подхватит новый при следующем необходимом рестарте; форсировать —
# env GODPACK_RESTART_PROXIES=1.
restart_proxies() {
  if [ "${GODPACK_RESTART_PROXIES:-0}" != "1" ] && "$BIN" platform check-proxy-jobs >/dev/null 2>&1; then
    echo "proxies: здоровы — рестарт пропущен (форс: GODPACK_RESTART_PROXIES=1)"
    return 0
  fi
  "$(SVC_BIN)" platform ensure-proxy-jobs --restart
}

health_check() {
  for _ in $(seq 1 20); do
    pid="$(pgrep -f "$BIN listen" | head -1 || true)"
    if [ -n "$pid" ]; then
      echo "listener pid=$pid"
      return 0
    fi
    sleep 0.5
  done
  echo "listener не поднялся; последние строки $HOME/.godpack.log:" >&2
  tail -20 "$HOME/.godpack.log" >&2 || true
  return 1
}

# verify_services — финальный гейт (п3): listener health +
# launchd proxy jobs в домене + health-порты из конфига. Холодный старт
# LiteLLM ~35 с после DISABLE_SCHEMA_UPDATE —
# дефолт окна 120 с, env перекрывает.
verify_services() {
  health_check || return 1
  local tries="${PROXY_GATE_TRIES:-120}"
  for _ in $(seq 1 "$tries"); do
    if "$BIN" platform check-proxy-jobs; then
      return 0
    fi
    sleep 1
  done
  return 1
}

install_binary() {
  local src="$1"
  mkdir -p "$BIN_DIR"
  rm -f "$BIN"
  cp "$src" "$BIN"
  chmod 0755 "$BIN"
}

# rollback_deploy — провал гейта/старта: вернуть прежний бинарь и
# гарантировать сервисы (п3/п6).
rollback_deploy() {
  echo "❌ deploy failed — rolling back" >&2
  if [ -f "$BACKUP" ]; then
    install_binary "$BACKUP"
  else
    echo "нет backup бинаря ($BACKUP) — сервисы перезапускаются на текущем" >&2
  fi
  #: rollback не рестартует здоровые шлюзы — иначе провал гейта
  # умножается простоем (каждый рестарт LiteLLM ≈ минуты).
  if ! "$BIN" platform check-proxy-jobs >/dev/null 2>&1; then
    "$BIN" platform ensure-proxy-jobs --restart >&2 || true
  fi
  restart_listener >&2 || true
  health_check >&2 || true
  exit 1
}

if [ "${1:-}" = "--rollback" ]; then
  if [ ! -f "$BACKUP" ]; then
    echo "нет backup: $BACKUP" >&2
    exit 1
  fi
  install_binary "$BACKUP"
  restart_proxies || true
  restart_listener
  verify_services
  echo "rolled back: $BIN"
  exit 0
fi

HASH="${GODPACK_BUILD_HASH:-$(git -C "$ROOT" rev-parse --short HEAD 2>/dev/null || true)}"
HASH="${HASH:-$(date +%Y%m%d%H%M)}"
VERSION="${GODPACK_VERSION:-}"
TMP="$(mktemp /tmp/godpack.XXXXXX)"
LINUX_ARCH="$(cd "$ROOT" && go env GOARCH)"
LINUX_TMP="$(mktemp /tmp/godpack-linux.XXXXXX)"
trap 'rm -f "$TMP" "$LINUX_TMP"' EXIT

LDFLAGS="-X main.buildHash=$HASH"
if [ -n "$VERSION" ]; then
  LDFLAGS="$LDFLAGS -X main.version=$VERSION"
fi

echo "build $HASH${VERSION:+ (version $VERSION)}"
(cd "$ROOT" && go build -ldflags "$LDFLAGS" -o "$TMP" ./cmd/godpack)

# Linux-бинарь для Docker-сессий — из того же коммита,
# что listener. Монтируется в контейнер ro; build-hash handshake на
# spawn'е не даст смешать версии. Имя — как container.LinuxBinaryName.
echo "cross-build linux/$LINUX_ARCH (container binary)"
(cd "$ROOT" && CGO_ENABLED=0 GOOS=linux GOARCH="$LINUX_ARCH" go build -ldflags "$LDFLAGS" -o "$LINUX_TMP" ./cmd/godpack)
mkdir -p "$BIN_DIR"
cp -f "$LINUX_TMP" "$BIN_DIR/godpack-linux-$LINUX_ARCH"
chmod 0755 "$BIN_DIR/godpack-linux-$LINUX_ARCH"
# sidecar build hash: host-side ELF не запускаем (macOS), CheckBinary
# сверяет sidecar + exec-bit (review).
printf '%s\n' "$HASH" > "$BIN_DIR/godpack-linux-$LINUX_ARCH.build"
chmod 0644 "$BIN_DIR/godpack-linux-$LINUX_ARCH.build"

if [ -n "$SIGN_ID" ]; then
  codesign --force --sign "$SIGN_ID" --identifier "$CODESIGN_ID" "$TMP"
else
  echo "note: GODPACK_SIGN_ID не задан — ad-hoc подпись; TCC-гранты не"
  echo "      переживут пересборку. Стабильная identity — через env"
  echo "      GODPACK_SIGN_ID/GODPACK_CODESIGN_ID или scripts/deploy.local.env"
  codesign --force --sign - --identifier "$CODESIGN_ID" "$TMP"
fi
codesign --verify --verbose=2 "$TMP"

if [ -f "$BIN" ]; then
  cp -p "$BIN" "$BACKUP"
fi
install_binary "$TMP"

# п1: скиллы версионируются бинарем (тексты — константы в
# сборке). Обновляем сразу после копирования бинаря, до рестарта сервиса:
# ~/.claude/skills/ всегда соответствует задеплоенной сборке, без ручных
# `godpack install`. Идемпотентно, без TTY, сервис не трогает.
"$BIN" install --skills-only

# шлюзы ДО listener'а; провал старта → откат.
restart_proxies || rollback_deploy
restart_listener || rollback_deploy
verify_services || rollback_deploy
echo "deployed $BIN (build $HASH)"
