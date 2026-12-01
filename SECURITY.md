# Security Policy

## Supported versions

| Version | Supported |
|---|---|
| `0.1.x` | ✅ current release line |

Security fixes land on `main` and in the latest tagged release. Older
pre-release builds are not supported.

## Reporting a vulnerability

**Please do not open a public issue.**

Use GitHub's private vulnerability reporting: open the repository's **Security**
tab and choose **Report a vulnerability** (Security Advisories). If that is not
available, contact the maintainers privately through the repository profile.

Please include:

- godpack version and build hash (`godpack --version`)
- OS, architecture, tmux version, and harness CLI version
- a description of the issue and its impact
- reproduction steps or a proof of concept
- any relevant log lines, with tokens, chat IDs, and file contents redacted

We will acknowledge reports on a best-effort basis (target: within 7 days) and
will coordinate disclosure with you. Please give us a reasonable window to fix
the issue before publishing details.

## Trust model

godpack is a local, single-user tool. It is not a multi-tenant service and it
does not expose a network listener beyond `127.0.0.1`.

- **Web UI** — binds to `127.0.0.1` only, requires a per-run token, and is
  disabled by default. See [docs/webui-security.md](docs/webui-security.md).
- **Telegram** — the bot accepts messages from the configured `chat_id` only.
  The bot token lives in `~/.godpack.json` (mode `0600`). Never commit it.
- **Config and state** — `~/.godpack.json`, logs, the outbox, and event logs
  may contain conversation content and file paths. Protect the home directory
  accordingly.
- **Hooks** — godpack installs Claude Code hooks into the user's settings.
  They execute local code and enforce the inbox/vault/ticket gates.
- **Addons** — disk addons under `~/.godpack-addons/` are trusted local code;
  installing an addon is equivalent to running it.
- **Harness permissions** — `full` mode uses
  `--dangerously-skip-permissions`. `gated` mode (config `permissions`)
  runs without that flag: the PermissionRequest hook creates a pending
  request (0600 under `~/.godpack/permissions/pending/`) and a card in
  Telegram/web; the owner's answer sends keys to the pane. The hook never
  decides on its own; first answer wins; stale answers (> 1 h) require
  re-confirmation.
- **Access policy** — the additive `permissions` section sets agent
  autonomy per project/session and pin grants. Safe pins are allowed by
  default; dangerous pins (`http`, `shell`, `fs`) are denied unless
  explicitly granted. Every policy change is written to
  `~/.godpack-logs/access.jsonl`.
- **External API tokens** — integrations use scoped tokens in
  `~/.godpack/tokens/<id>.json` (0600, files with looser permissions are
  rejected) with `{projects, pins}` scopes; the secret is stored as
  SHA-256 and shown once. Revoke with `godpack access token revoke`.
- **Outbound traffic** — only Telegram (your bot) and whatever the configured
  harness/backend talks to. There is no telemetry.

## Out of scope

- Vulnerabilities in third-party harnesses, model providers, Telegram, or tmux
- Misconfiguration of the user's own bot, group, or host permissions
- Reports that require an already-compromised local account

## Safe defaults we intend to keep

- No telemetry, no analytics, no external server.
- Secrets are never written to logs by godpack itself.
- Generated config is `0600`; the bot authorizes exactly one chat.
- Dangerous pins are denied by default and have no providers in 0.1.
- External tokens require at least one explicit pin scope and are revocable
  individually; owner/UI API remains loopback+token only.
- The web UI never binds to a non-loopback address.
