#!/usr/bin/env bash
# check-public-slice.sh — гейт публичного среза.
# Собирает срез scripts/public_slice.sh во временный каталог и проверяет:
#   1. go build ./... и go vet ./... внутри среза;
#   2. examples/ (demo-project, backends.example.json) присутствует;
#   3. секреты: gitleaks (если установлен), иначе grep-фолбэк по
#      высокосигнальным паттернам токенов;
#   4. приватные маркеры (имена живых проектов, owner-пути, codesign-
#      identity) — против scripts/public-slice-known-leaks.txt (ratchet):
#      новая утечка = FAIL, исправленная строка в known-списке = FAIL
#      (burn-down: список обязан уменьшаться вместе с правками, P4).
#
# Формат known-списка: "<отн.путь>\t<паттерн>", строки '#' — комментарии.

set -euo pipefail

src=$(cd "$(dirname "$0")/.." && pwd)
known="$src/scripts/public-slice-known-leaks.txt"
dest=$(mktemp -d "${TMPDIR:-/tmp}/godpack-slice-gate.XXXXXX")
trap 'rm -rf "$dest"' EXIT

echo "== slice → $dest"
"$src/scripts/public_slice.sh" "$dest" >/dev/null

echo "== go build/vet в срезе"
(cd "$dest" && go build ./... && go vet ./...)

echo "== examples в срезе"
for f in examples/backends.example.json examples/demo-project; do
  if [[ ! -e "$dest/$f" ]]; then
    echo "FAIL: $f отсутствует в срезе" >&2
    exit 1
  fi
done

echo "== секреты"
if command -v gitleaks >/dev/null 2>&1; then
  echo "   режим: gitleaks $(gitleaks version 2>/dev/null || echo '?')"
  gitleaks detect --source "$dest" --no-git --redact
else
  echo "   режим: grep-фолбэк (gitleaks не установлен)"
  if grep -rIEln \
    'sk-ant-[A-Za-z0-9_-]{10,}|sk-sp-[A-Za-z0-9]{10,}|ghp_[A-Za-z0-9]{20,}|glpat-[A-Za-z0-9_-]{15,}|xox[bpoas]-[A-Za-z0-9-]{10,}|-----BEGIN [A-Z ]*PRIVATE KEY-----' \
    "$dest" 2>/dev/null; then
    echo "FAIL: похожие на секреты строки в срезе (файлы выше)" >&2
    exit 1
  fi
fi

echo "== внутренние ID (ticket-NNN/bug-NNN)"
# Политика владельца: внутренних номеров в публичном срезе быть не должно.
# Разрешены (product-форматы, не дев-контекст):
#   - имена файлов тикетов: ticket-001.md, ticket-042-tokens.md
#   - заголовки фикстур: "# Ticket-029:"/"# Ticket-029\n"
#   - related-ссылки в фикстурах: "Related:** ticket-072" / known["related"]
# Дефисная и бездефисная формы (agentsmd_ticket133_test.go просачивался
# мимо дефисного паттерна).
if ids=$(grep -rIEni --exclude='check-public-slice.sh' \
    -e 'ticket-?[0-9]{2,}' -e 'bug-?[0-9]{2,}' "$dest" 2>/dev/null |
    grep -viE 'ticket-[0-9]+(-[a-z0-9]+)*\.[a-z0-9]+|# ticket-[0-9]+|related.*ticket-[0-9]+'); then
  echo "FAIL: внутренние идентификаторы в срезе (файл:строка:совпадение):" >&2
  echo "$ids" >&2
  exit 1
fi

echo "== приватные маркеры (ratchet по $(basename "$known"))"
patterns=('green_cam_exp'
  'habr_models'
  'english'
  '/Users/maxim'
  'com.maxim'
  'tgtmux-dev'
  'bookworm-gc'
  'bookworm-eng'
  'bookworm-hm'
)
actual=$(mktemp)
for p in "${patterns[@]}"; do
  # grep без совпадений = exit 1; под set -euo pipefail глушим, пустой
  # результат для паттерна — норма
  grep -rIEwF --exclude='check-public-slice.sh' \
    --exclude='public-slice-known-leaks.txt' -- "$p" "$dest" 2>/dev/null |
    cut -d: -f1 | sort -u |
    while read -r f; do printf '%s\t%s\n' "${f#"$dest"/}" "$p"; done >>"$actual" || true
done
sort -u "$actual" -o "$actual"
known_sorted=$(mktemp)
# known-файл может отсутствовать (в публичном срезе он не поставляется)
{ grep -v '^#' "$known" 2>/dev/null || true; } | grep -v '^[[:space:]]*$' | sort -u >"$known_sorted" || true

fail=0
new=$(comm -23 "$actual" "$known_sorted")
if [[ -n "$new" ]]; then
  echo "FAIL: НОВЫЕ приватные маркеры в срезе (путь<TAB>паттерн):" >&2
  echo "$new" >&2
  fail=1
fi
stale=$(comm -13 "$actual" "$known_sorted")
if [[ -n "$stale" ]]; then
  echo "FAIL: маркеры исправлены — убери строки из $known (burn-down):" >&2
  echo "$stale" >&2
  fail=1
fi
rm -f "$actual" "$known_sorted"
[[ $fail -eq 0 ]] || exit 1

echo "OK: срез собирается, examples на месте, секретов и новых приватных маркеров нет"
