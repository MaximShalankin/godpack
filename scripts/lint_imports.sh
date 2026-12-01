#!/usr/bin/env bash
# Lint направления импортов: cmd/godpack может импортить
# всё; внутри internal/* разрешены только зафиксированные направления
# (карта ниже = наблюдаемый граф на момент Р1.1, заморожен). Циклы
# невозможны by construction (Go), lint страхует от «подтягивания» верхних
# слоёв в нижние (hooks/webui — верх; config/paths/keyedlocks/statusfeed —
# листья).

set -euo pipefail
cd "$(dirname "$0")/.."

# Допустимые internal-зависимости пакета (без префикса internal/),
# через пробел. Пакет без строки не должен импортить ничего из internal/*.
allowed() {
  case "$1" in
    config)     echo "paths" ;;
    contracts)  echo "config paths sessions" ;;
    tgoutbox)   echo "paths" ;;
    eventlog)   echo "paths" ;;
    platform)   echo "paths" ;;
    tmuxx)      echo "keyedlocks" ;;
    harness)    echo "" ;;
    harness/claudecode) echo "harness tmuxx paths" ;; # paths —: изоляция install-путей
    harness/generic)    echo "harness" ;; # generic CLI/tmux-профиль
    harness/opencode) echo "harness" ;;   # 8а: server+REST+SSE
    harness/claudecode/hooks) echo "answers automation canon config contracts eventlog features inbox instances interp paths permissions sessions telegram textutil tmuxx usage vault harness/claudecode" ;; # features v2: SessionStart-блок фич
    sessions)   echo "config eventlog harness/claudecode instances usage" ;;
    usage)      echo "paths" ;; # учёт токенов: лист над paths
    budget)     echo "config usage" ;; # дневные бюджеты токенов (A)
    permissions) echo "config eventlog instances pins" ;; # политика доступа; instances — наследование child→mother (P3)
    sessionview) echo "config eventlog sessions statusfeed textutil" ;; # rich-строка /api/sessions
    textutil)   echo "" ;; # текстовые выжимки (без harness-зависимости)
    actions)    echo "config eventlog sessions" ;;
    actions/extfixture) echo "actions" ;; # приёмочная фикстура Р4.2 (только тесты)
    addons)     echo "config pins semver" ;; # Р4.5: реестр + переключатели; pins — манифест v2 (097 Ф3); semver — min_core_version (229 P1)
    addons/instances) echo "addons" ;;     # панель инстансов
    addons/tickets) echo "actions addons config eventlog paths" ;; # панель тикетов + owner-local migration decisions
    telegram)   echo "actions config paths tgoutbox" ;;
    inbox)      echo "config paths sessions" ;;
    vault)      echo "config paths sessions" ;;
    interp)     echo "config paths" ;;
    automation) echo "config paths tmuxx" ;;
    automation/schema) echo "automation config" ;; # контракт automation.action
    recipes)    echo "paths" ;; # сценарии-прогоны: лист над paths, как eventlog
    mcpinbox)   echo "config inbox" ;; # MCP-фасад inbox: контракт из inbox, реестр из config
    proxy)      echo "config paths" ;; # локальные шлюзы; карта протухла в Р1.3, дописано в
    addons/waves) echo "addons config harness/claudecode" ;; # контекст сессий
    webui)      echo "actions addons automation automation/schema config eventlog harness/claudecode harness/claudecode/hooks instances interp paths permissions pins recipes sessions sessionview statusfeed telegram usage" ;;
    transport)  echo "config" ;; # нормализация входящих + dispatcher; без telegram/webui — эффекты за швами адаптеров
    *)          echo "" ;;
  esac
}

fail=0
for dir in internal/*/ internal/*/*/ internal/*/*/*/; do
  [ -d "$dir" ] || continue
  ls "$dir"*.go >/dev/null 2>&1 || continue
  pkg=$(echo "$dir" | sed 's|^internal/||; s|/$||')
  raw=$(go list -e -f '{{if .Incomplete}}BROKEN{{end}} {{range .Imports}}{{.}} {{end}}' "./$dir" 2>/dev/null)
  case "$raw" in
    BROKEN*) echo "❌ internal/$pkg: пакет не собирается/цикл — go list incomplete" >&2; fail=1; continue ;;
  esac
  deps=$(echo "$raw" | tr ' ' '\n' \
    | grep '^github.com/MaximShalankin/godpack/internal/' \
    | sed 's|github.com/MaximShalankin/godpack/internal/||' | sort -u || true)
  allow=" $(allowed "$pkg") "
  for dep in $deps; do
    case "$allow" in
      *" $dep "*) ;;
      *) echo "❌ internal/$pkg импортирует internal/$dep — направление не разрешено (Р1.3)" >&2; fail=1 ;;
    esac
  done
done

if [ "$fail" -ne 0 ]; then
  exit 1
fi

# Гейт прямых вызовов пакета telegram в cmd/godpack:
# транспорт ходит через шину пинов (out.notify.*) и её швы; `telegram.X`
# вне allowlist — обход границы. Комментарии в счёт не идут.
telegram_allowlist() {
  # file: причина
  cat <<'EOF'
telegram_shim.go: граница — function-vars транспорта для остального main
telegram_delivery.go: шов telegram.Delivered (event log доставки)
pins_notify.go: провайдер out.notify.text/edit/media/typing
pins_keyboard.go: провайдер out.notify.keyboard
pins_wiring.go: регистрация telegram-провайдеров шины
pins_session.go: провайдеры out.session.*
pins_bridge_hooks.go: мост хук-отправок на пины
telegram_updates.go: парк горячих путей (карточки AskUser, колбэки, typing при вводе) — до второго адаптера (ф2)
permission_gate.go: парк горячих путей (watcher pending-карточек) — до второго адаптера (ф2)
EOF
}

allow_files=$(telegram_allowlist | cut -d: -f1)
for f in cmd/godpack/*.go; do
  case "$f" in *_test.go) continue ;; esac
  base=$(basename "$f")
  case "$allow_files" in *"$base"*) continue ;; esac
  hits=$(grep -n 'telegram\.[A-Z]' "$f" | \
    awk -F: '{ line=$0; sub(/^[0-9]+:/, "", line); sub(/^[ \t]+/, "", line); if (line !~ /^\/\//) print $1 }' || true)
  if [ -n "$hits" ]; then
    echo "❌ cmd/godpack/$base использует пакет telegram вне allowlist, строки: $hits" >&2
    fail=1
  fi
done

if [ "$fail" -ne 0 ]; then
  exit 1
fi

# Гейт bare-вызовов TG-шимов (п.1): sendMessage /
# answerCallbackQuery — эффекты TG-адаптера; новые файлы должны ходить
# через пины (out.notify.*) или IO-интерфейс действий. Комментарии в
# счёт не идут. transport_tg.go — сам адаптер (исполняет Decision).
shim_calls_allowlist() {
  # file: причина
  cat <<'EOF'
telegram_shim.go: определение шимов (function-vars транспорта)
telegram_updates.go: парк горячих путей TG (карточки, колбэки, one-shot) ф2
transport_tg.go: TG-адаптер dispatcher'а — исполнение Decision эффектами
actions_telegram.go: telegramActionIO — TG-реализация ActionIO
commands.go: старые TG-ветки listener-цикла (do/клавиатуры) — до выноса в адаптер
policy_gate.go: sendDenyPolite для TG-гейта
answers_gate.go: retryable-подсказка текстового fallback ask
run_parking.go: колбэки карточек прогонов
schedule.go: колбэки карточек расписания
tgoutbox_worker.go: разгрузка исходящей очереди — прямой транспорт
EOF
}

allow_files=$(shim_calls_allowlist | cut -d: -f1)
for f in cmd/godpack/*.go; do
  case "$f" in *_test.go) continue ;; esac
  base=$(basename "$f")
  case "$allow_files" in *"$base"*) continue ;; esac
  hits=$(grep -nE '\b(sendMessage|answerCallbackQuery)\(' "$f" | \
    awk -F: '{ line=$0; sub(/^[0-9]+:/, "", line); sub(/^[ \t]+/, "", line); if (line !~ /^\/\//) print $1 }' || true)
  if [ -n "$hits" ]; then
    echo "❌ cmd/godpack/$base зовёт TG-шим sendMessage/answerCallbackQuery вне allowlist (п.1), строки: $hits" >&2
    fail=1
  fi
done

if [ "$fail" -ne 0 ]; then
  exit 1
fi
echo "OK (направления импортов internal/* соответствуют карте Р1.3)"
echo "OK (пакет telegram в cmd/godpack — только allowlist)"
echo "OK (bare sendMessage/answerCallbackQuery — только allowlist)"
