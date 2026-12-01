#!/usr/bin/env python3
"""pins_bridge.py — внешний мост godpack pins → Slack/Mattermost webhook.

Подписывается на входной пин через SSE (`/api/pins/stream`) и отправляет
каждое событие как `{"text": ...}` на incoming-webhook. Только stdlib:
мост задуман как пример для комьюнити.

Примеры:
    python3 scripts/pins_bridge.py --pin in.agent.event \
        --webhook https://hooks.slack.com/services/XXX/YYY/ZZZ
    python3 scripts/pins_bridge.py --pin in.agent.event --dry-run --once
    python3 scripts/pins_bridge.py --self-test

Токен — из `~/.godpack/api-token` (или --token-file).
"""

import argparse
import json
import os
import sys
import time
import urllib.error
import urllib.parse
import urllib.request

DEFAULT_BASE = "http://127.0.0.1:8080"
DEFAULT_TEMPLATE = "[{pin}] {session}: {event}"


class SafeDict(dict):
    def __missing__(self, key):  # неизвестное поле не роняет мост
        return ""


def parse_sse(lines):
    """Разбирает SSE-строки; возвращает события-словари из data-кадров.

    `ready` — служебный кадр (data — конверт {pin, v}, не событие), его
    пропускаем; ping-комментарии (`: ping`) игнорируются.
    """
    event = ""
    data = []
    for line in lines:
        if line == "":
            if data:
                raw = "\n".join(data)
                try:
                    payload = json.loads(raw)
                except ValueError:
                    payload = None
                if payload is not None and event != "ready":
                    yield payload
            event, data = "", []
            continue
        if line.startswith(":"):
            continue
        if line.startswith("event:"):
            event = line[len("event:"):].strip()
            continue
        if line.startswith("data:"):
            data.append(line[len("data:"):].lstrip())
            continue
    if data:
        try:
            payload = json.loads("\n".join(data))
        except ValueError:
            return
        if event != "ready":
            yield payload


def event_fields(ev):
    payload = ev.get("payload") or {}
    if not isinstance(payload, dict):
        payload = {}
    text = payload.get("text")
    if not text:
        for key in ("event", "kind", "action", "change", "status"):
            if isinstance(payload.get(key), str):
                text = payload[key]
                break
    if not text and ("actions" in payload or "tokens_in" in payload):
        text = "actions=%s tokens_in=%s tokens_out=%s" % (payload.get("actions", "-"), payload.get("tokens_in", "-"),
            payload.get("tokens_out", "-"))
    return {
        "pin": ev.get("pin", ""),
        "session": ev.get("session", ""),
        "project": ev.get("project", ""),
        "source": ev.get("source", ""),
        "event": text if isinstance(text, str) else "",
        "id": ev.get("id", ""),
    }


def format_text(ev, template):
    return template.format_map(SafeDict(event_fields(ev)))


def post_webhook(url, text, timeout=10):
    data = json.dumps({"text": text}).encode("utf-8")
    req = urllib.request.Request(url, data=data, headers={"Content-Type": "application/json"})
    with urllib.request.urlopen(req, timeout=timeout) as resp:
        return resp.status


def stream_events(base, pin, token, timeout=60):
    url = "%s/api/pins/stream?pin=%s" % (base.rstrip("/"), urllib.parse.quote(pin))
    req = urllib.request.Request(url, headers={
        "X-Godpack-Token": token,
        "Accept": "text/event-stream",
    })
    with urllib.request.urlopen(req, timeout=timeout) as resp:
        block = []
        for raw in resp:
            line = raw.decode("utf-8", "replace").rstrip("\r\n")
            if line == "":
                if block:
                    yield from parse_sse(block + [""])
                    block = []
                else:
                    # Завершение кадра без data — просто разделитель.
                    continue
            else:
                block.append(line)
        if block:
            yield from parse_sse(block + [""])


def read_token(path):
    try:
        with open(os.path.expanduser(path), "r", encoding="utf-8") as f:
            return f.read().strip()
    except OSError:
        return ""


def self_test():
    sample = [
        "event: ready",
        'data: {"pin":"in.agent.event","v":1}',
        "",
        ": ping",
        "",
        "event: event",
        "id: evt_1",
        'data: {"id":"evt_1","pin":"in.agent.event","session":"demo","payload":{"event":"turn_end"}}',
        "",
        "event: delta",
        'data: {"id":"evt_2","pin":"in.session.state","session":"demo","payload":{"state":"busy"}}',
        "",
    ]
    events = list(parse_sse(sample))
    assert len(events) == 2, events
    assert events[0]["id"] == "evt_1", events
    assert events[1]["payload"]["state"] == "busy", events
    text = format_text(events[0], DEFAULT_TEMPLATE)
    assert text == "[in.agent.event] demo: turn_end", text
    unknown = format_text(events[0], "{pin}/{missing}/{event}")
    assert unknown == "in.agent.event//turn_end", unknown
    print("pins_bridge self-test: ok")
    return 0


def main(argv=None):
    ap = argparse.ArgumentParser(description="godpack pins → Slack/Mattermost webhook")
    ap.add_argument("--pin", help="входной пин, например in.agent.event")
    ap.add_argument("--webhook", help="incoming-webhook URL (Slack/Mattermost)")
    ap.add_argument("--base-url", default=DEFAULT_BASE, help="godpack API base")
    ap.add_argument("--token-file", default="~/.godpack/api-token")
    ap.add_argument("--template", default=DEFAULT_TEMPLATE)
    ap.add_argument("--once", action="store_true", help="выйти после первого события")
    ap.add_argument("--dry-run", action="store_true", help="печатать вместо POST")
    ap.add_argument("--self-test", action="store_true")
    args = ap.parse_args(argv)

    if args.self_test:
        return self_test()
    if not args.pin:
        ap.error("--pin обязателен (кроме --self-test)")
    if not args.dry_run and not args.webhook:
        ap.error("--webhook обязателен (или --dry-run)")

    token = read_token(args.token_file)
    if not token:
        print("pins_bridge: нет токена в %s (запустите listener)" % args.token_file,
              file=sys.stderr)
        return 2

    while True:
        try:
            for ev in stream_events(args.base_url, args.pin, token):
                text = format_text(ev, args.template)
                if args.dry_run:
                    print(text)
                else:
                    status = post_webhook(args.webhook, text)
                    print("pins_bridge: %s -> %s" % (ev.get("id", "?"), status))
                if args.once:
                    return 0
        except KeyboardInterrupt:
            return 0
        except (urllib.error.URLError, TimeoutError, OSError) as exc:
            print("pins_bridge: reconnect (%s)" % exc, file=sys.stderr)
            if args.once:
                return 1
            time.sleep(3)


if __name__ == "__main__":
    sys.exit(main())
