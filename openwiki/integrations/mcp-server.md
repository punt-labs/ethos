---
type: subsystem
title: MCP server and tools
description: How `ethos serve` runs an MCP server over stdio, which tools it registers (including the `pipeline` tool), how each call re-locates the repository store, runs the storage repair and enablement checks, and applies the store guard, how the caller is declared, and how results are formatted and logged.
tags: [mcp, serve, tools, store-guard, format-output]
verified:
  - by: openwiki/0.9.0
    at: 2026-12-28T08:05:38.863Z
sources:
  - id: openwiki-source-d29ef39421c19d71e186780f
    resource: repo://cmd/ethos/logging_mcp.go
  - id: openwiki-source-883832273bc60685333fdfdb
    resource: repo://cmd/ethos/serve_instructions.go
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
generated: { by: "openwiki/0.9.0", at: "2026-12-28T08:05:38.863Z" }
---

# MCP server and tools

`ethos serve` (`cmd/ethos/serve.go`) runs an MCP server named `ethos` over
stdio, built on `mark3labs/mcp-go`. The Claude Code plugin starts it as the
`self` server, so its tools appear as `mcp__plugin_ethos_self__<tool>`. The
tools call the same internal packages as the CLI; neither one calls the other.

At startup `runServeImpl` locates the store, builds a handler, creates the
server with tool capabilities, the logging hooks and instructions
(`serve_instructions.go`), registers the tools, and calls `server.ServeStdio`.
A store location error does not stop the server: it prints a note to stderr
and the guarded tools refuse as described below.

## Tools

`Handler.RegisterTools` (`internal/mcp/tools.go`) registers up to 15 tools.
Most take a `method` argument that selects the operation; `enablement` takes
`action`.

| Tool | Methods | Registered |
|---|---|---|
| `enablement` | `action` enable or disable this checkout (`scope` project or local, `opt_out`, `clear_opt_out`) | always |
| `status` | show the effective state | always |
| `identity` | whoami, list, get, create | always |
| `ext` | get, list, set, del | always |
| `session` | roster, join, leave, iam | always |
| `doctor` | installation health | always |
| `talent` | create, list, show, delete, add, remove | always |
| `personality`, `writing_style` | create, list, show, delete, set | always |
| `role` | list, show, create, delete | when a role store is configured |
| `team` | list, show, for_repo, create, delete, add_member, remove_member, add_collab | when a team store is configured |
| `mission` | create, dispatch, show, list, close, abandon, reflect, reflections, advance, result, results, log, correct | when a mission store is configured |
| `pipeline` | list, show, instantiate | when a mission store is configured |
| `adr` | list, show, create | when an ADR store is configured |
| `vendor` | plan or apply a vendored closure | when a vendor runner is configured |

The earlier `enable` and `disable` alias tools are gone; `enablement` with an
`action` replaces them. `serve` always supplies every store and the vendor
runner, so in practice all 15 tools are present.

`mission dispatch` is `create` without the YAML: the caller passes worker,
evaluator, `write_set` and criteria and the contract is built. The `pipeline`
tool is separate from `mission` because Claude Code lists deferred tools by
name only. It lists templates, shows one pipeline's stages, and instantiates one
linked mission per stage. `instantiate` checks every stage first (ids, vars,
worker and evaluator, contract validation, `write_set` overlap, redaction,
ID allocation) and creates nothing if any stage fails; `dry_run` runs the same
checks without creating. Its pipeline and archetype stores are built from the
mission store's repository root, the active bundle, built-in and global layers,
as the CLI does. See
[write-set and verifier enforcement](../missions/write-set-and-verifier-enforcement.md).

The `identity` tool's field arguments are generated from the schema registry,
so the MCP schema and the YAML schema use one definition.

The server instructions (`cmd/ethos/serve_instructions.go`) are the only place
a client that defers tool schemas learns why to use the tools. They steer work
to `pipeline` and `mission dispatch`, and they are fixed at initialize: the
text depends on the checkout's enablement at server start, a committed
opt-out, a personal disable, an unusable store, or an unreadable state, and
tells the agent to call `status` for current state. A test requires the tool
list in the instructions to equal the registered tools.

## Store location on every call

A long-running server must follow the working directory's repository as it
changes. `buildServeHandler` builds every store from one `StoreLocation`
(store root, `.punt-labs/ethos`, checkout, configuration snapshot, and any
location error). `RelocateStore` makes each tool call locate the store again
and rebuild the handler when any part of the answer differs, including a
change of recording mode. Repairing `.git`, entering a repository, or a store
created by `enable` or `setup` takes effect without restarting the server.
Handlers built later keep options such as the OpenCode session-metadata
opt-in. The mission store handed to MCP is the one the CLI's `mission create`
uses, so MCP creation passes the same role-overlap gate.

Each tool call then runs in this order (`addLocatedTool` in
`internal/mcp/store_guard.go`):

1. Locate the store once and choose the matching handler.
2. For tools other than `enablement`, `status` and `doctor` (`runsWhileOff`),
   when the call is in a checkout: refuse when the checkout's repair mode is
   off, run the automatic storage repair (`ensureForServe`), and refuse unless
   ethos is enabled in the checkout. `session` is exempt from the store guard
   but still refuses while ethos is off. Outside a checkout both checks are
   skipped.
3. Run the tool, through the store guard unless it is unguarded.
4. Append the one-line storage-upgrade notice to the result when the repair
   changed something.

## Store guard

When the repository store cannot be used (`WithStoreError`), the guard in
`internal/mcp/store_guard.go` applies:

- `session`, `doctor`, `enablement` and `status` are unguarded; the session
  roster is global.
- `identity` and `adr` refuse every method (`strictTools`), because their
  answers are correct only from the repository store.
- Other tools run only methods listed in `storeReads` (for example `mission`
  show, list, reflections, results, log; `pipeline` list, show), each with a
  second text block noting that the answer comes from the global store only.
  Every other method refuses, including a method added later without
  classification, and `vendor` always refuses. A test requires every method
  to be classified in exactly one of `storeReads` or `storeWrites`.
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

`toolLoggingHooks` (`cmd/ethos/logging_mcp.go`) logs one "Tool call finished"
line per tool call with the tool name, the `method` or `action` when its value
is in the tool schema's enum, the outcome (`completed` or `failed`), the
duration in milliseconds, and an error type on failure. Other argument values
are not logged. The same hook feeds usage capture, which `startUsageForServer`
builds from the tools and enum actions actually registered, so a new tool or
method is counted without editing a list.

## Related pages

- [Architecture overview](../architecture/overview.md)
- [Enable, seed and host files](enable-seed-and-host-files.md)
- [Write-set and verifier enforcement](../missions/write-set-and-verifier-enforcement.md)
- [Doctor, UI and diagnostics](../operations/doctor-ui-and-diagnostics.md)
- [Mission contracts and lifecycle](../missions/contracts-and-lifecycle.md)
