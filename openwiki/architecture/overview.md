---
type: architecture
title: Architecture overview
description: How ethos is built — one Go binary reached through a CLI, a stdio MCP server, Claude Code plugin hooks and git hooks — and how a request flows from each entry point into the internal packages.
tags: [architecture, cli, mcp, hooks, plugin, packages]
verified:
  - by: openwiki/0.9.0
    at: 2026-12-28T08:05:38.863Z
sources:
  - id: openwiki-source-ca6cb4b1a14fd7969dfae3ec
    resource: repo://CHANGELOG.md
  - id: openwiki-source-f5f9e0f70b695c3010a39564
    resource: repo://cmd/ethos/hook.go
  - id: openwiki-source-ad218db1ae0e9357829c0aa1
    resource: repo://cmd/ethos/main.go
  - id: openwiki-source-f47a285494a2732f0960f8d8
    resource: repo://cmd/ethos/serve.go
  - id: openwiki-source-f2e16e824aa1f6d11ac21be5
    resource: repo://cmd/ethos/subprocess_test.go
  - id: openwiki-source-8eee8043a10df1edb093a337
    resource: repo://internal/mcp/enablement_tools.go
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
generated: { by: "openwiki/0.9.0", at: "2026-12-28T08:05:38.863Z" }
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
   `feature-use` are never short-circuited (usage counting must work where
   `/ethos:enable` is typed while ethos is off). When the operator kill switch
   (`~/.punt-hooks-kill`) exists, `subagent-stop` and `post-edit` also skip the
   dormant exit and handle the kill themselves.
3. `unknownGroupCommand` turns a stray word after a command group into a usage
   error, because cobra would otherwise print help and exit 0.
4. `rootCmd.Execute()`. The root command's `PersistentPreRunE` is
   `establishRoots`, which locates the repository store before any command runs.

Exit codes are deliberate: `failClosed` (the audit seal blocking a commit) and
cobra usage errors exit 2; other errors exit 1; `silentError` exits non-zero
without printing a second message because the command already reported.

Commands are grouped for help output into Identity, Attributes, Session,
Mission and Admin (`cmd/ethos/root.go`).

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

`Handler.RegisterTools` registers the enablement tools (`enablement` and
`status`), identity, ext, session, doctor and the attribute tools
unconditionally, and the role, team, mission (plus its `pipeline` companion),
ADR and vendor tools only when their stores or runner are configured. `ethos
serve` supplies all of them, so a served handler exposes the full set. The
old standalone `enable` and `disable` MCP tools are gone: one `enablement` tool
takes `action` `enable` or `disable` (with `scope` `project` or `local`, and
the project-only `opt_out` / `clear_opt_out` flags), and `status` reports the
checkout's effective state. When a call changes that state, the result carries
a notice that the startup instructions no longer describe the checkout.

Every registered tool goes through `addLocatedTool`, which locates the store
once per call and then gates the call. Unless the tool is `enablement`,
`status` or `doctor` (they run while ethos is off), the gate returns the
checkout's state as an error when ethos is off there, runs the repair gate
(`ensure`, which can convert a legacy layout and appends a one-line report),
and then requires ethos to be enabled. `session` and `doctor` are exempt from
the store-failure guard; every other tool is guarded. The plugin manifest
(`plugin/.claude-plugin/plugin.json`) declares the server as
`{"command": "ethos", "args": ["serve"]}`, so it runs whichever `ethos` is on
`PATH`. Installing a new binary does not restart a running server.

### Claude Code hooks

`plugin/hooks/hooks.json` wires SessionStart, SubagentStart, SubagentStop
(30-minute timeout), SessionEnd, PreCompact, PreToolUse (the `pre-tool-use`
verifier allowlist, plus `feature-use` for the `Skill` tool),
UserPromptExpansion (`feature-use`) and PostToolUse (`audit-log`, plus
`suppress-output` for the plugin's own MCP tools) to shell shims.
`feature-use` only counts ethos skill and slash-command use. Each shim exits 0 immediately when `~/.punt-hooks-kill` exists,
when `~/.punt-labs/ethos` is absent, or when `ethos` is not on `PATH`. It then
reads the whole payload from stdin in bash with a 10-second deadline (Go cannot
read Claude Code's inherited stdin reliably on Linux, DES-029), pipes it to
`ethos hook <event>`, sends stderr to `~/.punt-labs/ethos/hook-errors.log`, and
ignores the exit status. A hook failure therefore never blocks Claude Code.

### Plugin commands and skills

The plugin's slash commands in `plugin/commands/` are `enable`, `disable`,
`pipeline` and `team`, each with a `-dev` variant. The per-entity admin slash
commands (`/ethos:ext`, `identity`, `personality`, `role`, `session`, `talent`
and `writing-style`) were removed; the `ethos` CLI commands and MCP tools of
those names are unchanged. The `gstack` team bundle and its six plugin skills
are also gone: `ethos seed` no longer deposits them and removes unmodified
copies an earlier seed left.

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
| Surfaces | `mcp`, `doctor`, `ui`, `diagnostic` |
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
