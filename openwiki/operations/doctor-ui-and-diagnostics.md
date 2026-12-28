---
type: operations
title: Doctor, traceability UI and diagnostics
description: The `ethos doctor` health checks shared by the CLI and the MCP doctor tool and how they degrade when the repository cannot be located, the read-only localhost traceability UI, typed architecture decision records, and the private diagnostic logging every ethos process writes.
tags: [doctor, ui, adr, diagnostics, logging, operations]
verified:
  - by: openwiki/0.9.0
    at: 2026-12-28T08:05:38.863Z
sources:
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
  - id: openwiki-source-83ac61aeb83341eb69f95b69
    resource: repo://internal/doctor/archetype_check.go
  - id: openwiki-source-0046c2566046ebeb37401edb
    resource: repo://internal/doctor/doctor.go
  - id: openwiki-source-1e9b5bcd9c7f578fff76bd57
    resource: repo://internal/doctor/storage.go
  - id: openwiki-source-eb1de40d1b983b2c6878ef18
    resource: repo://internal/ui/browse.go
  - id: openwiki-source-8c0fd0c7ec2e3c6d52a67a30
    resource: repo://internal/ui/handlers.go
  - id: openwiki-source-f4584b15e803db7e19d9a7da
    resource: repo://internal/ui/server.go
generated: { by: "openwiki/0.9.0", at: "2026-12-28T08:05:38.863Z" }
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

The rows, in order (`runAll` in `internal/doctor/doctor.go`):

- Effective enablement of the checkout, present only when a checkout was
  located.
- Repository store, a `FAIL` row only when the store could not be located
  for a reason other than being outside a repository.
- Identity directory, human identity and default agent.
- Check-set reference, a row that appears only as a `FAIL` when the
  configured reference is invalid.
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
- "Code archetype delegated-worker guard": whether the archetypes that
  require a delegated worker still do (see below).
- Files ethos owns that have no storage class, and files placed in the wrong
  location, for the checkout and, in a linked worktree, the shared store
  (DES-079).
- Storage (DES-084): `PASS` when the global and repository upgrade stamps
  are current and nothing is left to repair, `WARN` naming the action
  otherwise.

### Delegated-worker archetype guard

The monitored set is not a hand-kept list. `codeArchetypeNames`
(`internal/doctor/archetype_check.go`) reads the same embedded seed archetypes
that `ethos seed` deploys and keeps every one whose
`require_delegated_worker` is true, so a newly seeded archetype with the flag
is monitored automatically. `CheckDelegatedWorkerArchetypes` then loads each
monitored archetype through the layered archetype store (repository, active
bundle, built-in) and reports `FAIL` when the effective copy lacks the flag
(a repository or bundle copy that predates the field) or cannot be loaded at
all, naming the layer and file. An archetype deployed in no layer is skipped.
Failing to load the repository config, the machine root, the bundle or the
embed is itself a `FAIL`, never a quiet pass.

### Gating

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
| `/delegations/<mission-id>/<delegation-id>` | one delegation record, its prompt and its tool-call trail |
| `/browse/<path>` | repository file with `git blame`, each line tagged with the mission and delegation from its commit trailers; without blame the file is shown with a notice |

Mission and delegation IDs in the URL must match the mission and delegation
ID formats or the route returns 404. Pages are rendered from embedded
`html/template` files. The dashboard lists the 30 most recent missions with
counts by status. Anything the handlers could not read (unparseable
`missions.jsonl` lines, an unreadable delegation record, a failed audit
query) is shown as a notice on the page instead of being dropped, and
results, events, reflections and corrections errors are surfaced the same
way, so a partly unreadable mission is not presented as healthy. A missing
record gives 404; a record that exists but cannot be read gives 500.

Mission reads combine local and published history as described in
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
`punt-observe-go` logging library (`diagnostic.Open`). The role comes from the
top-level command: `serve` is `mcp`, `hook` is `hook`, `ui` is `ui`, anything
else is `cli`. If the log cannot be opened, ethos prints
`ethos: private diagnostics unavailable` and continues with a discarding
logger. Diagnostics are also discarded, without a notice, in a test run whose
`HOME` is not inside the temporary directory (`ETHOS_UNDER_TEST`, or a Go test
binary), so tests never write to a developer's real log. On Windows
`diagnostic.Open` always returns a discarding logger and an error (so the
notice is printed) and usage capture is a no-op.

What is logged is restricted to metadata:

- CLI and hook invocations: one "Invocation finished" line with the command
  path, outcome, exit code, duration and the innermost error's Go type, never
  the error message (`diagnostic.ErrorType`). UI and MCP roles do not write
  this line.
- Hook invocations add allowlisted identifiers (session and agent IDs
  that pass format checks, a validated tool name, the project name), never
  tool inputs, outputs or absolute checkout paths: project and checkout are
  reduced to redacted base names. Each hook check logs a "Check finished"
  line with its stage, name, outcome and duration, and a working directory only
  when it is local to the checkout.
- MCP servers log start and stop, and one line per tool call (see
  [MCP server and tools](../integrations/mcp-server.md)).
- On SIGTERM (and SIGINT for non-UI roles) the process records its invocation
  with exit code 128+signal and then re-raises the signal; the MCP role leaves
  signal handling to its stdio server, which records a "signal" stop.

### Usage and feature-use capture

`diagnostic.Usage` records local-only structured events through the
`punt-observe-go` telemetry client and configures no network exporter.
Schemas are closed enums built from what the binary ships: command paths from
the cobra command tree for the `ethos.cli.invoke`, `ethos.hook.invoke` and
`ethos.ui.invoke` events (outcome, exit code, duration), tool and action names
from the registered MCP tool schemas for `ethos.mcp.call` (the server builds
this capture after registering its tools), and the shipped skill and command
slugs for `ethos.feature.use`. A value outside an enum is dropped by the
capture. Flushing on close is bounded to two seconds and does not change the
command result.

Feature use is derived by `hook.go` from a hook payload, reading only a name:
a `PreToolUse` of the `Skill` tool, or a `UserPromptExpansion` of a slash
command, whose name matches `ethos:<name>` or `ethos-dev:<name>` and is a
shipped skill or command (`skill:<slug>` or `command:<name>`; a `-dev` suffix
is dropped for the development plugin). It is counted only when the process is
`hook feature-use`, because `pre-tool-use` sees the same Skill call and would
count it twice.

## Related pages

- [MCP server and tools](../integrations/mcp-server.md)
- [Automatic storage repair](../storage/autorepair.md)
