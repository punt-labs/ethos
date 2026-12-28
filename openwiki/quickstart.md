---
type: overview
title: Ethos wiki quickstart
description: Entry point to the ethos wiki — what ethos is, how other tools consume it through the CLI, MCP server and filesystem, the first commands to run, and a map from common tasks to the page that covers them.
tags: [quickstart, overview, navigation]
verified:
  - by: openwiki/0.9.0
    at: 2026-12-28T08:05:38.863Z
sources:
  - id: openwiki-source-8037e2358a2c4f9b2c722a11
    resource: repo://AGENTS.md
  - id: openwiki-source-21aad5caaa2643beccbae8dd
    resource: repo://cmd/ethos/mission.go
  - id: openwiki-source-fce44bc9d28fdcac1fb0f41f
    resource: repo://cmd/ethos/root.go
  - id: openwiki-source-48ffea9e09bc403e28879b5b
    resource: repo://cmd/ethos/seed.go
  - id: openwiki-source-70991026f1538e8215a8789e
    resource: repo://docs/development.md
  - id: openwiki-source-3c0bb4b1fa9a7173d0b90953
    resource: repo://docs/user-guide.md
  - id: openwiki-source-ee62f2ee28f85556361742d0
    resource: repo://internal/seed/seed_test.go
  - id: openwiki-source-032b90c3400ca489e915c3f4
    resource: repo://plugin/commands/pipeline.md
  - id: openwiki-source-23775c3de52f3ab95a13cb8b
    resource: repo://README.md
generated: { by: "openwiki/0.9.0", at: "2026-12-28T08:05:38.863Z" }
---

# Ethos wiki quickstart

Ethos is a single Go binary (`cmd/ethos`) that is a command line, an MCP
server and a Claude Code plugin. It gives AI coding agents a named identity and
role, runs each piece of delegated work under a written mission contract that
a second agent reviews and that limits which files the worker may change, and
logs every tool call, linking calls to the commits they produced. It runs
locally with no server or cloud service.

## First commands

The README's Quick Start runs in this order:

1. `ethos setup` creates your identity, an agent identity named `claude`, and a
   starter team.
2. `ethos enable --scope project` turns ethos on for everyone who clones the
   repository, writing files to commit and Git hooks that add commit trailers.
   Plain `ethos enable` turns it on for you alone.
3. `ethos mission pipeline instantiate build ... --dry-run` previews the
   `build` pipeline without creating anything. In Claude Code the plugin's
   `pipeline` tool, or `/ethos:pipeline` (`list`, `show`, `pick`, `start`), does
   the same.

`ethos seed` deploys the starter roles, talents and skills to the global
directories. Mission types and pipeline templates are built into the binary and
are not written by seed; copies an earlier seed wrote, such as the withdrawn
gstack skills, are removed unless you edited them. See
[Enable, seed and host files](integrations/enable-seed-and-host-files.md).
There are twelve built-in pipeline templates, from `conceive` to `release`; see
[Pipelines and archetypes](missions/pipelines-and-archetypes.md).

## How ethos is used

Other tools integrate with ethos in three ways, never as a Go library:

- **CLI** — `ethos <command>`, built with cobra. Commands are grouped as
  Identity, Attributes, Session, Mission and Admin. `--json` is a root
  persistent flag that every command accepts; data commands such as `mission`
  honour it, while `completion` (prints a shell script), `seed` (prints
  per-file text lines), `serve` and `ui` never read it.
- **MCP server** — `ethos serve`, a stdio server the Claude Code plugin
  starts.
- **Filesystem** — repository records under `.punt-labs/ethos/` and global
  data under `~/.punt-labs/ethos/`, which tools such as Vox, Beadle and Biff
  may read directly.

The same binary also handles Claude Code hook events (`ethos hook <event>`)
and git hooks (audit seal at pre-commit, provenance trailers at commit-msg).

## Where to go for a task

| Task | Page |
|---|---|
| Understand the packages and entry points | [Architecture overview](architecture/overview.md) |
| Change how an identity, persona or attribute is resolved | [Identity and resolution](concepts/identity-and-resolution.md) |
| Work with roles, teams, bundles or `ethos vendor` | [Layered stores, bundles and vendoring](concepts/layered-stores-bundles-vendor.md) |
| Debug the session roster or `ethos session iam` | [Sessions](concepts/sessions.md) |
| Change a Claude Code hook or generated agent file | [Claude Code hooks](hooks/claude-code-hooks.md) |
| Change `ethos enable`, `seed` or edits to `CLAUDE.md` and settings | [Enable, seed and host files](integrations/enable-seed-and-host-files.md) |
| Add or change an MCP tool | [MCP server](integrations/mcp-server.md) |
| Change mission contracts, results, rounds or close/abandon | [Mission contracts and lifecycle](missions/contracts-and-lifecycle.md) |
| Use or change pipelines and archetypes | [Pipelines and archetypes](missions/pipelines-and-archetypes.md) |
| Understand what `write_set` blocks and the verifier tool deny | [Write-set and verifier enforcement](missions/write-set-and-verifier-enforcement.md) |
| Change the audit log, sealing or salvage | [Audit log and sealing](audit/audit-log-and-sealing.md) |
| Decide where a file belongs, or worktree behavior | [Storage layout and roots](storage/storage-layout.md) |
| Change how old layouts are upgraded | [Automatic storage upgrade](storage/autorepair.md) |
| Publish mission records or verify a squash merge | [Provenance, publication and export](operations/provenance-and-publication.md) |
| Change `ethos doctor`, `ethos ui` or ADRs | [Doctor, UI and diagnostics](operations/doctor-ui-and-diagnostics.md) |
| Run or extend tests and quality gates | [Testing and quality gates](testing/quality-gates.md) |

## Development basics

- Build with `make build`; install with `make install`. Reconnect the ethos
  MCP server after installing; a running `ethos serve` keeps the old binary.
- `make check` is the required gate. Product changes are also demonstrated
  through the built CLI, MCP or hook entry point.
- Delegated development work starts from a pipeline (the `pipeline` MCP tool or
  `ethos mission pipeline instantiate`), one mission per stage, with workers and
  evaluators taken from the table in `docs/development.md`.
- Changes to mission lifecycle states or guards update
  `docs/spec-mission-lifecycle.tex` in the same PR.
- Repository data intended for git goes under `.punt-labs/ethos/`; anything
  ignored goes under `.punt-labs/local/ethos/`.

Governing documents: `AGENTS.md` (workflow), `docs/development.md`
(engineering reference), `docs/user-guide.md` (day-to-day use), `DESIGN.md`
(ADRs), `docs/storage-layout.md` (storage contract), `prfaq.tex` (product
vision).
