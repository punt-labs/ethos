---
type: overview
title: Ethos wiki quickstart
description: Entry point to the ethos wiki — what ethos is, how other tools consume it through the CLI, MCP server and filesystem, the command groups, and a map from common tasks to the page that covers them.
tags: [quickstart, overview, navigation]
verified:
  - by: openwiki/0.9.0
    at: 2026-12-16T14:07:37.229Z
sources:
  - id: openwiki-source-8037e2358a2c4f9b2c722a11
    resource: repo://AGENTS.md
  - id: openwiki-source-fce44bc9d28fdcac1fb0f41f
    resource: repo://cmd/ethos/root.go
  - id: openwiki-source-48ffea9e09bc403e28879b5b
    resource: repo://cmd/ethos/seed.go
  - id: openwiki-source-70991026f1538e8215a8789e
    resource: repo://docs/development.md
  - id: openwiki-source-23775c3de52f3ab95a13cb8b
    resource: repo://README.md
generated: { by: "claude-code", at: "2026-12-16T13:32:04.349Z" }
---

# Ethos wiki quickstart

Ethos is a single Go binary (`cmd/ethos`) that gives humans and AI agents a
named identity and role, runs delegated agent work under a written mission
contract that limits which files the agent may change, and logs every tool
call the agent makes. It runs locally with no server or cloud service.

## How ethos is used

Other tools integrate with ethos in three ways, never as a Go library:

- **CLI** — `ethos <command>`, built with cobra. Commands are grouped as
  Identity, Attributes, Session, Mission and Admin. `--json` is a root flag
  that every command accepts; data commands such as `mission` honour it,
  while `completion`, `seed`, `serve` and `ui` ignore it.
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
- Changes to mission lifecycle states or guards update
  `docs/spec-mission-lifecycle.tex` in the same PR.
- Repository data intended for git goes under `.punt-labs/ethos/`; anything
  ignored goes under `.punt-labs/local/ethos/`.

Governing documents: `AGENTS.md` (workflow), `docs/development.md`
(engineering reference), `DESIGN.md` (ADRs), `docs/storage-layout.md`
(storage contract), `prfaq.tex` (product vision).
