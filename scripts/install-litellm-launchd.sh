#!/bin/bash
# install-litellm-launchd.sh — P5: LaunchAgent com.godpack.litellm.
# Агент запускает `godpack proxy run litellm` (foreground wrapper), который
# exec'ит LiteLLM; секретов в plist нет — конфиг читается из ~/.godpack.json
# (0600). RunAtLoad/KeepAlive → шлюз жив сразу после логина.
set -euo pipefail

LABEL="com.godpack.litellm"
BIN="${GODPACK_BIN:-$HOME/bin/godpack}"
PLIST="${GODPACK_LITELLM_PLIST:-$HOME/Library/LaunchAgents/$LABEL.plist}"
LOG="${GODPACK_LITELLM_LOG:-$HOME/.godpack-logs/litellm-launchd.log}"
LAUNCHCTL="${LAUNCHCTL:-launchctl}"
TARGET="gui/$(id -u)/$LABEL"

case "${1:-install}" in
install|uninstall|status)
  [ -x "$BIN" ] || { echo "нет $BIN" >&2; exit 1; }
esac
case "${1:-install}" in
install)
  mkdir -p "$(dirname "$PLIST")" "$(dirname "$LOG")"
  cat >"$PLIST" <<PLIST
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
    <key>Label</key>
    <string>$LABEL</string>
    <key>ProgramArguments</key>
    <array>
        <string>$BIN</string>
        <string>proxy</string>
        <string>run</string>
        <string>litellm</string>
    </array>
    <key>RunAtLoad</key>
    <true/>
    <key>KeepAlive</key>
    <true/>
    <key>ThrottleInterval</key>
    <integer>10</integer>
    <key>StandardOutPath</key>
    <string>$LOG</string>
    <key>StandardErrorPath</key>
    <string>$LOG</string>
</dict>
</plist>
PLIST
  #: launchd-хирургия — через единый владелец (EnsureJob:
  # bootout → ожидание домена → bootstrap с ретраями → kickstart).
  "$BIN" platform ensure-job "$LABEL" --plist "$PLIST" --restart
  echo "installed $LABEL (RunAtLoad/KeepAlive); log: $LOG"
  ;;
uninstall)
  "$BIN" platform stop-job "$LABEL" --plist "$PLIST"
  rm -f "$PLIST"
  echo "uninstalled $LABEL"
  ;;
status)
  "$LAUNCHCTL" print "$TARGET" 2>/dev/null | grep -E 'state =|pid =|last exit code' || echo "not loaded"
  "$BIN" proxy status litellm 2>/dev/null | tail -8 || true
  ;;
*)
  echo "usage: $0 install|uninstall|status" >&2; exit 1 ;;
esac
