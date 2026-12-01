#!/usr/bin/env bash
# Race + shuffle: конкурентные пакеты и глобальные швы.
# Отдельно от check.sh: гоняем в CI и перед рискованными изменениями,
# а не на каждом локальном гейте (дороже по времени).

set -euo pipefail
cd "$(dirname "$0")/.."

go test -race -shuffle=on -count=1 \
  ./internal/pins/ \
  ./internal/webui/ \
  ./internal/config/ \
  ./internal/statusfeed/ \
  ./internal/sessionview/ \
  ./internal/addons/
