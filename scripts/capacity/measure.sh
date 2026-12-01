#!/bin/bash
#: harness замера — запуск на ХОСТЕ.
# measure.sh <run-name> <memory> <cpus> <prep|W1|W2|W3>
#
# Поднимает контейнер godpack-cap-<name> с заданными лимитами, прогоняет
# workload, сэмплирует docker stats раз в секунду (фоновая петля) и пишет
# строку в $CAP_DIR/results.csv:
#   name,wl,mem,cpus,wall_sec,rc,peak_mem_bytes,peak_cpu_pct
#
# Свой сэмплер, а не телеметрия listener'а: при интервале 10с короткие
# прогоны (W1 ~6с) попадают между тиками; здесь 1с независимо от конфига.
#
# Требует подготовленный CAP_DIR: repo/ (копия без .git),
# gomodcache/ (общий module cache). Go — в образе.
set -euo pipefail

CAP_DIR=${CAP_DIR:-/tmp/gp-capacity}
REPO_DIR="$(cd "$(dirname "$0")/../.." && pwd)"

name=$1; mem=$2; cpus=$3; wl=$4
c="godpack-cap-$name"
raw="$CAP_DIR/raw-$name.jsonl"

docker rm -f "$c" >/dev/null 2>&1 || true
docker run -d --name "$c" --label "godpack.session=cap-$name" \
  --memory "$mem" --cpus "$cpus" \
  -v "$CAP_DIR/repo:/work" \
  -v "$CAP_DIR/gomodcache:/gomodcache" \
  -v "$REPO_DIR/scripts/capacity:/cap:ro" \
  godpack-agent:latest sleep infinity >/dev/null

# фоновый сэмплер: 1 строка json в секунду, пока контейнер жив
: > "$raw"
(while true; do
    docker stats --no-stream --format '{{json .}}' "$c" >> "$raw" 2>/dev/null || break
    sleep 1
  done
) &
sampler=$!

t0=$(python3 -c 'import time; print(time.time())')
rc=0
docker exec "$c" sh /cap/workload.sh "$wl" || rc=$?
t1=$(python3 -c 'import time; print(time.time())')
wall=$(python3 -c "print(round($t1 - $t0, 1))")

kill "$sampler" 2>/dev/null || true
wait "$sampler" 2>/dev/null || true

peaks=$(python3 - "$raw" << 'EOF'
import json, sys
mult = {"B": 1, "KiB": 1<<10, "MiB": 1<<20, "GiB": 1<<30, "TiB": 1<<40,
        "kB": 1<<10, "MB": 1<<20, "GB": 1<<30, "TB": 1<<40}
def human(s):
    s = s.strip()
    for suf in ("TiB","GiB","MiB","KiB","TB","GB","MB","kB","B"):
        if s.endswith(suf):
            return int(float(s[:-len(suf)].strip()) * mult[suf])
    return int(float(s))
peak_mem = 0
peak_cpu = 0.0
with open(sys.argv[1]) as fh:
    for line in fh:
        line = line.strip()
        if not line:
            continue
        try:
            st = json.loads(line)
        except json.JSONDecodeError:
            continue
        used = st.get("MemUsage", "0B / 0B").split("/")[0]
        peak_mem = max(peak_mem, human(used))
        peak_cpu = max(peak_cpu, float(st.get("CPUPerc", "0%").rstrip("%") or 0))
print(f"{peak_mem},{peak_cpu}")
EOF
)

echo "$name,$wl,$mem,$cpus,$wall,$rc,$peaks" | tee -a "$CAP_DIR/results.csv"
docker rm -f "$c" >/dev/null
exit $rc
