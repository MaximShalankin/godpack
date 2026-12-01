#!/bin/bash
#: sweep конкурентности — N контейнеров одновременно выполняют
# workload. Запуск на хосте: sweep.sh <tag> <N> <memory> <cpus> <W>
#
# Все N контейнеров стартуют, прогреваются (toolchain), затем ОДНОВРЕМЕННО
# выполняют workload (общий стартовый барьер). Результат: строки в
# $CAP_DIR/sweep-<tag>.csv: name,wall_sec,rc,peak_mem_bytes,peak_cpu_pct
# + итоговая строка SLOWEST (худший wall — критерий ≤2× соло).
set -euo pipefail

CAP_DIR=${CAP_DIR:-/tmp/gp-capacity}
REPO_DIR="$(cd "$(dirname "$0")/../.." && pwd)"

tag=$1; n=$2; mem=$3; cpus=$4; wl=$5
out="$CAP_DIR/sweep-$tag.csv"
: > "$out"

names=()
for i in $(seq 1 "$n"); do
  c="godpack-cap-$tag-$i"
  docker rm -f "$c" >/dev/null 2>&1 || true
  docker run -d --name "$c" --label "godpack.session=cap-$tag-$i" \
    --memory "$mem" --cpus "$cpus" \
    -v "$CAP_DIR/repo:/work" \
    -v "$CAP_DIR/gomodcache:/gomodcache" \
    -v "$REPO_DIR/scripts/capacity:/cap:ro" \
    godpack-agent:latest sleep infinity >/dev/null
  names+=("$c")
done

run_one() {
  local c=$1
  local raw="$CAP_DIR/raw-$c.jsonl"
  : > "$raw"
  (while true; do
      docker stats --no-stream --format '{{json .}}' "$c" >> "$raw" 2>/dev/null || break
      sleep 1
    done
  ) &
  local sampler=$!
  local t0 t1 wall rc peaks
  t0=$(python3 -c 'import time; print(time.time())')
  rc=0
  docker exec "$c" sh /cap/workload.sh "$wl" > /dev/null 2>&1 || rc=$?
  t1=$(python3 -c 'import time; print(time.time())')
  wall=$(python3 -c "print(round($t1 - $t0, 1))")
  kill "$sampler" 2>/dev/null || true
  wait "$sampler" 2>/dev/null || true
  peaks=$(python3 - "$raw" << 'EOF'
import json, sys
mult = {"B":1,"KiB":1<<10,"MiB":1<<20,"GiB":1<<30,"TiB":1<<40,"kB":1<<10,"MB":1<<20,"GB":1<<30,"TB":1<<40}
def human(s):
    s = s.strip()
    for suf in ("TiB","GiB","MiB","KiB","TB","GB","MB","kB","B"):
        if s.endswith(suf):
            return int(float(s[:-len(suf)].strip()) * mult[suf])
    return int(float(s))
peak_mem = 0; peak_cpu = 0.0
try:
    with open(sys.argv[1]) as fh:
        for line in fh:
            line = line.strip()
            if not line: continue
            try: st = json.loads(line)
            except json.JSONDecodeError: continue
            peak_mem = max(peak_mem, human(st.get("MemUsage","0B / 0B").split("/")[0]))
            peak_cpu = max(peak_cpu, float(st.get("CPUPerc","0%").rstrip("%") or 0))
except FileNotFoundError:
    pass
print(f"{peak_mem},{peak_cpu}")
EOF
)
  echo "$c,$wall,$rc,$peaks" >> "$out"
}

# одновременный запуск всех
pids=()
for c in "${names[@]}"; do
  run_one "$c" "$wl" &
  pids+=($!)
done
for p in "${pids[@]}"; do wait "$p" || true; done

for c in "${names[@]}"; do docker rm -f "$c" >/dev/null 2>&1 || true; done

echo "== sweep $tag: N=$n mem=$mem cpus=$cpus $wl =="
sort -t, -k2 -rn "$out" | head -3
