---
type: architecture
title: Architecture overview
description: How ethos is built — one Go binary reached through a CLI, a stdio MCP server, Claude Code plugin hooks and git hooks — and how a request flows from each entry point into the internal packages.
tags: [architecture, cli, mcp, hooks, plugin, packages]
verified:
  - by: openwiki/0.9.0
    at: 2026-12-28T21:55:43.843Z
sources:
  - id: openwiki-source-f5f9e0f70b695c3010a39564
    resource: repo://cmd/ethos/hook.go
  - id: openwiki-source-ad218db1ae0e9357829c0aa1
    resource: repo://cmd/ethos/main.go
  - id: openwiki-source-883832273bc60685333fdfdb
    resource: repo://cmd/ethos/serve_instructions.go
  - id: openwiki-source-f47a285494a2732f0960f8d8
    resource: repo://cmd/ethos/serve.go
  - id: openwiki-source-44648b4bdfb46f41414b914b
    resource: repo://internal/mcp/store_guard.go
  - id: openwiki-source-a874da3f164c6c2a74d8a23a
    resource: repo://internal/mcp/tools.go
  - id: openwiki-source-983ee1e3d7bec6683235a129
    resource: repo://plugin/.claude-plugin/plugin.json
  - id: openwiki-source-397e0f2a43dbd2bbd39358d0
    resource: repo://plugin/hooks/hooks.json
  - id: openwiki-source-12548b8b50cd343fe2724e86
    resource: repo://plugin/hooks/session-start.sh
generated: { by: "claude-code", at: "2026-12-28T21:55:43.843Z" }
---

# Architecture overview

Ethos is a single Go binary, `ethos`, built from `cmd/ethos`. Every integration
reaches the same binary; there is no long-running daemon and no Go library API
for consumers. Other tools integrate through the CLI, through MCP, or by reading
ethos's files directly (see `docs/development.md`, "Design Invariants").

## Entry points

| Entry point | How it is reached | Code |
|---|---|---|
| CLI | `ethos <command>` from a shell or script | `cmd/ethos/*.go`, cobra commands under `rootCmd` |
| MCP server | `ethos serve` over stdio, launched by the Claude Code plugin | `cmd/ethos/serve.go`, `internal/mcp` |
| Claude Code hooks | Bash shims in `plugin/hooks/*.sh` pipe the hook payload into `ethos hook <event>` | `plugin/hooks`, `cmd/ethos/hook.go`, `internal/hook` |
| Git hooks | `pre-commit.sh` and `commit-msg.sh`, embedded in the `plugin/hooks` Go package and chained into a repo's `.git/hooks` by `ethos enable` | `plugin/hooks/embed.go`, `internal/githook`, `internal/enable` |
| OpenCode harness | `opencode.json` and `.opencode/` agents, commands and skills used to develop ethos itself | `.opencode/`, `docs/opencode-workflow.md` |

### CLI process

`main()` in `cmd/ethos/main.go` runs in a fixed order:

1. `hook.RunHandoffSandbox()` and `startLogging()`.
2. `dormantHook(os.Args[1:])`: if the command is an `ethos hook …` subcommand
   and the current checkout does not have ethos enabled, the process exits 0
   without running the handler. Help, `--probe`, `stdin-watchdog` and
   `feature-use` are never short-circuited; `feature-use` only counts usage,
   and `/ethos:enable` is typed where ethos is off.
3. `unknownGroupCommand` turns a stray word after a command group into a usage
   error, because cobra would otherwise print help and exit 0.
4. `rootCmd.Execute()`. The root command's `PersistentPreRunE` is
   `establishRoots`, which locates the repository store before any command runs.

Exit codes are deliberate: `failClosed` (the audit seal blocking a commit) and
cobra usage errors exit 2; other errors exit 1; `silentError` exits non-zero
without printing a second message because the command already reported.

Commands are grouped for help output into Identity, Attributes, Session,
Mission and Admin (`cmd/ethos/root.go`). `pipeline` and `provenance` are
top-level commands in the Mission group.

### MCP server

`ethos serve` (`runServeImpl`) builds an `mcp-go` stdio server named `ethos`
with the same version string the CLI reports. It locates the repository store
once at startup and then again on every tool call (`h.RelocateStore`), so
repairing `.git`, entering a repository, or running `enable` takes effect
without restarting the server. If the store cannot be located, guarded tools
refuse writes, and their declared reads run with a note that the answer comes
from the global store only. Two exceptions refuse reads too: the `identity`
and `adr` tools refuse every method, and a bundle or policy configuration
that cannot be honoured makes every guarded method refuse.

The server sends instructions at initialize (`serve_instructions.go`),
because clients such as Claude Code defer MCP tools to their names and the
instructions are where an agent learns why to use them. The text depends on
the checkout: on, off for lack of a marker, off by a personal disable, off by
a committed opt-out, store unusable, or enablement unreadable. It is fixed
when the server starts, so it ends by pointing at the `status` tool.

`Handler.RegisterTools` registers enablement, identity, ext, session, doctor
and the attribute tools unconditionally, and role, team, mission, pipeline,
ADR and vendor tools only when their stores are configured. The `pipeline`
tool shares the mission store. The plugin manifest
(`plugin/.claude-plugin/plugin.json`) declares the server as
`{"command": "ethos", "args": ["serve"]}`, so it runs whichever `ethos` is on
`PATH`. Installing a new binary does not restart a running server.

### Claude Code hooks

`plugin/hooks/hooks.json` wires SessionStart, SubagentStart, SubagentStop
(30-minute timeout), SessionEnd, PreCompact, PreToolUse and PostToolUse to
shell shims. `feature-use.sh` runs on UserPromptExpansion and on PreToolUse
of the Skill tool to count ethos slash commands and skills in use, and
`suppress-output.sh` runs after ethos's own MCP tools. Each shim exits 0 immediately when `~/.punt-hooks-kill` exists,
when `~/.punt-labs/ethos` is absent, or when `ethos` is not on `PATH`. It then
reads the whole payload from stdin in bash with a 10-second deadline (Go cannot
read Claude Code's inherited stdin reliably on Linux, DES-029), pipes it to
`ethos hook <event>`, sends stderr to `~/.punt-labs/ethos/hook-errors.log`, and
ignores the exit status. A hook failure therefore never blocks Claude Code.

## Package map

`cmd/ethos` is thin: it parses flags, builds stores, and calls into
`internal/`. The main groups:

| Area | Packages |
|---|---|
| Identity graph | `identity`, `attribute`, `resolve`, `role`, `team`, `bundle`, `vendor`, `repomiss`, `schema` |
| Sessions | `session`, `process` |
| Delegation | `mission`, `mcpclass`, `adr` |
| Hooks and audit | `hook`, `audit`, `lineguard`, `redact`, `auditimport`, `agentmark`, `pluginskill` |
| Storage | `layout`, `gitenv`, `autorepair`, `repair`, `provenance` |
| Host-file writers | `enable`, `claudemd`, `githook`, `claudesettings`, `textscan`, `seed` |
| Surfaces | `mcp`, `doctor`, `diagnostic`, `plugincommand` |
| Build tools | `cmd/validate-content`, `cmd/coverage-check`, `cmd/e2e-attribute` |

Several leaf packages exist only to break import cycles while keeping one
source of truth: `repomiss` (missing-entity types shared by stores, vendor and
doctor), `mcpclass` (tool classes shared by the runtime deny and the build-time
check), `lineguard` and `auditimport` (used by both `hook` and `autorepair`).

## Shared request path

Both the CLI and the MCP handler build the same stores from the same located
roots: the identity store, layered attribute/role/team stores, the mission
store and the ADR store. A rule such as the mission role-overlap gate therefore
applies identically whether a mission is created by `ethos mission create` or
by the `mission` MCP tool. Storage placement (store root versus checkout,
shared records versus the local zone) is decided by `internal/layout`; see
[Storage layout and roots](../storage/storage-layout.md).

## Related pages

- [Identities, attributes and resolution](../concepts/identity-and-resolution.md)
- [MCP server and tools](../integrations/mcp-server.md)
- [Claude Code lifecycle hooks and agent generation](../hooks/claude-code-hooks.md)
- [Storage layout and roots](../storage/storage-layout.md)
