---
type: subsystem
title: Claude Code lifecycle hooks and agent generation
description: What each ethos Claude Code hook does — session start and end, subagent start and stop, pre-compaction persona re-injection, pre-tool-use checks, the audit logger and the output formatter — how the shims fail open, and how ethos generates .claude/agents files from identities and roles.
tags: [hooks, claude-code, persona, subagents, agents, plugin]
verified:
  - by: openwiki/0.9.0
    at: 2026-12-28T21:55:43.843Z
sources:
  - id: openwiki-source-c39e22c056ea1c26b2c319e5
    resource: repo://cmd/ethos/hook_precommit.go
  - id: openwiki-source-f5f9e0f70b695c3010a39564
    resource: repo://cmd/ethos/hook.go
  - id: openwiki-source-91c973417259b72c28ee4a0f
    resource: repo://internal/agentmark/agentmark.go
  - id: openwiki-source-0a8366e69d2a39cbd0f46c1c
    resource: repo://internal/hook/audit_paths.go
  - id: openwiki-source-e1c824015d0a0e0e84f8a2cf
    resource: repo://internal/hook/feature_use.go
  - id: openwiki-source-d481e97792745b163f7d5a3d
    resource: repo://internal/hook/generate_agents.go
  - id: openwiki-source-2bbb0a4cfe1112d002d25b95
    resource: repo://internal/hook/pre_compact.go
  - id: openwiki-source-5b5a43e2f46167e742830fd6
    resource: repo://internal/hook/pretooluse_dispatch.go
  - id: openwiki-source-d8a5667e4f8a9eac5bf5be6b
    resource: repo://internal/hook/pretooluse_inherit.go
  - id: openwiki-source-a76331e2866e8cbbbb5fa0cb
    resource: repo://internal/hook/session_end.go
  - id: openwiki-source-4274e582d6575f015b4f2037
    resource: repo://internal/hook/session_start.go
  - id: openwiki-source-b606110300f7102d8eb7dcf7
    resource: repo://internal/hook/subagent_start.go
generated: { by: "claude-code", at: "2026-12-28T21:55:43.843Z" }
---

# Claude Code lifecycle hooks and agent generation

The Claude Code plugin registers seven hook events in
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
| PreToolUse (all tools) | `pre-tool-use.sh` | `pre-tool-use` | `pretooluse.go` |
| PostToolUse (all tools) | `audit-log.sh` | `audit-log` | `HandleAuditLog` |
| PostToolUse (ethos MCP tools) | `suppress-output.sh` | `format-output` | `format_output.go` |
| UserPromptExpansion, PreToolUse (Skill tool) | `feature-use.sh` | `feature-use` | `HandleFeatureUse` |

`ethos hook commit-trailers` is not a Claude Code hook; the `commit-msg` git
hook calls it to add mission and delegation trailers to a commit message.

## Failure behavior

Hooks fail open. Each shim exits 0 without running ethos when
`~/.punt-hooks-kill` exists, `~/.punt-labs/ethos` is absent, or `ethos` is not
on `PATH`. It reads stdin in bash with a 10-second deadline, because Go cannot
reliably read the stdin Claude Code passes through `/bin/sh` on Linux (DES-029).
It sends stderr to `~/.punt-labs/ethos/hook-errors.log` and ignores the exit
status. A handler can still return non-zero: that is the signal for a direct
invocation or `ethos doctor`, not for Claude Code.

In the binary, `dormantHook` exits 0 before any handler runs when ethos is not
enabled in the current checkout. `feature-use` is exempt: it only measures,
and `/ethos:enable` is typed where ethos is off. The kill switch also stops `subagent-stop`
and `post-edit` inside the binary. Under the kill switch, `hook pre-commit`
skips repair, sealing and verification, and changes nothing in the index: it
lists any staged path under `.punt-labs/local/` with the `git rm --cached`
command to remove it, and blocks the commit while such a path is staged.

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
and direct runs see it.

## PreCompact

`HandlePreCompact` finds the session's primary agent participant and prints its
full persona block plus team context as plain text, so behavioral instructions
survive context compaction. If the repository cannot be answered for, no
persona is injected.

## SubagentStart and SubagentStop

`HandleSubagentStartWithDeps` joins the subagent to the roster and emits its
persona block when the subagent's type matches an ethos identity. It also
enforces the frozen-evaluator gate (DES-033): when the spawn declares a
`MISSION_ID` whose open mission names this subagent as evaluator, the
evaluator's content hash must match the hash pinned in the mission, or the
spawn is refused with the mission, both hash prefixes and the relaunch
instruction. A spawn with no `MISSION_ID` runs, but a diagnostic saying
enforcement is inactive is shown both to the subagent and to the operator.
When the store cannot be located, a spawn that declares a mission is refused
instead of being checked against the global store.

`HandleSubagentStopWithIO` removes the participant from the roster first, then
runs handoff checks. The participant's `checkout_state` fingerprint lets the
stop skip those checks when the subagent changed nothing.

## SessionEnd

`HandleSessionEnd` treats the end of a session like `ethos mission release`:
every mission claim, delegation-binding sidecar and pending dispatch for the
session is cleared, so a resumed session inherits no attribution.
`session.Store.Delete` clears the sidecars before removing the roster; if
clearing fails, the roster is left in place so a later purge can retry. The
hook logs the error and continues.

## Feature use

`ethos hook feature-use` counts the ethos slash commands and skills in use.
It runs when a person types `/ethos:<name>` (UserPromptExpansion) and when the
model invokes the Skill tool. `HandleFeatureUse` reads the payload so the
private diagnostic log can name the command or skill, writes no output and
never fails. Only names ethos ships are counted: slash commands from
`internal/plugincommand` and skills from `internal/pluginskill`, both literal
lists kept in step with the `plugin/` tree by tests. What a person typed after
the command is not recorded.

## Identifiers from the environment

Session, mission and delegation IDs reach the hooks from the payload or the
spawning process's environment. Each is validated before it names a path:
`mission.CheckSessionID` before an audit path is built,
`mission.CheckDelegationPathIDs` before a delegation's artifacts directory is
created or a skeleton record is closed, and `mission.IsDelegationID` before a
parent delegation is looked up. A malformed ID is refused, never reduced to
its base name.

## PreToolUse and PostToolUse

PreToolUse enforces the verifier file allowlist and the delegation-depth
ceiling on Agent spawns; see
[Write-set and verifier enforcement](../missions/write-set-and-verifier-enforcement.md).
PostToolUse runs the audit logger for every tool
([Audit log, sealing and redaction](../audit/audit-log-and-sealing.md)) and,
for ethos's own MCP tools, `format-output`, which renders the tool result as
formatted text.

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
which Claude Code then skips silently. A slug ethos has withdrawn
(`pluginskill.Withdrawn`) is dropped, so a leftover bundle or an old identity
cannot put a dead skill name in a generated agent.

## Related pages

- [Audit log, sealing and redaction](../audit/audit-log-and-sealing.md)
- [Session rosters and persona declaration](../concepts/sessions.md)
- [Write-set and verifier enforcement](../missions/write-set-and-verifier-enforcement.md)
