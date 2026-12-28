---
type: overview
title: Ethos wiki quickstart
description: Entry point to the ethos wiki — what ethos is, how other tools consume it through the CLI, MCP server and filesystem, the command groups, and a map from common tasks to the page that covers them.
tags: [quickstart, overview, navigation]
verified:
  - by: openwiki/0.9.0
    at: 2026-12-28T21:55:43.843Z
sources:
  - id: openwiki-source-8037e2358a2c4f9b2c722a11
    resource: repo://AGENTS.md
  - id: openwiki-source-21aad5caaa2643beccbae8dd
    resource: repo://cmd/ethos/mission.go
  - id: openwiki-source-b29409267832321d4cef5d29
    resource: repo://cmd/ethos/pipeline.go
  - id: openwiki-source-52ebe0bda53d807c6e39db7f
    resource: repo://cmd/ethos/provenance.go
  - id: openwiki-source-fce44bc9d28fdcac1fb0f41f
    resource: repo://cmd/ethos/root.go
  - id: openwiki-source-48ffea9e09bc403e28879b5b
    resource: repo://cmd/ethos/seed.go
  - id: openwiki-source-70991026f1538e8215a8789e
    resource: repo://docs/development.md
  - id: openwiki-source-23775c3de52f3ab95a13cb8b
    resource: repo://README.md
generated: { by: "claude-code", at: "2026-12-28T21:55:43.843Z" }
---

# Ethos wiki quickstart

Ethos is a single Go binary (`cmd/ethos`) that gives humans and AI agents a
named identity and role, runs delegated agent work under a written mission
contract that a second agent reviews, and logs every tool call and links it
to the commits it produced. Multi-stage work starts from a pipeline, a
template that creates one mission per stage. Ethos runs locally with no
server or cloud service.

## How ethos is used

Other tools integrate with ethos in three ways, never as a Go library:

- **CLI** — `ethos <command>`, built with cobra. Commands are grouped as
  Identity, Attributes, Session, Mission and Admin; `mission`, `pipeline`
  and `provenance` are in the Mission group. `--json` is a root flag that
  every command accepts; data commands such as `mission` and `pipeline`
  honour it, while `completion`, `seed` and `serve` ignore it.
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
| Start multi-stage work, or change pipeline templates and mission types | [Pipelines and mission types](missions/pipelines-and-archetypes.md) |
| Understand what `write_set` blocks and the verifier tool deny | [Write-set and verifier enforcement](missions/write-set-and-verifier-enforcement.md) |
| Change the audit log, sealing or salvage | [Audit log and sealing](audit/audit-log-and-sealing.md) |
| Decide where a file belongs, or worktree behavior | [Storage layout and roots](storage/storage-layout.md) |
| Change how old layouts are upgraded | [Automatic storage upgrade](storage/autorepair.md) |
| Publish mission records, pass the provenance check on a pull request, or verify a squash merge | [Provenance, publication and export](operations/provenance-and-publication.md) |
| Change `ethos doctor`, ADRs or diagnostic logging | [Doctor, ADRs and diagnostics](operations/doctor-and-diagnostics.md) |
| Run or extend tests and quality gates | [Testing and quality gates](testing/quality-gates.md) |

## Development basics

- Build with `make build`; install with `make install`. Reconnect the ethos
  MCP server after installing; a running `ethos serve` keeps the old binary.
- `make check` is the required gate. Product changes are also demonstrated
  through the built CLI, MCP or hook entry point.
- A pull request that changes code carries its mission records
  (`ethos mission publish`), or a commit trailer
  `Ethos-Provenance-Exempt: <reason>`; CI runs `ethos provenance check`.
- Changes to mission lifecycle states or guards update
  `docs/spec-mission-lifecycle.tex` in the same PR.
- Repository data intended for git goes under `.punt-labs/ethos/`; anything
  ignored goes under `.punt-labs/local/ethos/`.

Governing documents: `AGENTS.md` (workflow), `docs/development.md`
(engineering reference), `DESIGN.md` (ADRs), `docs/storage-layout.md`
(storage contract), `prfaq.tex` (product vision).
