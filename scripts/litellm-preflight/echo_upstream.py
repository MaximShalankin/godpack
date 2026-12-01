#!/usr/bin/env python3
"""LiteLLM preflight echo upstream.

Accepts Anthropic /v1/messages, records path/headers/body as JSONL, returns
a minimal valid Anthropic message. Used to prove which auth header LiteLLM
forwards upstream and whether the request body is rewritten.

No secrets are printed; the log may contain the deployment key used by the
test config (a fake value), but never the LiteLLM master key when the proxy
behaves correctly. Run with `python3 -I`.
"""
import json
import os
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

PORT = int(os.environ.get("ECHO_PORT", "4020"))
LOG = os.environ.get("ECHO_LOG", "/tmp/echo-upstream.jsonl")


class Handler(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def log_message(self, _fmt, *_args):
        return

    def _send(self, code, payload):
        data = json.dumps(payload).encode()
        self.send_response(code)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def do_GET(self):
        if self.path.rstrip("/") == "/v1/models":
            self._send(200, {"data": [{"id": "echo-model", "object": "model"}]})
            return
        self._send(404, {"error": "not found"})

    def do_POST(self):
        length = int(self.headers.get("Content-Length", "0"))
        raw = self.rfile.read(length) if length else b""
        try:
            body = json.loads(raw or b"{}")
        except Exception:
            body = {"_raw": raw.decode("utf-8", "replace")}
        rec = {
            "ts": time.time(),
            "path": self.path,
            "headers": {k: v for k, v in self.headers.items()},
            "body": body,
        }
        with open(LOG, "a", encoding="utf-8") as f:
            f.write(json.dumps(rec) + "\n")
        model = body.get("model", "echo-model")
        if model.startswith("echo-401"):
            self._send(401, {"type": "error", "error": {
                "type": "authentication_error", "message": "upstream auth failed"}})
            return
        if model.startswith("echo-429"):
            self._send(429, {"type": "error", "error": {
                "type": "rate_limit_error", "message": "upstream rate limited"}})
            return
        if model.startswith("echo-500"):
            self._send(500, {"type": "error", "error": {
                "type": "api_error", "message": "upstream boom"}})
            return
        self._send(200, {
            "id": "msg_echo",
            "type": "message",
            "role": "assistant",
            "model": model,
            "content": [{"type": "text", "text": "echo"}],
            "stop_reason": "end_turn",
            "stop_sequence": None,
            "usage": {"input_tokens": 2, "output_tokens": 1},
        })


if __name__ == "__main__":
    ThreadingHTTPServer(("127.0.0.1", PORT), Handler).serve_forever()
