#!/bin/bash
#: верификация VM RAM-ручки. N контейнеров с --memory 2g,
# каждый реально удерживает ~1.5 ГБ (node Buffer). VM OOM проявляется
# как гибель контейнеров (OOMKilled) или зависание dockerd.
# hog.sh <tag> <N> — печатает число живых/умерших через 60с.
set -euo pipefail
CAP_DIR=${CAP_DIR:-/tmp/gp-capacity}
tag=$1; n=$2

names=()
for i in $(seq 1 "$n"); do
  c="godpack-cap-hog-$tag-$i"
  docker rm -f "$c" >/dev/null 2>&1 || true
  docker run -d --name "$c" --label "godpack.session=cap-hog-$tag-$i" \
    --memory 2g godpack-agent:latest \
    node -e 'const a=Buffer.alloc(1536*1024*1024,1); setInterval(()=>{},1000)' >/dev/null
  names+=("$c")
done

sleep 60

alive=0; dead=0
for c in "${names[@]}"; do
  state=$(docker inspect "$c" --format '{{.State.Status}} oom={{.State.OOMKilled}}' 2>/dev/null || echo "gone")
  echo "$c: $state" | tee -a "$CAP_DIR/hog-$tag.txt"
  case "$state" in
    running*) alive=$((alive+1)) ;;
    *) dead=$((dead+1)) ;;
  esac
done
echo "hog $tag: alive=$alive dead=$dead (N=$n, VM RAM: $(docker info --format '{{.MemTotal}}'))" | tee -a "$CAP_DIR/hog-$tag.txt"

for c in "${names[@]}"; do docker rm -f "$c" >/dev/null 2>&1 || true; done
