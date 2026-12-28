---
type: subsystem
title: MCP server and tools
description: How `ethos serve` runs an MCP server over stdio, which tools it registers, how each call re-locates the repository store, runs the storage repair and enablement checks, and applies the store guard, how the caller is declared, and how results are formatted and logged.
tags: [mcp, serve, tools, store-guard, format-output]
verified:
  - by: openwiki/0.9.0
    at: 2026-12-28T21:55:43.843Z
sources:
  - id: openwiki-source-d29ef39421c19d71e186780f
    resource: repo://cmd/ethos/logging_mcp.go
  - id: openwiki-source-f47a285494a2732f0960f8d8
    resource: repo://cmd/ethos/serve.go
  - id: openwiki-source-cf8d095cd0ae4d275b27a50d
    resource: repo://internal/hook/format_output.go
  - id: openwiki-source-f9b87c000cf5952305cabdb6
    resource: repo://internal/mcp/attribute_tools.go
  - id: openwiki-source-73758bcbc385fc587a62a9be
    resource: repo://internal/mcp/caller.go
  - id: openwiki-source-8eee8043a10df1edb093a337
    resource: repo://internal/mcp/enablement_tools.go
  - id: openwiki-source-9e9e030bc5353019646986c5
    resource: repo://internal/mcp/pipeline_tools.go
  - id: openwiki-source-44648b4bdfb46f41414b914b
    resource: repo://internal/mcp/store_guard.go
  - id: openwiki-source-a874da3f164c6c2a74d8a23a
    resource: repo://internal/mcp/tools.go
  - id: openwiki-source-397e0f2a43dbd2bbd39358d0
    resource: repo://plugin/hooks/hooks.json
generated: { by: "claude-code", at: "2026-12-28T21:55:43.843Z" }
---

# MCP server and tools

`ethos serve` (`cmd/ethos/serve.go`) runs an MCP server named `ethos` over
stdio, built on `mark3labs/mcp-go`. The Claude Code plugin starts it as the
`self` server, so its tools appear as `mcp__plugin_ethos_self__<tool>`. The
tools call the same internal packages as the CLI; neither one calls the other.

## Server instructions

MCP clients such as Claude Code defer tools to their names, so the server
instructions sent at initialize are where an agent learns why to use them.
`serveInstructionsFor` (`cmd/ethos/serve_instructions.go`) picks one text
from the checkout's state when the server starts:

| State | What the text says |
|---|---|
| On, or outside any checkout | Start delegated work from the `pipeline` tool, use `mission` for one mission, and check open missions' write sets before editing shared files; then what each other tool is for |
| No marker | Off; only `enablement`, `status` and `doctor` run; enable to turn it on |
| Personal disable | Off by `.punt-labs/local/ethos/disabled`; enable to turn it back on |
| Committed opt-out | Off; only a person lifts it, so the agent must not enable |
| Store unusable | Writes refuse and reads may refuse or carry a note; call `doctor` |
| Enablement unreadable | Tools refuse repository work; call `doctor` |

The on text is sent exactly when the tool guard would let a guarded tool
run. Every text ends by saying it reflects the state at server start and
pointing at `status`. A test requires the on text to name each registered
tool. When an `enablement` call changes the effective state, its result adds
a notice that the start-up instructions no longer describe the checkout.

## Tools

`Handler.RegisterTools` (`internal/mcp/tools.go`) registers 15 tools. Most
take a `method` argument that selects the operation.

| Tool | Methods | Registered |
|---|---|---|
| `enablement` | `action` enable or disable, with `scope` local (default) or project | always |
| `status` | the checkout's effective state | always |
| `identity` | whoami, list, get, create | always |
| `ext` | get, list, set, del | always |
| `session` | roster, join, leave, iam | always |
| `doctor` | installation health | always |
| `talent` | create, list, show, delete, add, remove | always |
| `personality`, `writing_style` | create, list, show, delete, set | always |
| `role` | list, show, create, delete | when a role store is configured |
| `team` | list, show, for_repo, create, delete, add_member, remove_member, add_collab | when a team store is configured |
| `mission` | create, dispatch, show, list, close, abandon, reflect, reflections, advance, result, results, log, correct | when a mission store is configured |
| `pipeline` | list, show, start | with the `mission` tool; it shares the mission store |
| `adr` | list, show, create | when an ADR store is configured |
| `vendor` | plan or apply a vendored closure | when a vendor runner is configured |

The `identity` tool's field arguments are generated from the schema registry,
so the MCP schema and the YAML schema use one definition.

## Store location on every call

A long-running server must follow the working directory's repository as it
changes. `buildServeHandler` builds every store from one `StoreLocation`
(store root, `.punt-labs/ethos`, checkout, configuration snapshot, and any
location error). `RelocateStore` makes each tool call locate the store again
and rebuild the handler when any part of the answer differs, including a
change of recording mode. Repairing `.git`, entering a repository, or a store
created by `enable` or `setup` takes effect without restarting the server.

Each tool call then runs in this order:

1. Locate the store and choose the matching handler.
2. For tools other than `enablement`, `status` and `doctor`
   (`runsWhileOff`): refuse when the checkout's repair mode is off, run the
   automatic storage repair, and refuse unless ethos is enabled in the
   checkout. The refusal text is the enablement state.
3. Run the tool, through the store guard unless it is unguarded.
4. Append the one-line storage-upgrade notice to the result when the repair
   changed something.

## Store guard

When the repository store cannot be used (`WithStoreError`), the guard in
`internal/mcp/store_guard.go` applies:

- `session`, `doctor`, `enablement` and `status` are unguarded; the session
  roster is global. `session` still refuses while the checkout is off.
- `identity` and `adr` refuse every method, because their answers are correct
  only from the repository store.
- Other tools run only methods listed as reads (for example `mission` show,
  list, reflections, results, log, and `pipeline` list, show), each with a note that the answer comes
  from the global store only. Every other method refuses, including a method
  added later without classification. A test requires every method to be
  classified as exactly one of read or write.
- A bundle or policy that cannot be honoured makes every guarded read and
  write refuse.

## Caller declaration

Claude Code's MCP server receives no session or agent identity. Tools that
depend on the caller accept a reserved argument that ethos's own PreToolUse
hook fills in, overwriting anything the model supplied (DES-074). A request's
caller names a session roster and an `agent_id` in it. `session iam` with a
declared caller refuses when the store is unusable, rather than checking the
persona against the global store, and requires the `session_id` to match the
declared caller.

## Output formatting and logging

Every tool needs a formatter in `internal/hook/format_output.go` before it
ships (DES-020). The PostToolUse hook `format-output` runs for tools matching
`mcp__plugin_ethos(-dev)?_self__.*`. It replaces the tool output shown to the
user with a compact summary (`updatedMCPToolOutput`) and passes the full data
to the model as `additionalContext`. A result with an `error` field is shown
as that error.

`toolLoggingHooks` (`cmd/ethos/logging_mcp.go`) logs one line per tool call
with the tool name, the `method` or `action` when it is one of the declared
values, the outcome (`completed` or `failed`), the duration in milliseconds,
and an error type on failure. Argument values other than the method are not
logged. The same hook feeds local usage counts; `startUsageForServer` builds
the countable tool and action names from the tools the server registered, so
a tool added later is counted without a list to update.

## Related pages

- [Architecture overview](../architecture/overview.md)
- [Mission contracts and lifecycle](../missions/contracts-and-lifecycle.md)
