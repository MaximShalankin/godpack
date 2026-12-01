# Contributing to godpack

Thanks for taking the time to contribute. This document covers the local
development loop, the quality gate, and the conventions we follow.

## Before you start

- **Go 1.24+** and **tmux 3.x**
- A harness CLI to test against — **Claude Code** is the primary target;
  OpenCode and the generic tmux adapter are also supported
- A Telegram bot is only needed for the Telegram flows; most of the test suite
  runs without network access

## Development setup

```bash
git clone https://github.com/MaximShalankin/godpack.git
cd godpack
make build            # builds ./godpack (codesigned on macOS)
./godpack doctor
```

Run a single test or package while iterating:

```bash
go test ./internal/... -run TestName -v
```

## Quality gate

Before every pull request, run:

```bash
./scripts/check.sh
```

It runs `gofmt`, `go vet`, the import-lint allowlist, the build, and the test
suite. The suite runs serially (`-p 1`) on purpose: the vault-core contract
check is resource-sensitive under parallel package tests.

**Test isolation.** Tests that touch configuration must not read or write the
real `~/.godpack.json`. Point `HOME` (and `GODPACK_HOME`, if set) at
`t.TempDir()` before loading or saving config. A lookup function must never
call `saveConfig` — that rule exists because it once overwrote a live config.

## Code layout

| Path | What lives there |
|---|---|
| `cmd/godpack/` | `package main`: composition — CLI table, listener wiring, actions, templates. Also keeps legacy domain logic (frozen boundary — see below) |
| `internal/config/` | Config types, load/save, legacy migration |
| `internal/sessions/` | Session registry, backend resolution, metrics |
| `internal/harness/` | Harness boundary: `claudecode/`, `opencode/`, hooks |
| `internal/actions/` | Slash-command registry and dispatch |
| `internal/telegram/` | Bot API types and transport (no wiring) |
| `internal/webui/` | Local web UI (assets embedded) |
| `internal/vault/`, `internal/inbox/`, `internal/contracts/` | Memory and protocol contracts |
| `internal/instances/` | Sub-harness worktrees, claims, manifest |
| `docs/` | Architecture, harness playbook, addons, security |

### Where new code goes

| New thing | Where it goes |
|---|---|
| New core domain | `internal/<domain>` — contract (types, validation, tests) + thin wiring in `cmd/godpack` |
| Optional feature / UI panel | Addon: `internal/addons/<id>` (self-registered via `init()`) or disk addon `~/.godpack-addons/<id>/` — see `docs/addons.md` |
| CLI subcommand | Entry in `cmd/godpack/cmd_table.go` + handler in `cmd_<area>.go` |
| Telegram /action | `internal/actions` via `RegisterAction` |
| External SDK surface | None — godpack is a binary, not a library; do not add `pkg/` |

Rules worth knowing:

- Harness-specific code (`.claude` paths, launching `claude`) stays inside
  `internal/harness/`. Other packages go through the harness interfaces.
- New imports between internal packages must fit the allowlist in
  `scripts/lint_imports.sh`. The gate is fail-closed: a package without a
  line in the `allowed()` map must not import anything from `internal/*`.
  Adding a new internal package = adding its line to the map (default to
  the minimal set; leaves like `paths` are always allowed).
- The `cmd/godpack` ↔ `internal/*` boundary is **frozen** (closed
  Р1; confirmed by the bookworm-root review 2026-11-25): `package main` is
  the orchestrator and keeps its remaining domain logic; mass migration is
  not planned. The `*_shim.go` files stay as the stable seam — a shim may
  be removed only via a dedicated ticket proving zero references outside
  the shim.
- CLI subcommands are registered in `cmd_table.go`, Telegram commands in
  `cmd/godpack/actions.go` through `RegisterAction`.

## Adding a harness adapter

Read [docs/harness.md](docs/harness.md). A new adapter implements the
`Harness`/`Session` interfaces and must pass the conformance tests on the fake
CLI before it is wired into the registry.

## Pull requests

- Keep changes focused; one logical change per PR.
- Describe the behavior change, not just the files touched. If the change is
  user-visible, say how you verified it.
- Add or update tests. Bug fixes should include a regression test.
- Update the docs when behavior or configuration changes.
- Do not commit secrets, tokens, chat IDs, personal paths, or private project
  names. Do not commit local runtime artifacts (`tickets/`, `telegram_out/`,
  event logs) — they are gitignored on purpose. Note: this repository is the
  owner's monorepo, so some godpack-protocol directories (`vault/`, `inbox/`)
  and owner-work directories (`harvest/`, `bugs/`, `simulator/`) ARE tracked
  here — they are excluded from the public artifact instead, which is the
  slice built by `scripts/public_slice.sh`. Do not add new files to those
  directories in PRs.
- Do not add telemetry or network calls that are not strictly needed.

No CLA or DCO is required for v0.1; contributions are accepted under the
project's MIT license.

## Reporting bugs and requesting features

Use the GitHub issue templates. For a bug report, include `godpack --version`,
your OS and harness version, the steps to reproduce, and the relevant part of
`~/.godpack.log` with secrets redacted.

Security issues go through a private channel — see [SECURITY.md](SECURITY.md).

## Code of conduct

By participating you agree to follow the [Code of Conduct](CODE_OF_CONDUCT.md).
