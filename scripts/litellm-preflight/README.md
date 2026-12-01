# LiteLLM preflight

Scratch harness for the single-gateway migration. It never prints provider
keys; keys are read from `~/.godpack.json` / `~/.claude/settings.json` and
passed only through the proxy process environment.

## Run

```bash
# LiteLLM >= 1.92 in ~/.venvs/litellm; jq, curl, python3 required
./scripts/litellm-preflight/run.sh start
./scripts/litellm-preflight/run.sh status
./scripts/litellm-preflight/run.sh stop     # state/logs kept
./scripts/litellm-preflight/run.sh clean    # stop + remove key/logs
```

- Proxy: `127.0.0.1:4010` (master key in `$TMPDIR/godpack-litellm-preflight/master.key`, 0600).
- Echo upstream: `127.0.0.1:4020` (records headers/body to `echo-upstream.jsonl`).
- Config copy: `$TMPDIR/godpack-litellm-preflight/config.yaml` (from `config.example.yaml`).

## Findings that must be in the production config

- `general_settings.forward_client_headers_to_llm_api: true` — otherwise
  `anthropic-beta` is dropped before the upstream.
- `litellm_settings.callbacks: ["prometheus"]` + `prometheus_client==0.20.0`
  — otherwise `/metrics` is 404; `/metrics/` requires a Bearer key.
- `model_info.supported_endpoints: ["/v1/chat/completions", "/v1/messages"]`
  — native `/v1/messages` passthrough.
- `model_info.cache_control_ttl: true` — preserve 1h cache TTL.

Results and the provider matrix: `docs/litellm-preflight.md`.
