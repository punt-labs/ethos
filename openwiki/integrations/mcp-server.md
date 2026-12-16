---
type: subsystem
title: MCP server and tools
description: How `ethos serve` runs an MCP server over stdio, which tools it registers, how each call re-locates the repository store, runs the storage repair and enablement checks, and applies the store guard, how the caller is declared, and how results are formatted and logged.
tags: [mcp, serve, tools, store-guard, format-output]
verified:
  - by: openwiki/0.9.0
    at: 2026-12-16T13:32:04.349Z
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
  - id: openwiki-source-44648b4bdfb46f41414b914b
    resource: repo://internal/mcp/store_guard.go
  - id: openwiki-source-a874da3f164c6c2a74d8a23a
    resource: repo://internal/mcp/tools.go
  - id: openwiki-source-397e0f2a43dbd2bbd39358d0
    resource: repo://plugin/hooks/hooks.json
generated: { by: "claude-code", at: "2026-12-16T13:32:04.349Z" }
---

# MCP server and tools

`ethos serve` (`cmd/ethos/serve.go`) runs an MCP server named `ethos` over
stdio, built on `mark3labs/mcp-go`. The Claude Code plugin starts it as the
`self` server, so its tools appear as `mcp__plugin_ethos_self__<tool>`. The
tools call the same internal packages as the CLI; neither one calls the other.

## Tools

`Handler.RegisterTools` (`internal/mcp/tools.go`) registers 16 tools. Most
take a `method` argument that selects the operation.

| Tool | Methods | Registered |
|---|---|---|
| `enablement`, `status` | enable or disable this checkout; show the effective state | always |
| `enable`, `disable` | deprecated aliases of `enablement` | always |
| `identity` | whoami, list, get, create | always |
| `ext` | get, list, set, del | always |
| `session` | roster, join, leave, iam | always |
| `doctor` | installation health | always |
| `talent` | create, list, show, delete, add, remove | always |
| `personality`, `writing_style` | create, list, show, delete, set | always |
| `role` | list, show, create, delete | when a role store is configured |
| `team` | list, show, for_repo, create, delete, add_member, remove_member, add_collab | when a team store is configured |
| `mission` | create, show, list, close, abandon, reflect, reflections, advance, result, results, log, correct | when a mission store is configured |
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
2. For tools other than `enablement`, `enable`, `disable`, `status` and
   `doctor`: refuse when the checkout's repair mode is off, run the automatic
   storage repair, and refuse unless ethos is enabled in the checkout.
3. Run the tool, through the store guard unless it is unguarded.
4. Append the one-line storage-upgrade notice to the result when the repair
   changed something.

## Store guard

When the repository store cannot be used (`WithStoreError`), the guard in
`internal/mcp/store_guard.go` applies:

- `session`, `doctor` and the enablement tools are unguarded; the session
  roster is global.
- `identity` and `adr` refuse every method, because their answers are correct
  only from the repository store.
- Other tools run only methods listed as reads (for example `mission` show,
  list, reflections, results, log), each with a note that the answer comes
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
logged.

## Related pages

- [Architecture overview](../architecture/overview.md)
- [Mission contracts and lifecycle](../missions/contracts-and-lifecycle.md)
