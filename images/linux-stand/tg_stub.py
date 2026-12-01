#!/usr/bin/env python3
"""Telegram Bot API stub для linux-стенда.

Отвечает валидным JSON на любые методы Bot API и пишет журнал вызовов
в /tmp/tg_stub.log (evidence для чек-листа приёмки). Слушает только
loopback — у стенд-контейнера сети нет (--network none).
"""

import json
import time
from http.server import BaseHTTPRequestHandler, HTTPServer

LOG_PATH = "/tmp/tg_stub.log"


class Handler(BaseHTTPRequestHandler):
    def _handle(self):
        length = int(self.headers.get("Content-Length") or 0)
        body = self.rfile.read(length) if length else b""
        with open(LOG_PATH, "a", encoding="utf-8") as log:
            log.write(json.dumps({
                "ts": round(time.time(), 3),
                "method": self.command,
                "path": self.path,
                "body": body.decode("utf-8", "replace")[:500],
            }) + "\n")

        if "getUpdates" in self.path:
            result = []
        elif "getMe" in self.path:
            result = {"id": 424242, "is_bot": True, "username": "standbot"}
        elif self.path.startswith("/bot") and "/" in self.path[len("/bot"):]:
            result = {"message_id": 1, "date": int(time.time()),
                      "chat": {"id": 111, "type": "private"}}
        else:
            result = True

        payload = json.dumps({"ok": True, "result": result},
                             separators=(",", ":")).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(payload)))
        self.end_headers()
        self.wfile.write(payload)

    do_GET = _handle
    do_POST = _handle

    def log_message(self, *args):  # тихо: evidence — в LOG_PATH
        pass


if __name__ == "__main__":
    HTTPServer(("127.0.0.1", 9099), Handler).serve_forever()
