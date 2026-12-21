---
type: subsystem
title: Claude Code lifecycle hooks and agent generation
description: What each ethos Claude Code hook does — session start and end, subagent start and stop, pre-compaction persona re-injection, pre-tool-use checks, the audit logger, the output formatter and the feature-use usage counter — how the shims fail open, and how ethos generates .claude/agents files from identities and roles.
tags: [hooks, claude-code, persona, subagents, agents, plugin, feature-use, usage]
verified:
  - by: openwiki/0.9.0
    at: 2026-12-21T08:05:46.625Z
sources:
  - id: openwiki-source-a9e7a953cc810c1ad4d75a9f
    resource: repo://cmd/ethos/ensure_test.go
  - id: openwiki-source-1720fb05f7f3c815eb49fbb8
    resource: repo://cmd/ethos/ensure.go
  - id: openwiki-source-c39e22c056ea1c26b2c319e5
    resource: repo://cmd/ethos/hook_precommit.go
  - id: openwiki-source-7c574466624494d06598e03b
    resource: repo://cmd/ethos/hook_stdin_watchdog.go
  - id: openwiki-source-f5f9e0f70b695c3010a39564
    resource: repo://cmd/ethos/hook.go
  - id: openwiki-source-de4c0a61c530bed2b1cac49f
    resource: repo://cmd/ethos/logging.go
  - id: openwiki-source-0ece053df3ce6e60f712142c
    resource: repo://cmd/ethos/telemetry_features_test.go
  - id: openwiki-source-91c973417259b72c28ee4a0f
    resource: repo://internal/agentmark/agentmark.go
  - id: openwiki-source-0844976ba77b323b69126cd3
    resource: repo://internal/diagnostic/hook.go
  - id: openwiki-source-c952640c2f068db4e2584437
    resource: repo://internal/diagnostic/usage.go
  - id: openwiki-source-e1c824015d0a0e0e84f8a2cf
    resource: repo://internal/hook/feature_use.go
  - id: openwiki-source-d481e97792745b163f7d5a3d
    resource: repo://internal/hook/generate_agents.go
  - id: openwiki-source-2bbb0a4cfe1112d002d25b95
    resource: repo://internal/hook/pre_compact.go
  - id: openwiki-source-a76331e2866e8cbbbb5fa0cb
    resource: repo://internal/hook/session_end.go
  - id: openwiki-source-4274e582d6575f015b4f2037
    resource: repo://internal/hook/session_start.go
  - id: openwiki-source-b606110300f7102d8eb7dcf7
    resource: repo://internal/hook/subagent_start.go
  - id: openwiki-source-7149c565ce819d1596f1957f
    resource: repo://plugin/hooks/feature-use.sh
  - id: openwiki-source-397e0f2a43dbd2bbd39358d0
    resource: repo://plugin/hooks/hooks.json
generated: { by: "openwiki/0.9.0", at: "2026-12-21T08:05:46.625Z" }
---

# Claude Code lifecycle hooks and agent generation

The Claude Code plugin registers eight hook events in
`plugin/hooks/hooks.json`. Each runs a bash shim in `plugin/hooks/` that reads
the payload and pipes it to an `ethos hook <name>` subcommand
(`cmd/ethos/hook.go`), which calls a handler in `internal/hook`. The `hook`
group registers `session-start`, `session-end`, `subagent-start`,
`subagent-stop`, `pre-compact`, `pre-tool-use`, `format-output`, `audit-log`,
`feature-use` and the hidden `commit-trailers`. `stdin-watchdog` is registered
separately in `cmd/ethos/hook_stdin_watchdog.go`.

| Event | Shim | Subcommand | Handler |
|---|---|---|---|
| SessionStart | `session-start.sh` | `session-start` | `HandleSessionStart` |
| SessionEnd | `session-end.sh` | `session-end` | `HandleSessionEnd` |
| SubagentStart | `subagent-start.sh` | `subagent-start` | `HandleSubagentStartWithDeps` |
| SubagentStop (30-minute timeout) | `subagent-stop.sh` | `subagent-stop` | `HandleSubagentStopWithIO` |
| PreCompact | `pre-compact.sh` | `pre-compact` | `HandlePreCompact` |
| PreToolUse (all tools) | `pre-tool-use.sh` | `pre-tool-use` | `pretooluse.go` |
| PreToolUse (`Skill` tool) | `feature-use.sh` | `feature-use` | `HandleFeatureUse` |
| UserPromptExpansion | `feature-use.sh` | `feature-use` | `HandleFeatureUse` |
| PostToolUse (all tools) | `audit-log.sh` | `audit-log` | `HandleAuditLog` |
| PostToolUse (ethos MCP tools) | `suppress-output.sh` | `format-output` | `format_output.go` |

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
enabled in the current checkout. It never treats `stdin-watchdog` or
`feature-use` as dormant, nor any hook invoked with `-h`, `--help` or
`--probe`. The kill switch also stops `subagent-stop` and `post-edit` inside
the binary, and `feature-use` returns immediately under it. Under the kill switch, `hook pre-commit`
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

## Feature-use counting

`ethos hook feature-use` only measures. It is registered twice in
`hooks.json`, both times through `feature-use.sh`: on UserPromptExpansion
(a person typed `/ethos:<name>`, which never reaches PreToolUse) and on
PreToolUse with the `Skill` matcher (the model invoked a skill). The shim has
the same kill-switch, absent-directory, `PATH` and 10-second stdin guards as
the other shims.

`HandleFeatureUse` reads the payload and writes nothing; its only effect is
`diagnostic.SetHookInput`, which derives a feature name from the payload.
`featureUsed` accepts only a `Skill` PreToolUse or a `slash_command`
UserPromptExpansion, matches the name against `ethos:` or `ethos-dev:`, and
resolves it to `skill:<slug>` or `command:<name>` from the lists of what ethos
ships (`ethos-dev` command names lose their `-dev` suffix). Arguments and
prompt text are never read. When the process finishes,
`startLogging`'s `finishProcess` calls `Usage.FeatureUse` for the
`hook feature-use` path only, which records one `ethos.feature.use` usage row
with `kind` (`skill` or `command`) and `name`. Other hooks, including
`pre-tool-use`, see the same Skill call but never count it, so one use is one
row. A name outside the closed set is dropped.

Because `/ethos:enable` is typed exactly where ethos is off, feature-use runs
even where ethos is disabled. `exemptFromEnsure` also exempts it (with
`subagent-stop`) from the storage-repair gate, so counting a use never repairs
storage; `ensure_test.go` walks every command and asserts that `feature-use`,
`stdin-watchdog`, `post-edit` and `subagent-stop` do not reach `Ensure`, while
every other command does. `telemetry_features_test.go` covers a typed command,
a model-invoked skill, counting once, and counting in a disabled checkout.

## Stdin watchdog

`ethos hook stdin-watchdog <pid>` is a hidden helper that bounds the lifetime
of a shell stdin reader: it waits `hook.InputTimeout` and then stops the given
process. It is not dormant-gated, writes no diagnostic log or usage row, and is
exempt from ensure. `--probe` checks that the binary supports it, and
`--probe --cancel` also checks that `post-edit` stops its checks when
signalled. The generated agent `post-edit` hook command uses these probes to
choose between the watchdog and a plain `sleep 10` fallback.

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
which Claude Code then skips silently.

## Related pages

- [Audit log, sealing and redaction](../audit/audit-log-and-sealing.md)
- [Session rosters and persona declaration](../concepts/sessions.md)
- [Write-set and verifier enforcement](../missions/write-set-and-verifier-enforcement.md)
