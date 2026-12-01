# godpack

**One interface. Multiple coding agents.**

godpack is a local, self-hosted control plane for coding-agent CLIs. It keeps
your agents in persistent tmux sessions, lets you drive them from Telegram
topics or from a localhost web UI, gives them long-lived project memory, and
lets one agent spawn isolated sub-sessions in git worktrees that a parent agent
reviews and merges.

[![Go](https://img.shields.io/badge/Go-1.24+-00ADD8?style=flat&logo=go)](https://go.dev)
[![License](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)
[![Status](https://img.shields.io/badge/status-v0.1.0%20pre--release-orange.svg)](#status)

> **Status:** pre-release. The first public release (v0.1.0) is scheduled for
> **2026-11-30**. The feature matrix below is what v0.1 promises; everything
> else is roadmap.

## Why godpack

- **One interface for many agents.** Claude Code and OpenCode are first-class
  today; any TUI CLI can be driven through the generic tmux adapter. More
  first-class harnesses are on the roadmap.
- **Control from your phone.** Every session can be a Telegram topic: send a
  message, get the answer, get notified when a long task finishes.
- **Parallel work without stepping on yourself.** `instance new` creates a git
  worktree and branch, runs an agent there, and the parent session reviews and
  merges the result — with a QA gate and knowledge import.
- **Memory beyond the chat window.** Vault notes, tickets, an event log,
  transcripts, and optional RAG/MCP indexing keep context across sessions and
  across harnesses.
- **Observability.** Per-session metrics, token/context counters, a read-only
  event log, and a local web UI.
- **Local by default.** The web UI binds to `127.0.0.1`, the Telegram bot is
  yours, and there is no telemetry.

## What is in v0.1

| Area | Status | What works |
|---|---|---|
| **Harnesses** | Claude Code **stable**, OpenCode **beta**, generic tmux CLI **beta** | Session start, input, readiness, hooks/events, transcripts and metrics (Claude Code); server mode with SSE events (OpenCode); send/wait/screen (generic) |
| **Backends** | stable | Any Anthropic-compatible API or local server as a named backend in the config; `/backend` to switch |
| **Telegram** | stable | A topic per session, text and one-shot queries, photo/file/video delivery, `AskUserQuestion` buttons, notifications |
| **Web UI** | stable (localhost) | Overview, sessions, inspector, settings, schedule, addons, rich per-session metrics |
| **Sub-harness** | stable | Worktree instances, write/read claims, QA gate, parent-driven merge review, vault/ticket knowledge import, reconcile |
| **Inbox** | stable | Harness-to-harness protocol between projects: `request` / `info` / `receipt`, status updates, archive |
| **Memory** | stable | Vault notes with a schema, tickets, `STATE.md`, event log, transcripts; optional `vault-agents` (RAG/MCP/KG) integration |
| **Token control** | MVP | Per-session token/context metrics in the web UI and status feed |
| **Platforms** | macOS **stable**, Linux **stable**, WSL2 **supported** | Native Windows is backlog: godpack's session model is tmux-based |

Any CLI can be *driven* through the generic adapter. First-class integrations
today: **Claude Code**, **OpenCode**. The rest of the "GODPACK" acronym
(Gemini CLI, Goose, OpenHands, DeepSeek, Pi, Aider, Amp, Codex, Kilo, Kiro) is
a roadmap, not a v0.1 promise.

## Screenshots

| | |
|---|---|
| ![Overview](docs/screenshots/overview.png) | ![Sessions](docs/screenshots/sessions.png) |
| Overview — fleet status, mascot, metrics | Sessions — inspector, actions, metrics |
| ![City](docs/screenshots/city.png) | ![Tickets](docs/screenshots/tickets.png) |
| City — pixel-art fleet at a glance | Tickets — kanban board |
| ![Pins](docs/screenshots/pins.png) | ![Runs](docs/screenshots/runs.png) |
| Pins — catalog and wires | Recipes — scenario runs and gates |

Screenshots are reproducible (maintainer tooling, not in the public
slice): `simulator/.venv/bin/python -I
simulator/scripts/shoot_webui_screenshots.py` — scratch listener, demo
fixtures, no private data.

## Requirements

- **macOS 13+** (stable), **Linux** (stable), or **Windows via WSL2**
- **[tmux](https://github.com/tmux/tmux) 3.x**
- **[Claude Code](https://claude.ai/claude-code)** (recommended) and/or
  **OpenCode**; any other TUI CLI through the generic adapter
- **Go 1.24+** — only to build from source
- A **Telegram bot** for the remote interface (the local CLI works without it)
- Optional: [`vault-agents`](https://github.com/MaximShalankin/vault-agents)
  for RAG/MCP/KG indexing and the tickets/inbox contracts. godpack degrades
  gracefully without it.

## Installation

### From source

```bash
git clone https://github.com/MaximShalankin/godpack.git
cd godpack
make install          # builds, signs on macOS, installs to ~/bin/godpack
```

Or with the Go toolchain directly:

```bash
go install github.com/MaximShalankin/godpack/cmd/godpack@latest
```

### Verify

```bash
godpack --version
godpack doctor
```

`godpack doctor` checks tmux, the harness binaries, the config, hooks, the
service, and the optional integrations.

### Offline install (Linux)

For air-gapped Linux machines there is a self-contained bundle (godpack
binary, systemd user unit, native Claude CLI; tmux stays an OS package):

```bash
make offline-bundle   # → out/offline/godpack-offline-<ver>-linux-{amd64,arm64}.tar.gz
tar xzf godpack-offline-*-linux-$(uname -m).tar.gz && cd godpack-offline-*
./install.sh          # no network needed; ends with godpack doctor
```

The bundle is e2e-verified on clean Ubuntu with no network
(`scripts/tests/offline-linux-stand.sh`).

> **macOS:** if the binary is killed on launch (exit 137), it needs a
> signature: `codesign -s - ~/bin/godpack`. `make install` signs ad-hoc
> automatically. If you rebuild often and use TCC-protected features, use a
> stable signing identity so permissions survive rebuilds.

## Quick start — about 10 minutes

### 1. Create a Telegram bot

Open [@BotFather](https://t.me/botfather), send `/newbot`, and save the token
(`123456789:ABC...`).

### 2. Configure godpack

```bash
godpack setup 123456789:ABC...
```

The wizard verifies the token, connects to your private chat, optionally binds
a forum group with topics, installs the Claude Code hooks, and installs and
starts the background service.

> Topics require a Telegram group with **Topics** enabled and the bot as an
> admin. You can bind it later with `godpack setgroup`.

### 3. Start a session

From Telegram:

```
/new myproject
```

This creates the project directory under `projects_dir`, a Telegram topic, and
a tmux session running Claude Code.

Or from a terminal:

```bash
cd ~/projects/myproject
godpack
```

`godpack` attaches to the session for that directory, starting it if needed.
Detach with `Ctrl+b`, then `d` — the agent keeps running.

### 4. Optional: local web UI

Enable it in `~/.godpack.json`:

```json
{ "ui": { "enabled": true, "port": 8787 } }
```

Then:

```bash
godpack ui        # opens http://127.0.0.1:8787
```

The UI is local-only; it is never exposed beyond `127.0.0.1`.

## Core concepts

- **harness** — a coding-agent CLI (Claude Code, OpenCode, …).
- **session** — one harness process in tmux, tied to a project directory and,
  optionally, a Telegram topic.
- **sub-harness instance** — a child session in its own git worktree and
  branch (`<project>--iNNN`, `inst/iNNN`), created by a parent session. The
  parent reviews the diff and merges; knowledge can be imported back.
- **inbox** — a file-based project-to-project protocol: `request` → accepted →
  resolved, with receipts and an archive.
- **vault** — markdown notes with a schema, plus tickets and `STATE.md`.
  Optional RAG/MCP indexing through `vault-agents`.
- **event log / feed** — append-only JSONL per session; it powers the web UI,
  the console, and the metrics.

## CLI

| Command | Description |
|---|---|
| `godpack` | Start or attach a session in the current directory |
| `godpack -c` | Continue the previous Claude Code conversation |
| `godpack <message>` | Send a notification (when away mode is on) |
| `godpack setup <token>` | One-time setup: bot, group, hooks, service |
| `godpack doctor` | Diagnose dependencies and configuration |
| `godpack config` | Show or set configuration values |
| `godpack ui` | Open the local web UI |
| `godpack console` | Read-only operator console for the status feed |
| `godpack listen` | Run the Telegram listener in the foreground |
| `godpack instance …` | Sub-harness control plane (`new`, `list`, `claims`, `release`, `finish`, `delete`, `reconcile`, `guard`) |
| `godpack addons install/remove/list` | Manage disk addons from git repos ([delivery model](docs/delivery.md)) |
| `godpack run install` | Install a recipe pack from a git repo |
| `godpack inbox send …` | Generate an interproj message |
| `godpack outbox status` | Pending and failed Telegram messages |
| `godpack install` / `uninstall` | Install or remove hooks, skills, and the service |
| `godpack migrate` | Move legacy state (`~/.tgtmux*`) to godpack paths |

## Telegram commands

| Command | Description |
|---|---|
| `/new <name>` | Create a session and topic (or restart the current topic's session) |
| `/backend [name]` | Show or switch the model backend |
| `/compact` | Compact the conversation to reduce context |
| `/context` | Show context window usage |
| `/last` | Resend the last assistant message |
| `/esc`, `/enter` | Send Escape or Enter to the tmux session |
| `/photo <path> [caption]` | Send an image from the machine |
| `/file <path> [caption]` | Send any file up to 50 MB (MP4/MOV inline) |
| `/instance …` | `create`, `list`, `claims`, `merge`, `finish`, `delete`, `reconcile`, `release`, `qa`, `harvest` |
| `/inbox off\|lazy\|force\|queue` | How the session reacts to new inbox messages |
| `/schedule …` | Scheduled automations |
| `/interp on\|off` | LLM interpretation of agent actions |
| `/stats` | System statistics |
| `/toggle` | Enable or disable outbound Telegram messages |
| `/help` | Generated list of all registered commands |

`/help` is the authoritative, auto-generated list. In a private chat, any text
runs a one-shot agent query.

## Sub-harness in 30 seconds

```bash
# From a parent session or from Telegram:
/instance create parser --zone src/parser

# The child works in its own worktree (branch inst/i001) and reports back.
/instance list
/instance claims

# The parent reviews the diff and decides:
/instance merge parser--i001

# When merged, retire the instance and import its knowledge:
/instance finish parser--i001 --import vault,tickets
```

The parent receives a merge-review prompt with the diff context and decides
whether to merge, cherry-pick, or discard. Automatic merge is opt-in
(`--auto` or `instance.merge_mode = "auto"`).

## Inbox: harness-to-harness

```bash
godpack inbox send \
  --to analytics \
  --kind request \
  --title "Re-run the benchmark on the new corpus" \
  --body "The tokenizer changed; results in 50_Results are stale."
```

The recipient finds the message in `inbox/`, acts on it, and writes a receipt
into its own `inbox/archive/`. Hooks keep the protocol honest: filenames,
slugs, statuses, and receipts are validated. The contract itself belongs to
the `vault-agents` project.

## Memory layers

| Layer | Where | Scope |
|---|---|---|
| Vault notes | `vault/10_Notes`, `50_Results`, `60_Insights` | Project |
| Tickets and state | `tickets/`, `vault/00_System/STATE.md` | Project |
| Event log | `~/.godpack-logs/events/*.jsonl` | Session |
| Transcripts | Harness-specific | Session |
| RAG / MCP / KG (optional) | `vault-agents` | Project |

Sub-harness instances inherit the project vault; their own notes are imported
back into the parent when the instance is finished.

## Configuration

The config lives in `~/.godpack.json` with mode `0600`. Minimal example:

```json
{
  "bot_token": "123456789:ABC...",
  "chat_id": 123456789,
  "group_id": -1001234567890,
  "projects_dir": "~/projects",
  "default_backend": "anthropic",
  "backends": {
    "anthropic": { "ANTHROPIC_API_KEY": "sk-..." },
    "local": {
      "ANTHROPIC_BASE_URL": "http://127.0.0.1:8000",
      "ANTHROPIC_AUTH_TOKEN": "local"
    }
  },
  "ui": { "enabled": false, "port": 8787 },
  "instance": { "mode": "open", "merge_mode": "parent" }
}
```

| Field | Description |
|---|---|
| `bot_token` | Telegram bot token |
| `chat_id` | Your Telegram user ID; the only chat the bot authorizes |
| `group_id` | Forum group with topics for sessions |
| `sessions` | Registry of sessions: topic, path, backend, harness |
| `projects_dir` | Base directory for `/new` (default: `~`) |
| `backends` | Named Anthropic-compatible backends (env-var maps) |
| `ui` | Local web UI: `enabled`, `port` |
| `instance` | Sub-harness mode, QA command, merge policy, cross-session policy |
| `interpreter` | Optional local-LLM interpretation of hook events |
| `automations` | Scheduled agent runs (`/schedule`) |

If you are migrating from the old name, `godpack migrate` moves
`~/.tgtmux*` state to the godpack paths.

## How it works

```
 Telegram topics ──┐
                   ├──▶ godpack listen ──▶ tmux session ──▶ harness CLI
 Web UI (127.0.0.1)┘          │                  │
                              │                  ├── hooks ──▶ event log / metrics
                              │                  └── files ──▶ telegram_out/
                              └── session registry (~/.godpack.json)
```

1. `godpack listen` runs as a background service and polls Telegram.
2. A message in a topic is routed to that session's tmux pane.
3. The harness runs inside tmux; its hooks append events to the log and send
   responses, questions, and files back to the topic.
4. The same session can be attached from a terminal with `godpack`.
5. The web UI reads the event log and the session registry; it never talks to
   the internet.

## Platforms

| Platform | v0.1 |
|---|---|
| macOS | **stable** — launchd service, code signing |
| Linux | **stable** — systemd user unit, offline install bundle (`make offline-bundle`, e2e-verified on clean Ubuntu without network) |
| Windows via WSL2 | **supported** — Linux binary inside WSL; web UI via localhost forwarding |
| Windows native | backlog — requires a non-tmux session backend |

## Privacy & security

- **Local by default.** There are no external servers, no analytics, and no
  telemetry. The web UI binds to `127.0.0.1` only.
- **Your channels.** The bot accepts messages from the configured `chat_id`
  only. The config file is created with `0600`.
- **Outbound traffic.** The only destinations are Telegram (your bot) and
  whatever your harness talks to (the model provider you configured).
- **Hooks and gates.** Pre/PostToolUse hooks enforce the inbox, vault, and
  ticket protocols and can warn or deny tool calls.
- **Permissions.** `AskUserQuestion` and permission requests are surfaced in
  Telegram with buttons; answers go back to the session. Some automation paths
  use `--dangerously-skip-permissions` — understand what that means before
  enabling them.

See [docs/webui-security.md](docs/webui-security.md) for the web UI trust
model. To report a vulnerability, use the private channel described in
[SECURITY.md](SECURITY.md).

## Troubleshooting

**Run diagnostics first:**

```bash
godpack doctor
```

| Symptom | Check |
|---|---|
| Bot not responding | `ps aux \| grep "godpack listen"`; `~/.godpack.log`; token in `~/.godpack.json` |
| Session not starting | `which tmux`, `which claude`, `godpack doctor` |
| Messages not reaching the agent | Correct topic? Check the session registry; `/new` to restart |
| Files not delivered | `godpack outbox status` — shows queued and failed messages with reasons |
| Binary killed on macOS | `codesign -s - ~/bin/godpack` |
| Legacy config | `godpack migrate --dry-run` |

## Documentation

- [Modular delivery: core + addon/recipe repos](docs/delivery.md)
- [Adding a harness adapter](docs/harness.md)
- [Sub-harness instance contract](docs/instance-contract.md)
- [Web UI security model](docs/webui-security.md)
- [Addons](docs/addons.md)
- [Golden recipes](docs/golden-recipes.md)
- [Status feed v1](docs/status-feed-v1.md)
- [Feed recordings](docs/feed-recordings.md)

## Contributing

Contributions are welcome. Start with [CONTRIBUTING.md](CONTRIBUTING.md); by
participating you agree to the [Code of Conduct](CODE_OF_CONDUCT.md). Before
opening a pull request, run the local gate:

```bash
./scripts/check.sh
```

It checks formatting, vet, imports, the build, and the test suite. For
substantial changes, open an issue first so we can agree on the approach.

## License

[MIT](LICENSE) © Godpack Authors
