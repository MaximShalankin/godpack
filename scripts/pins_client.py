#!/usr/bin/env python3
"""Тонкий внешний клиент godpack pins (приёмка Ф0).

Только stdlib: каталог -> SSE -> emit -> call. Показывает, что публичный
контракт работает из любого языка, а не только из Go/JS.

Пример:
    python3 scripts/pins_client.py \
        --base http://127.0.0.1:8787 \
        --token "$(cat ~/.godpack/api-token)"
"""

import argparse
import json
import sys
import urllib.request


def request(base, token, method, path, body=None, timeout=15):
    data = None
    headers = {"X-Godpack-Token": token}
    if body is not None:
        data = json.dumps(body).encode("utf-8")
        headers["Content-Type"] = "application/json"
    req = urllib.request.Request(base + path, data=data, headers=headers, method=method)
    with urllib.request.urlopen(req, timeout=timeout) as resp:
        return resp.status, resp.read()


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--base", required=True)
    ap.add_argument("--token", required=True)
    ap.add_argument("--pin", default="in.agent.event")
    ap.add_argument("--call", default="out.notify.text")
    args = ap.parse_args()

    status, raw = request(args.base, args.token, "GET", "/api/pins")
    if status != 200:
        print("catalog: HTTP %d" % status, file=sys.stderr)
        return 1
    catalog = json.loads(raw)
    ids = {p["id"] for p in catalog.get("pins", [])}
    if args.pin not in ids:
        print("pin %s отсутствует в каталоге" % args.pin, file=sys.stderr)
        return 1
    if args.call not in ids:
        print("pin %s отсутствует в каталоге" % args.call, file=sys.stderr)
        return 1

    stream_req = urllib.request.Request(args.base + "/api/pins/stream?pin=" + args.pin,
        headers={"X-Godpack-Token": args.token},
    )
    stream = urllib.request.urlopen(stream_req, timeout=30)
    event = ""
    for raw_line in stream:
        line = raw_line.decode("utf-8").rstrip("\n")
        if line.startswith("event: "):
            event = line[len("event: "):]
        elif line.startswith("data: ") and event == "ready":
            break
    else:
        print("SSE: поток закрылся до ready", file=sys.stderr)
        return 1

    status, raw = request(args.base, args.token, "POST", "/api/pins/emit/" + args.pin,
        {"event": "turn_end", "session": "demo", "source": "python"},
    )
    if status != 200:
        print("emit: HTTP %d %s" % (status, raw.decode("utf-8", "replace")), file=sys.stderr)
        return 1

    got = None
    event = ""
    for raw_line in stream:
        line = raw_line.decode("utf-8").rstrip("\n")
        if line.startswith("event: "):
            event = line[len("event: "):]
        elif line.startswith("data: ") and event in ("event", "snapshot", "delta"):
            candidate = json.loads(line[len("data: "):])
            if candidate.get("pin") == args.pin:
                got = candidate
                break
    if got is None:
        print("SSE: событие не пришло", file=sys.stderr)
        return 1

    status, raw = request(args.base, args.token, "POST", "/api/pins/call/" + args.call,
        {"text": "hello from python", "session": "demo"},
    )
    if status != 200:
        print("call: HTTP %d %s" % (status, raw.decode("utf-8", "replace")), file=sys.stderr)
        return 1
    res = json.loads(raw)
    if not res.get("ok"):
        print("call: ok=false %s" % raw.decode("utf-8", "replace"), file=sys.stderr)
        return 1
    providers = ",".join(r["provider"] for r in res.get("results", []))
    payload = got.get("payload") or {}
    print("OK pin=%s event=%s providers=%s" % (args.pin, payload.get("event"), providers))
    return 0


if __name__ == "__main__":
    sys.exit(main())
