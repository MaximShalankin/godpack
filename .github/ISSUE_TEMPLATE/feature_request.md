---
name: Feature request
about: Suggest an idea or a new capability
title: ""
labels: enhancement
assignees: ""
---

## Problem

<!-- What are you trying to do that godpack does not support today?
     Describe the workflow, not just the missing command. -->

## Proposed solution

<!-- What would you like to happen? If you have a concrete design in mind,
     sketch the CLI/Telegram/config surface. -->

## Alternatives considered

<!-- Other tools, workarounds, or approaches you have tried. -->

## Scope check

- Is this about a **new harness adapter**? See `docs/harness.md` — adapters
  follow the `Harness`/`Session` contract and can live outside the core.
- Is this about a **new addon**? See `docs/addons.md` — disk addons do not
  require a core change.
- Does it affect the **memory/inbox contracts**? Those belong to the
  `vault-agents` project and should be raised there first.
