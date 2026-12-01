#!/usr/bin/env bash
# godpack offline installer — установка без выхода в сеть.
# Всё необходимое лежит рядом со скриптом в бандле:
#   godpack                 — linux-бинарь под архитектуру бандла
#   claude-code-<plat>.tgz  — npm-tarball с нативным Claude CLI (может
#                             отсутствовать при сборке с --skip-claude)
#   claude-code.tgz         — npm-обёртка (для справки; установка сети не
#                             требует — см. шаг 4)
#   SHA256SUMS              — контрольные суммы (проверяются при наличии
#                             sha256sum)
#
# tmux в бандл НЕ входит — ставится пакетом ОС (apt/dnf/pacman), см. вывод
# шага 3. Это осознанное решение дизайна: бинарная совместимость
# tmux по дистрибутивам не гарантирована, пакет ОС — надёжнее.
#
# Шаблон systemd-юнита ниже синхронизирован с internal/platform.SystemdUnit;
# дрейф ловит TestOfflineInstallerUnitInSync (internal/platform).

set -euo pipefail

BUNDLE_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
BIN_DIR="${GODPACK_BIN_DIR:-$HOME/bin}"
BIN_PATH="$BIN_DIR/godpack"
DATA_HOME="${GODPACK_HOME:-$HOME}"

log()  { printf 'install: %s\n' "$*"; }
warn() { printf 'install: ⚠️  %s\n' "$*" >&2; }

# 1. Контрольные суммы (если есть sha256sum — в минимальных образах может
# не быть; тогда полагаемся на целостность носителя).
if [ -f "$BUNDLE_DIR/SHA256SUMS" ]; then
	if command -v sha256sum >/dev/null 2>&1; then
		(cd "$BUNDLE_DIR" && sha256sum -c SHA256SUMS)
		log "контрольные суммы ✓"
	else
		warn "sha256sum не найден — проверка SHA256SUMS пропущена"
	fi
fi

# 2. Бинарь → ~/bin (переопределяется GODPACK_BIN_DIR).
install -d "$BIN_DIR"
install -m 0755 "$BUNDLE_DIR/godpack" "$BIN_PATH"
log "godpack → $BIN_PATH"
case ":$PATH:" in
*":$BIN_DIR:"*) ;;
*) warn "$BIN_DIR не в PATH — добавь в профиль shell: export PATH=\"$BIN_DIR:\$PATH\"" ;;
esac

# 3. tmux — пакет ОС, в бандл не кладём.
if command -v tmux >/dev/null 2>&1; then
	log "tmux ✓ $(command -v tmux)"
else
	warn "tmux не найден — установи пакетом ОС: apt install tmux | dnf install tmux | pacman -S tmux"
fi

# 4. Claude Code. С 2.x npm-пакет — лаунчер: нативный бинарь живёт в
# платформенных optionalDependencies, и `npm install` wrapper'а без сети
# зависает на их резолве (проверено на). Поэтому ставим
# детерминированно: извлекаем нативный бинарь из платформенного tarball'а
# (npm-обёртка claude-code.tgz лежит в бандле для справки). Node/npm при
# установке не нужны.
plat_tgz="$(ls "$BUNDLE_DIR"/claude-code-*.tgz 2>/dev/null | grep -v '/claude-code.tgz$' | head -1 || true)"
if command -v claude >/dev/null 2>&1; then
	log "claude ✓ уже установлен ($(command -v claude))"
elif [ -n "$plat_tgz" ]; then
	tmpdir="$(mktemp -d)"
	tar xzf "$plat_tgz" -C "$tmpdir" package/claude
	install -m 0755 "$tmpdir/package/claude" "$BIN_DIR/claude"
	rm -rf "$tmpdir"
	log "claude ✓ $("$BIN_DIR/claude" --version 2>/dev/null || echo installed) (из $(basename "$plat_tgz"))"
else
	warn "платформенный tarball Claude Code отсутствует в бандле (собран с --skip-claude)"
fi

# 5. systemd user unit. Шаблон — из internal/platform.SystemdUnit
# (маркеры BEGIN/END UNIT TEMPLATE сторожит TestOfflineInstallerUnitInSync).
UNIT_TEMPLATE="$(cat <<'GODPACK_UNIT'
# BEGIN UNIT TEMPLATE
[Unit]
Description=godpack
After=network.target

[Service]
ExecStart=@GODPACK_BIN@ listen
Restart=always
RestartSec=10
WorkingDirectory=%h

[Install]
WantedBy=default.target
# END UNIT TEMPLATE
GODPACK_UNIT
)"
UNIT_DIR="$HOME/.config/systemd/user"
if install -d "$UNIT_DIR" 2>/dev/null; then
	UNIT="${UNIT_TEMPLATE//@GODPACK_BIN@/$BIN_PATH}"
	printf '%s\n' "$UNIT" | grep -v 'UNIT TEMPLATE' >"$UNIT_DIR/godpack.service"
	log "systemd unit → $UNIT_DIR/godpack.service"
	if command -v systemctl >/dev/null 2>&1 && systemctl --user show-environment >/dev/null 2>&1; then
		systemctl --user daemon-reload
		if systemctl --user enable godpack && systemctl --user start godpack; then
			log "сервис запущен (systemd)"
			log "автостарт без логина: loginctl enable-linger \"$(id -un)\""
		else
			warn "systemctl enable/start не удался — запусти вручную: systemctl --user start godpack"
		fi
	else
		warn "systemd --user недоступен (контейнер/WSL без systemd?) — юнит записан, запуск вручную: $BIN_PATH listen"
	fi
else
	warn "не удалось создать $UNIT_DIR — юнит не записан; запуск вручную: $BIN_PATH listen"
fi

# 6. Подсказка про конфиг.
if [ ! -f "$DATA_HOME/.godpack.json" ]; then
	log "следующий шаг: $BIN_PATH setup <bot_token>"
fi

# 7. Финальная диагностика (нефатальная: на свежей установке конфига ещё
# нет, doctor покажет что донастроить).
log "запускаю godpack doctor…"
"$BIN_PATH" doctor || true

log "готово"
