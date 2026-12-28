---
type: operations
title: Doctor, ADRs and diagnostics
description: The `ethos doctor` health checks shared by the CLI and the MCP doctor tool and how they degrade when the repository cannot be located, typed architecture decision records, and the private diagnostic logging every ethos process writes.
tags: [doctor, adr, diagnostics, logging, operations]
verified:
  - by: openwiki/0.9.0
    at: 2026-12-28T21:55:43.843Z
sources:
  - id: openwiki-source-de4c0a61c530bed2b1cac49f
    resource: repo://cmd/ethos/logging.go
  - id: openwiki-source-a370e2477717e778d54af226
    resource: repo://internal/adr/adr.go
  - id: openwiki-source-8b4a856e2325c7594422f1b5
    resource: repo://internal/adr/repository.go
  - id: openwiki-source-0844976ba77b323b69126cd3
    resource: repo://internal/diagnostic/hook.go
  - id: openwiki-source-8f402c5130c2a5703fe786c5
    resource: repo://internal/diagnostic/undertest.go
  - id: openwiki-source-c952640c2f068db4e2584437
    resource: repo://internal/diagnostic/usage.go
  - id: openwiki-source-83ac61aeb83341eb69f95b69
    resource: repo://internal/doctor/archetype_check.go
  - id: openwiki-source-0046c2566046ebeb37401edb
    resource: repo://internal/doctor/doctor.go
generated: { by: "claude-code", at: "2026-12-28T21:55:43.843Z" }
---

# Doctor, ADRs and diagnostics

## `ethos doctor`

`internal/doctor` holds the health checks. The CLI command and the MCP
`doctor` tool both call `doctor.RunAllFor` with the located repository, so the
two report the same rows. The MCP server uses `RunAllForCaller` to supply the
"Human identity" row from the declared caller instead of resolving it from the
environment, process tree, git or OS user.

Each row has a name, a status and a detail; `--verbose` adds extra lines.
Status is `PASS`, `WARN` or `FAIL`. `WARN` is advisory (for example a
repository that is not enabled, or a fresh install with no identity yet).
Only a `FAIL` makes the command exit non-zero. Any other status string counts
as failed, so a typo cannot pass silently.

The rows, in order:

- Effective enablement of the checkout.
- Repository store, a `FAIL` row only when the store could not be located.
- Identity directory, human identity and default agent.
- Check-set reference, when configured.
- Duplicate identity fields.
- Orphaned agent files and agent file currency (generated
  `.claude/agents/` files that differ from what ethos would generate now).
- Team members that do not resolve.
- For each ethos git hook: presence (only when ethos is enabled) and content
  currency (always).
- Whether the binary the hook shims resolve knows the hook subcommands
  (DES-083).
- Repository-only completeness (DES-057), repository extension files that
  are tracked by git, and extension keys whose names look like credentials.
- Mission files edited by hand (DES-072), which mission readers would treat
  as machine-written.
- Whether every built-in mission type that sets `require_delegated_worker`
  still does so as the repository resolves it. The monitored set is read from
  the types embedded in the binary, so only a repository or bundle file can
  change one; the row names the layer and file. A type file that cannot be
  loaded is a `FAIL`, not a skip.
- Files ethos owns that have no storage class, and files placed in the wrong
  location, for the checkout and, in a linked worktree, the shared store
  (DES-079).
- Storage (DES-084): `PASS` when the global and repository upgrade stamps
  are current and nothing is left to repair, `WARN` naming the action
  otherwise.

When the repository store cannot be used, checks that read it are gated: a
`PASS` becomes `WARN "not checked"`, because only the global layer was seen,
and a `FAIL` keeps its status with a note. Checks that read the checkout are
gated the same way when the checkout cannot be located. A bundle or policy
that cannot be honoured adds a failing "Repository configuration" row at the
top and gates every store check.

`ethos doctor` also completes a large storage conversion in one run; see
[Automatic storage repair](../storage/autorepair.md).

## Architecture decision records

`internal/adr` stores typed ADRs with an ID of the form `DES-NNN`, a title,
a status (`proposed`, `settled` or `superseded`), timestamps, author,
context, decision, alternatives, and optional mission and bead links. In a
repository, `adr.NewRepositoryStore` writes to `.punt-labs/ethos/adrs/<id>.yaml`
under the store's lock and reads the global `~/.punt-labs/ethos/adrs/` as a
read-only fallback. Repository ADRs are validated so that fields kept through
redaction are well-formed; error messages name the field but not its value.
The CLI is `ethos adr create|list|show|settle`; the MCP `adr` tool offers
`list`, `show` and `create` and refuses entirely when the repository store is
unusable.

## Private diagnostic logging

Every ethos process except the stdin watchdog and live-approval commands opens
a private structured log at start-up (`cmd/ethos/logging.go`), using the
`punt-observe-go` logging library with a role of `cli`, `mcp` or `hook`.
If the log cannot be opened, ethos prints
`ethos: private diagnostics unavailable` and continues with a discarding
logger.

What is logged is restricted to metadata:

- CLI and hook invocations: the command path, outcome, exit code, duration
  and the innermost error's Go type, never the error message
  (`diagnostic.ErrorType`).
- Hook invocations add allowlisted identifiers (session, agent, project name),
  never tool inputs, outputs or absolute checkout paths.
- MCP servers log start and stop, and one line per tool call (see
  [MCP server and tools](../integrations/mcp-server.md)).
- Usage counts accept only command and tool names from the compiled command
  tree and tool schemas. Usage capture is local only and configures no
  network exporter.
- The `feature-use` hook adds one count per ethos skill or slash command
  used, by name from a closed list (see
  [Claude Code hooks](../hooks/claude-code-hooks.md)).

A process that belongs to a test run writes no log or usage record under the
developer's real home. `internal/diagnostic/undertest.go` treats a Go test
binary, or a process with `ETHOS_UNDER_TEST=1`, as under test, and allows
writes only when `HOME` is inside the temporary directory. A test binary
also adds the temporary directory to `GIT_CEILING_DIRECTORIES`, so a test
that runs ethos in a temporary directory cannot reach an enclosing checkout.

## Related pages

- [MCP server and tools](../integrations/mcp-server.md)
- [Claude Code hooks](../hooks/claude-code-hooks.md)
- [Automatic storage repair](../storage/autorepair.md)
