---
type: operations
title: Doctor, traceability UI and diagnostics
description: The `ethos doctor` health checks shared by the CLI and the MCP doctor tool and how they degrade when the repository cannot be located, the read-only localhost traceability UI, typed architecture decision records, and the private diagnostic logging every ethos process writes.
tags: [doctor, ui, adr, diagnostics, logging, operations]
verified:
  - by: openwiki/0.9.0
    at: 2026-12-21T08:05:46.625Z
sources:
  - id: openwiki-source-f5f9e0f70b695c3010a39564
    resource: repo://cmd/ethos/hook.go
  - id: openwiki-source-d29ef39421c19d71e186780f
    resource: repo://cmd/ethos/logging_mcp.go
  - id: openwiki-source-de4c0a61c530bed2b1cac49f
    resource: repo://cmd/ethos/logging.go
  - id: openwiki-source-343cc2df22ac721d66565cca
    resource: repo://cmd/ethos/ui.go
  - id: openwiki-source-a370e2477717e778d54af226
    resource: repo://internal/adr/adr.go
  - id: openwiki-source-8b4a856e2325c7594422f1b5
    resource: repo://internal/adr/repository.go
  - id: openwiki-source-2b7fb7371dfd6c17d027d9fd
    resource: repo://internal/diagnostic/backend_windows.go
  - id: openwiki-source-850cb6b0e27f0cd2b64f727c
    resource: repo://internal/diagnostic/diagnostic.go
  - id: openwiki-source-0844976ba77b323b69126cd3
    resource: repo://internal/diagnostic/hook.go
  - id: openwiki-source-78974bde6854cc652d8d6e81
    resource: repo://internal/diagnostic/open_unix.go
  - id: openwiki-source-8f402c5130c2a5703fe786c5
    resource: repo://internal/diagnostic/undertest.go
  - id: openwiki-source-c952640c2f068db4e2584437
    resource: repo://internal/diagnostic/usage.go
  - id: openwiki-source-0046c2566046ebeb37401edb
    resource: repo://internal/doctor/doctor.go
  - id: openwiki-source-1e9b5bcd9c7f578fff76bd57
    resource: repo://internal/doctor/storage.go
  - id: openwiki-source-e1c824015d0a0e0e84f8a2cf
    resource: repo://internal/hook/feature_use.go
  - id: openwiki-source-eb1de40d1b983b2c6878ef18
    resource: repo://internal/ui/browse.go
  - id: openwiki-source-f4584b15e803db7e19d9a7da
    resource: repo://internal/ui/server.go
  - id: openwiki-source-012f2c78e3b1446dfc35803f
    resource: repo://Makefile
  - id: openwiki-source-397e0f2a43dbd2bbd39358d0
    resource: repo://plugin/hooks/hooks.json
generated: { by: "openwiki/0.9.0", at: "2026-12-21T08:05:46.625Z" }
---

# Doctor, traceability UI and diagnostics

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
- Whether the deployed `implement` and `test` archetypes still require a
  delegated worker.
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

## `ethos ui`

`ethos ui` starts a read-only HTTP server on `127.0.0.1` (a random free port
unless `--port` is given), prints the URL, opens a browser with `open` on
macOS or `xdg-open` on Linux, and stops on Ctrl-C. It must run inside a
repository and refuses when the store root cannot be resolved, rather than
showing a dashboard from the wrong tree.

`ui.Server` (`internal/ui`) uses two roots. The store root backs mission and
delegation pages; in a linked worktree that is the main work tree. The
checkout root backs the file browser, git blame and audit lookups. Routes:

| Route | Content |
|---|---|
| `/` | mission dashboard |
| `/missions/<id>` | one mission: contract, results, reflections, log |
| `/delegations/<id>` | one delegation record and its tool-call trail |
| `/browse/<path>` | repository file with `git blame`, each line tagged with the mission and delegation from its commit trailers; without blame the file is shown with a notice |

Pages are rendered from embedded `html/template` files. Mission reads combine
local and published history as described in
[Storage layout](../storage/storage-layout.md).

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
`punt-observe-go` logging library with a role of `cli`, `mcp`, `hook` or `ui`.
If the log cannot be opened, ethos prints
`ethos: private diagnostics unavailable` and continues with a discarding
logger. Windows always takes this path: `diagnostic.Open` there returns a
discard logger and an error, and usage capture is a no-op.

What is logged is restricted to metadata:

- CLI and hook invocations log one "Invocation finished" line: the command
  path, outcome, exit code, duration and the innermost error's Go type, never
  the error message (`diagnostic.ErrorType`). UI processes write usage
  records but not this line.
- Hook invocations add allowlisted identifiers (session, agent, tool name,
  project name), never tool inputs, outputs or absolute checkout paths.
  Project and checkout are recorded as base names passed through redaction;
  identifiers that fail the session-ID, tool-name or agent-handle checks are
  dropped. Each git-hook check also logs a "Check finished" line with its
  stage, check name, outcome and duration, not its arguments or output.
- MCP servers log start and stop, and one line per tool call with tool,
  action, outcome and duration (see
  [MCP server and tools](../integrations/mcp-server.md)).

### Usage records

Alongside the log, each process captures local usage records through
`punt-observe-go`'s telemetry client (`diagnostic.Usage`). Capture is local
only and configures no network exporter. Every record validates against a
closed schema built from what the binary actually ships, and a value outside
the enum is dropped:

- `ethos.cli.invoke`, `ethos.hook.invoke` and `ethos.ui.invoke`: command (or,
  for hooks, event) from the compiled command tree, outcome, exit code and
  duration.
- `ethos.mcp.call`: one record for every tool call, with the tool name, an
  action drawn from the tool's `action` or `method` enum, outcome and
  duration; an unregistered tool is recorded as `unknown`. The MCP server
  builds its capture in `startUsageForServer` after its tools are registered,
  so a newly added tool or action is counted without a hand-kept list.
- `ethos.feature.use`: which ethos skill (`skill:<slug>`) or typed slash
  command (`command:<name>`) was used. Names come from
  `pluginskill.Slugs` and `plugincommand.Names`.

Feature use is measured by the `ethos hook feature-use` command, wired in
`plugin/hooks/hooks.json` to `UserPromptExpansion` (a person typed
`/ethos:<name>`) and to `PreToolUse` of the `Skill` tool (the model invoked
one). It reads the payload only to extract the name, never arguments or prompt
text, writes nothing and never fails the hook. Only `feature-use` counts a
feature: the general `pre-tool-use` hook sees the same Skill call, and
counting it there would count one use twice. In the `ethos-dev` plugin
namespace a `-dev` suffix is dropped so a use counts under the canonical
command name. The command is exempt from the dormant-hook check, so it
counts uses even where ethos is not enabled.

### Test runs

A process counts as a test run when it is a Go test binary or when
`ETHOS_UNDER_TEST` is exactly `"1"`; `ETHOS_UNDER_TEST=0` or any other value
does not silence a real session. A Go test binary that links
`internal/diagnostic` sets the variable on itself, and the Makefile exports it
for the test targets, so child processes inherit it. In a test run, logs and
usage records are written only when `HOME` is inside the system temp
directory (symlinks resolved, so macOS `/var` matches `/private/var`);
otherwise `Open` returns a discard logger and `NewUsage` returns nil, so tests
never add to a developer's real logs or usage records. The marker is a
backstop: tests should still give every ethos process a temporary `HOME`,
because an older `ethos` binary found on `PATH` ignores the marker. A test
binary also adds its temp directory to `GIT_CEILING_DIRECTORIES` so git and
ethos's repository walk never escape into an enclosing checkout. See
[Quality gates](../testing/quality-gates.md).

## Related pages

- [MCP server and tools](../integrations/mcp-server.md)
- [Claude Code hooks](../hooks/claude-code-hooks.md)
- [Quality gates](../testing/quality-gates.md)
- [Automatic storage repair](../storage/autorepair.md)
