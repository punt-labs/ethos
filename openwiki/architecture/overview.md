---
type: architecture
title: Architecture overview
description: How ethos is built — one Go binary reached through a CLI, a stdio MCP server, Claude Code plugin hooks and git hooks — and how a request flows from each entry point into the internal packages.
tags: [architecture, cli, mcp, hooks, plugin, packages]
verified:
  - by: openwiki/0.9.0
    at: 2026-12-21T08:05:46.625Z
sources:
  - id: openwiki-source-1720fb05f7f3c815eb49fbb8
    resource: repo://cmd/ethos/ensure.go
  - id: openwiki-source-f5f9e0f70b695c3010a39564
    resource: repo://cmd/ethos/hook.go
  - id: openwiki-source-d29ef39421c19d71e186780f
    resource: repo://cmd/ethos/logging_mcp.go
  - id: openwiki-source-de4c0a61c530bed2b1cac49f
    resource: repo://cmd/ethos/logging.go
  - id: openwiki-source-ad218db1ae0e9357829c0aa1
    resource: repo://cmd/ethos/main.go
  - id: openwiki-source-f47a285494a2732f0960f8d8
    resource: repo://cmd/ethos/serve.go
  - id: openwiki-source-0844976ba77b323b69126cd3
    resource: repo://internal/diagnostic/hook.go
  - id: openwiki-source-8f402c5130c2a5703fe786c5
    resource: repo://internal/diagnostic/undertest.go
  - id: openwiki-source-c952640c2f068db4e2584437
    resource: repo://internal/diagnostic/usage.go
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
generated: { by: "openwiki/0.9.0", at: "2026-12-21T08:05:46.625Z" }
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
   (through `finishProcess`, so the invocation is still logged) without
   running the handler. Never short-circuited: help and `--probe` flags,
   `stdin-watchdog`, and `feature-use` (a usage counter that must also run
   where ethos is off, for example when `/ethos:enable` is typed). When the
   kill file is present, `subagent-stop` is likewise not short-circuited. If
   the checkout cannot be resolved or its enablement cannot be read, the
   handler runs normally.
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

`Handler.RegisterTools` registers enablement, identity, ext, session, doctor
and the attribute tools unconditionally, and role, team, mission, ADR and
vendor tools only when their stores are configured. The plugin manifest
(`plugin/.claude-plugin/plugin.json`) declares the server as
`{"command": "ethos", "args": ["serve"]}`, so it runs whichever `ethos` is on
`PATH`. Installing a new binary does not restart a running server.

### Claude Code hooks

`plugin/hooks/hooks.json` wires SessionStart, SubagentStart, SubagentStop
(30-minute timeout), SessionEnd, PreCompact, PreToolUse and PostToolUse to
shell shims. Each shim exits 0 immediately when `~/.punt-hooks-kill` exists,
when `~/.punt-labs/ethos` is absent, or when `ethos` is not on `PATH`. It then
reads the whole payload from stdin in bash with a 10-second deadline (Go cannot
read Claude Code's inherited stdin reliably on Linux, DES-029), pipes it to
`ethos hook <event>`, sends stderr to `~/.punt-labs/ethos/hook-errors.log`, and
ignores the exit status. A hook failure therefore never blocks Claude Code.

## Diagnostics and usage measurement

`startLogging()` (`cmd/ethos/logging.go`) classifies each process as a `cli`,
`hook`, `ui` or `mcp` role, opens a private diagnostic log for it through
`internal/diagnostic`, and installs `finishProcess`. `finishProcess` runs once:
for CLI and hook processes it logs an "Invocation finished" line (command,
outcome, exit code, duration, plus hook details such as tool, feature and
session), then records a usage event and flushes. `hook stdin-watchdog` and the
live-approval commands get a discarding logger and no usage capture. MCP tool
calls are logged by `toolLoggingHooks` in `cmd/ethos/logging_mcp.go`.

Usage capture is local only (`diagnostic.Usage` never configures a network
exporter) and records metadata, never inputs or results. It compiles five
closed schemas:

| Event | Recorded by | Content |
|---|---|---|
| `ethos.cli.invoke`, `ethos.hook.invoke`, `ethos.ui.invoke` | `finishProcess` | command path (or hook event), outcome, exit code, duration |
| `ethos.mcp.call` | `toolLoggingHooks` after each tool call | tool name, optional action, outcome, duration |
| `ethos.feature.use` | `finishProcess`, only for `hook feature-use` | `skill` or `command` kind and name |

- **MCP tool counting.** The MCP server cannot build its capture in
  `startLogging()`, because its enums come from registered tools. After tool
  registration, `startUsageForServer` (called from `serve.go`) lists the
  registered tools and reads the `action` / `method` enum from each tool's input
  schema, so a tool or action added later is counted with no hand-kept list.
  A call to an unregistered tool is recorded as `unknown`; an action value
  outside the schema enum is dropped.
- **Feature use.** The `feature-use` hook (`plugin/hooks/feature-use.sh`,
  wired in `hooks.json`) fires on UserPromptExpansion of a slash command and on
  PreToolUse of the `Skill` tool. `diagnostic.featureUsed` maps the payload to
  `skill:<slug>` or `command:<name>` only for names in the shipped skill and
  command lists (`FeatureNames`), with the `-dev` suffix dropped in the
  `ethos-dev` namespace. Only `feature-use` counts a feature, so a Skill call
  seen by both it and `pre-tool-use` is counted once. It writes no output, is
  exempt from `dormantHook`, and is exempt from the storage repair gate
  (`exemptFromEnsure` in `cmd/ethos/ensure.go`) so it never repairs storage
  where ethos is off.
- **Closed enums.** Values outside the enums compiled from the command tree,
  registered tools and feature names are dropped by the capture.

### Test isolation

Tests must not add log lines or usage rows to a developer's real home.
`internal/diagnostic/undertest.go` sets `ETHOS_UNDER_TEST=1` in any Go test
binary that links the package (make test targets and the storage acceptance
runner export it for child processes). While a process is under test,
`homeWritable()` allows diagnostics and `NewUsage` returns a nil `*Usage`
(whose methods are no-ops) unless `$HOME` lies inside the temp directory, so a
test that runs ethos should give it a temporary home: an older `ethos` on
`PATH` ignores the marker. The same init also adds the temp dir to
`GIT_CEILING_DIRECTORIES`, so a test's temp dir is never treated as part of an
enclosing checkout even when `TMPDIR` is inside one. Only the exact value `1`
marks a non-test process as under test.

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
- [Doctor, UI and diagnostics](../operations/doctor-ui-and-diagnostics.md)
