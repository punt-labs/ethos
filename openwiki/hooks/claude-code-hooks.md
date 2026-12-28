---
type: subsystem
title: Claude Code lifecycle hooks and agent generation
description: What each ethos Claude Code hook does — session start and end, subagent start and stop, pre-compaction persona re-injection, PreToolUse dispatch (Agent spawns, inheritance, preconditions, verifier allowlist), handoff checks, the audit logger, the output formatter and the feature-use counter — how the shims fail open, and how ethos generates .claude/agents files.
tags: [hooks, claude-code, persona, subagents, agents, plugin, pretooluse, handoff]
verified:
  - by: openwiki/0.9.0
    at: 2026-12-28T08:05:38.863Z
sources:
  - id: openwiki-source-10cbe8743e474e30cf70bfdf
    resource: repo://cmd/ethos/hook_commit_msg.go
  - id: openwiki-source-09761850593d899f7c2c93cc
    resource: repo://cmd/ethos/hook_post_edit.go
  - id: openwiki-source-c39e22c056ea1c26b2c319e5
    resource: repo://cmd/ethos/hook_precommit.go
  - id: openwiki-source-7c574466624494d06598e03b
    resource: repo://cmd/ethos/hook_stdin_watchdog.go
  - id: openwiki-source-f5f9e0f70b695c3010a39564
    resource: repo://cmd/ethos/hook.go
  - id: openwiki-source-91c973417259b72c28ee4a0f
    resource: repo://internal/agentmark/agentmark.go
  - id: openwiki-source-b759adafb54a1a7e0a9dc528
    resource: repo://internal/checkset/checkset.go
  - id: openwiki-source-e1c824015d0a0e0e84f8a2cf
    resource: repo://internal/hook/feature_use.go
  - id: openwiki-source-cf8d095cd0ae4d275b27a50d
    resource: repo://internal/hook/format_output.go
  - id: openwiki-source-d481e97792745b163f7d5a3d
    resource: repo://internal/hook/generate_agents.go
  - id: openwiki-source-588f4861d17e8c7b884deeab
    resource: repo://internal/hook/handoff_gate.go
  - id: openwiki-source-6ec6a7d6a2a04154b56e4b33
    resource: repo://internal/hook/handoff_sandbox_darwin.go
  - id: openwiki-source-f2ed402acdb763be61d0a9e8
    resource: repo://internal/hook/handoff_sandbox_linux.go
  - id: openwiki-source-ae04807f92399cc2ee4bd3e2
    resource: repo://internal/hook/handoff_sandbox_other.go
  - id: openwiki-source-e2247e471b2112e69a8010f6
    resource: repo://internal/hook/mission_types.go
  - id: openwiki-source-2bbb0a4cfe1112d002d25b95
    resource: repo://internal/hook/pre_compact.go
  - id: openwiki-source-b58e3e8a0b4cf67a231b4afd
    resource: repo://internal/hook/pretooluse_caller.go
  - id: openwiki-source-5b5a43e2f46167e742830fd6
    resource: repo://internal/hook/pretooluse_dispatch.go
  - id: openwiki-source-d8a5667e4f8a9eac5bf5be6b
    resource: repo://internal/hook/pretooluse_inherit.go
  - id: openwiki-source-676e56e9939b751ced597705
    resource: repo://internal/hook/pretooluse.go
  - id: openwiki-source-a76331e2866e8cbbbb5fa0cb
    resource: repo://internal/hook/session_end.go
  - id: openwiki-source-4274e582d6575f015b4f2037
    resource: repo://internal/hook/session_start.go
  - id: openwiki-source-dbda65607625f7074580a1eb
    resource: repo://internal/hook/stage_checks.go
  - id: openwiki-source-b606110300f7102d8eb7dcf7
    resource: repo://internal/hook/subagent_start.go
  - id: openwiki-source-08ba4ab1782a4f6960cb9d68
    resource: repo://internal/hook/subagent_stop.go
  - id: openwiki-source-397e0f2a43dbd2bbd39358d0
    resource: repo://plugin/hooks/hooks.json
generated: { by: "openwiki/0.9.0", at: "2026-12-28T08:05:38.863Z" }
---

# Claude Code lifecycle hooks and agent generation

The Claude Code plugin registers eight hook events in
`plugin/hooks/hooks.json`. Each runs a bash shim in `plugin/hooks/` that reads
the payload and pipes it to a hidden `ethos hook <name>` subcommand
(`cmd/ethos/hook.go`), which calls a handler in `internal/hook`.

| Event | Shim | Subcommand | Handler |
|---|---|---|---|
| SessionStart | `session-start.sh` | `session-start` | `HandleSessionStart` |
| SessionEnd | `session-end.sh` | `session-end` | `HandleSessionEnd` |
| SubagentStart | `subagent-start.sh` | `subagent-start` | `HandleSubagentStartWithDeps` |
| SubagentStop (30-minute timeout) | `subagent-stop.sh` | `subagent-stop` | `HandleSubagentStopWithIO` |
| PreCompact | `pre-compact.sh` | `pre-compact` | `HandlePreCompact` |
| PreToolUse (all tools) | `pre-tool-use.sh` | `pre-tool-use` | `HandlePreToolUseWithContext` |
| PreToolUse (`Skill` tool) and UserPromptExpansion | `feature-use.sh` | `feature-use` | `HandleFeatureUse` |
| PostToolUse (all tools) | `audit-log.sh` | `audit-log` | `HandleAuditLog` |
| PostToolUse (ethos MCP tools) | `suppress-output.sh` | `format-output` | `format_output.go` |

`cmd/ethos/hook.go` registers `session-start`, `session-end`,
`subagent-start`, `subagent-stop`, `pre-compact`, `pre-tool-use`,
`format-output`, `audit-log`, `feature-use` and the hidden `commit-trailers`.
Other files in `cmd/ethos` add the remaining members of the group
(`pre-commit`, `commit-msg`, `post-edit`, `stdin-watchdog`).
`ethos hook commit-trailers` is not a Claude Code hook; the `commit-msg` git
hook calls it to add mission and delegation trailers to a commit message. It
always exits 0 and stays silent for a commit made outside Claude Code, but
prints a stderr note when a commit under Claude Code cannot be tied to a
session.

## Failure behavior

Hooks fail open. Each shim exits 0 without running ethos when
`~/.punt-hooks-kill` exists, `~/.punt-labs/ethos` is absent, or `ethos` is not
on `PATH`. It reads stdin in bash with a 10-second deadline, because Go cannot
reliably read the stdin Claude Code passes through `/bin/sh` on Linux (DES-029).
It sends stderr to `~/.punt-labs/ethos/hook-errors.log` and ignores the exit
status. A handler can still return non-zero: that is the signal for a direct
invocation or `ethos doctor`, not for Claude Code.

In the binary, `dormantHook` exits 0 before any handler runs when ethos is not
enabled in the current checkout. `feature-use` is never dormant, because
`/ethos:enable` is typed where ethos is still off. The kill switch also stops
`subagent-stop` and `post-edit` inside the binary. Under the kill switch,
`hook pre-commit` skips repair, sealing and verification, and changes nothing
in the index: it lists any staged path under `.punt-labs/local/` with the
`git rm --cached` command to remove it, and blocks the commit while such a path
is staged.

The `hook` group command has a `RunE` and accepts no arguments on purpose.
Without it, cobra answers an unknown subcommand by printing help on stdout and
exiting 0, and a shell caller using an older binary would read help text as a
result.

## SessionStart

`HandleSessionStart` locates the repository once and uses that answer
throughout. In order, it:

1. Reads the payload and the `session_id`.
2. Treats an unreadable store, an unlocatable checkout, or a bundle or policy
   that cannot be honoured as a store failure. Then no agent persona is loaded,
   nothing is taken from the global store in its place, the session is told
   why, and the roster records `repo_unresolved`.
3. Resolves the human identity, runs the automatic storage repair with a time
   budget, and refreshes stale ethos sections in git hooks. Repair results
   become one "upgraded storage" line.
4. Creates the session roster with the human and the primary agent, and writes
   the `sessions/current/<claude-pid>` pointer.
5. Exports session environment variables when ethos is enabled.
6. Emits the persona block of the agent named by `agent` in
   `.punt-labs/ethos.yaml` as `additionalContext`. With no configured agent it
   emits a fallback for the human identity.

An unreadable repository config is also the hook's exit status, so `doctor`
and direct runs see it. The repair pass skips the lock when another repair
already holds it, so a session start never waits behind one, and it touches the
repository only where a shared marker turns ethos on.

## PreCompact

`HandlePreCompact` finds the session's primary agent participant and prints its
full persona block plus team context as plain text, so behavioral instructions
survive context compaction. If the repository cannot be answered for, no
persona is injected.

## PreToolUse

One `pre-tool-use` invocation serves every tool call. It reads the payload and
denies rather than failing open when the payload is oversized (the allowlist
cannot be applied to what cannot be inspected). Routing, in order:

1. **ethos's own MCP tools** (`mcp__plugin_ethos(-dev)?_self__*`) go through
   `handleEthosMCPCall`. The ordinary gates run first and a denial stands;
   otherwise the hook rewrites the call's input so the reserved `_caller`
   argument carries the real `{session_id, agent_id}`, overwriting anything the
   model supplied. If the caller cannot be determined, any model-supplied
   `_caller` is removed. An unreadable payload for such a tool is denied.
2. **`Agent` spawns** go to `dispatchAgent` (below).
3. **Every other tool** first meets the mission preconditions gate
   (`Read`, `Grep` and `Glob` are exempt), then the verifier file allowlist.

ethos decides only "deny" or nothing: the output type has no way to say
"allow", because in Claude Code that would approve a call past the user's own
permission rules (DES-074). A passing call carries no decision, only optional
`additionalEnv`.

### Preconditions and verifier allowlist

When `MISSION_ID` is set, the contract's preconditions are evaluated. A violated
predicate always blocks. An unevaluable one (the store, mission or checkout
cannot be read) blocks by default and only warns and allows when the contract
sets `strict_preconditions: false`.

When `ETHOS_VERIFIER_ALLOWLIST` is set (SubagentStart sets it for a verifier
spawn), in-repo MCP writes are denied and `Write`/`Edit` targets must fall
inside the colon-separated allowlist after symlink resolution. A path outside it
is still allowed if `ETHOS_VERIFIER_EXTRACT_INTO` lists a directory containing
it and the target does not yet exist. See
[Write-set and verifier enforcement](../missions/write-set-and-verifier-enforcement.md).

### Agent dispatch

`dispatchAgent` assigns each `Agent` spawn a delegation and decides which
mission, if any, it serves.

```mermaid
flowchart TD
    A["Agent spawn"] --> R{"store located?"}
    R -- no --> X["deny with cause"]
    R -- yes --> L["take per-session dispatch lock"]
    L --> E{"MISSION_ID env set?"}
    E -- yes --> B["Tier B, bound via env"]
    E -- no --> P{"pending dispatch matches agent type?"}
    P -- yes --> B2["Tier B, bound via dispatch"]
    P -- no --> C{"open claim on session?"}
    C -- yes --> B3["Tier B, bound via claim"]
    C -- no --> I{"PARENT_DELEGATION_ID inherits?"}
    I -- yes --> B4["Tier B, bound via inheritance"]
    I -- no --> TA["Tier A: advice and delegation id"]
```

Order in which an Agent spawn is bound to a mission or left unbound.

- **Store first.** The mission store is located once; if that fails the spawn is
  denied with the cause, and no later step reads the global store in its place.
- **Explicit `MISSION_ID`** is Tier B. A mission that fails to load blocks the
  spawn; a mission that loads but is no longer open falls through with a stderr
  warning and never blocks.
- **Pending dispatch** (`ethos mission dispatch`) binds the spawn whose agent
  type equals the recorded worker, oldest entry first. Entries whose mission is
  provably non-open are cleared; entries that fail to load are skipped but kept.
  When two or more live entries match, the oldest wins and the hook warns that
  `MISSION_ID` can pick another. A dispatch binding is single-use and is
  consumed only after the spawn is admitted.
- **Claim** (`ethos mission claim`) is sticky and not gated by agent type. A
  binding whose origin is not a clean claim is refused with a warning, and a
  claim on a non-open mission is skipped.
- **Inheritance** (`pretooluse_inherit.go`) applies when `PARENT_DELEGATION_ID`
  is set: the hook walks the parent delegation chain and adopts the first
  ancestor mission whose `delegations[]` template has `inherits_contract: true`
  and a spawn pattern matching the child's agent type. The walk is bounded by
  `max_delegation_depth`, guards against cycles, and is non-blocking: every
  failure warns and falls through to Tier A.
- **Tier A** emits an advisory line and allocates a delegation id
  (`DELEGATION_ID`, `PARENT_DELEGATION_ID`, `PARENT_SESSION_ID`). If allocation
  fails the spawn still proceeds.

The whole match-through-admit sequence runs under a per-session dispatch-pending
lock, so two concurrent `Agent` calls cannot both claim the same entry.

Tier B writes a delegation skeleton (`record.yaml`) under the mission, stamped
with how it was bound (`mission_id_env`, `inherited`,
`active_mission_sidecar_claim` or `active_mission_sidecar_dispatch`, which
`mission abandon --disclaim` later checks). It takes
the shared mission lock and the exclusive delegation lock, and re-checks the
mission is still open while holding them so a concurrent close cannot leave an
open delegation behind. It then enforces the depth ceiling: a spawn that would
exceed `max_delegation_depth`, or whose ancestor chain cannot be read, is denied
and its skeleton closed with verdict `aborted`. Finally it writes a
delegation-binding sidecar, because `additionalEnv` does not reach hook
processes, and emits `DELEGATION_ID`, `MISSION_ID`, `PARENT_SESSION_ID` and
`MISSION_ARTIFACTS_DIR`.

### Mission types

Every mission store the hook builds reads mission types through
`hook.ArchetypeStore` (`mission_types.go`), so a mission is read back under the
type it was created with. The store looks in the repository's `.punt-labs/ethos`
and the global root, and resolves the active bundle from the repository
configuration on each lookup, so long-running processes follow config changes.
A bundle that cannot be resolved surfaces as an error rather than a silent
fallback.

## SubagentStart and SubagentStop

`HandleSubagentStartWithDeps` joins the subagent to the roster and emits its
persona block when the subagent's type matches an ethos identity. It also
enforces the frozen-evaluator gate (DES-033): when the spawn declares a
`MISSION_ID` whose open mission names this subagent as evaluator, the
evaluator's content hash must match the hash pinned in the mission, or the
spawn is refused with the mission, both hash prefixes and the relaunch
instruction; the delegation skeleton written by PreToolUse is closed as
`aborted`. The gate runs before the roster join, so a refused spawn leaves no
trace there. A spawn with no `MISSION_ID` runs, but a diagnostic saying
enforcement is inactive is shown both to the subagent and to the operator when
its handle is the evaluator of some open mission. When the store cannot be
located, a spawn that declares a mission is refused instead of being checked
against the global store.

A verifier spawn does not get the normal persona. It gets an isolation block
instead: the contract bytes exactly as read for the hash check, the success
criteria, the file allowlist, any `extract_into` directories and the concrete
files the `write_set` resolves to. The hook also sets `ETHOS_VERIFIER_ALLOWLIST`
and `ETHOS_VERIFIER_EXTRACT_INTO` for that subagent's PreToolUse hooks.

`HandleSubagentStopWithIO` removes the participant from the roster first, then
runs handoff checks. The participant's `checkout_state` fingerprint lets the
stop skip those checks when the subagent changed nothing.

### Handoff checks and the sandbox

The handoff stage collects the files the stopping subagent wrote (from the
session audit stream) and runs the checks configured for the `handoff` stage
within `checkset.HandoffStageBudget` (29 minutes, inside the hook's 30-minute timeout). A blocking
failure becomes a `decision: block` response with a redacted reason; if
`stop_hook_active` is already set, the same text is shown as a notice instead,
so a stop cannot loop. A check marked `on_fail: advisory` reports a notice only.

Checks that declare a snapshot or worktree profile run through `runHandoffGate`
in an isolated sandbox rather than against the live checkout. The gate:

- keys a cached result on the runner build, the checkout identity, the declared
  input contents, the policy, the selected check, handoff data, system inputs and
  a Git view, and reuses a prior verdict for an identical key;
- takes an exclusive lease per key so concurrent stops do not repeat the run,
  and re-verifies the checkout, policy and data after waiting or running;
- materializes the snapshot under the local handoff cache and runs the check
  inside it, with the checkout presented at `/checkout`. On Linux this is a
  private namespace child (`RunHandoffSandbox`) with a minimal environment
  (`PATH`, `LC_ALL=C`, `TZ=UTC`, `HOME=/nonexistent`); on macOS a probed
  sandbox is used; elsewhere isolation is unavailable.

The gate defers rather than failing when it cannot prove isolation: an
unsupported host, a profile field the platform lacks, a literal argument naming
the live checkout, an input set that changed during the run, or a failed
sandbox probe. A deferred gate tells the agent to run the explicit project
command (`handoffManualCommand`) and blocks or advises according to the check's
`on_fail`. A `live-verified` isolation mode is macOS only and needs a prior
`ethos handoff approve-live <policy>`.

## SessionEnd

`HandleSessionEnd` treats the end of a session like `ethos mission release`:
every mission claim, delegation-binding sidecar and pending dispatch for the
session is cleared, so a resumed session inherits no attribution.
`session.Store.Delete` clears the sidecars before removing the roster; if
clearing fails, the roster is left in place so a later purge can retry. The
hook logs the error and continues.

## PostToolUse and feature-use

PostToolUse runs the audit logger for every tool
([Audit log, sealing and redaction](../audit/audit-log-and-sealing.md)). A
dropped or unlocked entry never blocks the tool call, but it is shown in the
session as a system message instead of staying in the hook's stderr log. In a
repository the entry is written through the shared stream lock; outside one it
falls back to the legacy per-session lock and, if that lock cannot be taken,
writes unlocked rather than lose the entry.

For ethos's own MCP tools, `format-output` renders the tool result as formatted
text, dispatching on tool name and method. The `mission` and `pipeline` tools
have per-method formatter tables; `MethodFormatted` lets a test fail when a
method is added with none, since unknown methods fall back to a 200-character
truncation. The pipeline formatters render `list` as a table with `when:` and
`ends_with:` guidance lines under each description, `show` as numbered stages
with worker, evaluator, `inputs_from` and `write_set`, and `instantiate` as one
row per stage (stage, mission id, type, dependencies), with a dry-run summary
that says the ids are placeholders.

`feature-use` runs on UserPromptExpansion (a person typed `/ethos:<name>`) and
on PreToolUse of the `Skill` tool. It only measures: it reads the payload so the
diagnostics record the skill or slash command in use, writes nothing and never
fails the hook.

## Generated agent files

`hook.GenerateAgentFilesTo` writes `.claude/agents/<handle>.md` for each agent
identity on the repository's team, from the identity, its personality, writing
style, talents and role. It skips the repository's main agent and human
identities. Writes are idempotent: a file is written only when its content
changes, and each change is reported on stderr with its net line count.

In a linked worktree, configuration and team data are read from the shared
store root, but files are written into the current checkout, where that
checkout's Claude Code reads them.

Each generated file carries the marker
`# generated by ethos — edit .punt-labs/ethos, not this file` as the first line
inside its YAML frontmatter (`internal/agentmark`), so readers can tell it from
a hand-written agent and Claude Code's loader ignores it. Generated agents are
expected source changes when their inputs or the binary change: edit the
identity sources, not the output. `ethos enable --agents-only` regenerates them;
Claude Code discovers agent types only at session start.

Skills referenced from a generated agent are named through
`internal/pluginskill`, the single list of skills ethos ships. Only those
resolve as `ethos:<slug>` (or `ethos-dev:<slug>`); any other skill keeps its
own name, because prefixing it would point at a skill ethos does not ship,
which Claude Code then skips silently.

## Related pages

- [Audit log, sealing and redaction](../audit/audit-log-and-sealing.md)
- [Session rosters and persona declaration](../concepts/sessions.md)
- [Write-set and verifier enforcement](../missions/write-set-and-verifier-enforcement.md)
- [Doctor, UI and diagnostics](../operations/doctor-ui-and-diagnostics.md)
