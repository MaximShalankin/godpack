#!/bin/sh
#: workload pack — эталонные задачи для замера ресурсов
# контейнера. Запуск ВНУТРИ контейнера: /cap/workload.sh <prep|W1|W2|W3>
#
# Workload = профиль tool-execution агента (go build/test) — именно он
# задаёт пики RAM/CPU; LLM-ожидание ресурсов не потребляет и в замер не
# входит.
#
# W1 лёгкая:  тесты одного малого пакета
# W2 типовая: тесты нескольких пакетов (фича + прогон затронутого)
# W3 тяжёлая: полный build + тесты всех internal/*
set -e
export PATH="$PATH:/usr/local/go/bin"
export GOMODCACHE=/gomodcache
export GOFLAGS=-mod=mod
cd /work
case "${1:-}" in
  prep)
    go mod download
    ;;
  W1)
    go test ./internal/paths/
    ;;
  W2)
    go test ./internal/container/ ./internal/eventlog/ ./internal/config/ ./internal/instances/
    ;;
#: с нового образа (Go/python3 внутри) исключений нет —
# `go test ./internal/...` зелёный целиком (tmux-bridge тест сам
# skip'ается по /.dockerenv).
  W3)
    go build ./... && go test ./internal/...
    ;;
  *)
    echo "usage: workload.sh prep|W1|W2|W3" >&2
    exit 64
    ;;
esac
