---
type: concept
title: Session rosters and persona declaration
description: How ethos identifies the Claude Code process that owns a call, keeps a locked per-session roster of human and agent participants with personas, points each Claude process at its session, and purges stale sessions without losing unsealed audit lines.
tags: [session, roster, persona, iam, process-tree, purge]
verified:
  - by: openwiki/0.9.0
    at: 2026-12-16T13:32:04.349Z
sources:
  - id: openwiki-source-70991026f1538e8215a8789e
    resource: repo://docs/development.md
  - id: openwiki-source-de83489e129bc16d854fba67
    resource: repo://internal/process/tree.go
  - id: openwiki-source-c3138a2e20a1bb95abc1c522
    resource: repo://internal/session/session.go
  - id: openwiki-source-94505456902c51956f25046e
    resource: repo://internal/session/store.go
generated: { by: "claude-code", at: "2026-12-16T13:32:04.349Z" }
---

# Session rosters and persona declaration

A session roster records who is taking part in one Claude Code session: the
human, the primary agent, and any subagents, each with an optional persona
(an identity handle). Identity resolution reads it first, so the persona
declared for a session decides who `whoami` and the hooks think the caller is.
See [Identities, attributes and resolution](identity-and-resolution.md).

## Data model

`session.Roster` (`internal/session/session.go`) holds:

| Field | Meaning |
|---|---|
| `session` | Claude Code session id |
| `started` | RFC 3339 start time |
| `repo` | Git-remote identity (`org/name`), shared by every checkout of that repository |
| `repo_unresolved` | Why the repository identity could not be resolved at start; never recorded as an empty `repo` |
| `checkout` | The one filesystem path whose local live audit zone this session writes to |
| `host` | Host name |
| `participants` | List of `Participant` |

`repo` and `checkout` are different bindings and neither substitutes for the
other. A participant has an `agent_id`, `persona`, `agent_type`, `parent`,
`joined`, free-form `ext`, and `checkout_state`, a fingerprint taken when a
subagent starts so its stop can skip handoff checks when nothing changed.

## Storage and locking

Rosters live in the global store at
`~/.punt-labs/ethos/sessions/<session-id>.yaml`, with a per-session lock file
beside each one. Every write holds an exclusive per-session lock (flock on
Unix, `LockFileEx` on Windows). The lock is not re-entrant: a nested
acquisition from the same goroutine deadlocks, so each write path takes it
exactly once at the top.

When session locks nest inside mission locks, the order is fixed: global
mission create lock → repository mission create lock → per-mission lock
(shared) → per-delegation lock (exclusive) → per-session lock. Locks are
released in reverse order.

## Which Claude process owns this call

`process.FindClaudePID` resolves the owning Claude Code process freshly on every
call; it is never cached, because `ethos serve` outlives the sessions it sees.
It prefers `CLAUDE_PID`, which Claude Code sets per session on every child
process, but only after corroborating that the PID is a live ancestor of the
current process. A dead ancestor's PID may have been reused by an unrelated
Claude session. If `CLAUDE_PID` is absent or uncorroborated, it falls back to
walking the process tree (at most 10 levels, using `/proc` on Linux, sysctl on
macOS and `CreateToolhelp32Snapshot` on Windows) to the topmost process named
`claude`.

The tree-walk fallback is not used for session lookup. Every concurrent session
on a host shares one `claude daemon run` ancestor, so the walk cannot tell
sessions apart. `resolve.SessionID` keys the session pointer on the
corroborated `CLAUDE_PID` alone and reports the session as unresolvable
otherwise.

`process.UnderClaudeCode` separates two states that must not be confused: not
running under Claude Code at all (headless, CI, SDK — no session expected) and
running under Claude Code with an unresolvable session (a session was expected,
so resolution fails loudly). It checks `CLAUDE_PID`, `CLAUDECODE`, and the
process walk.

## Session pointers

The SessionStart hook writes a pointer file
`sessions/current/<claude-pid>` containing the session id.
`WriteCurrentSession` rejects a blank PID or session id and writes through a
temp file, fsync and rename, so a reader sees either the old or the new id and
never a partial file. `ReadCurrentSession` treats an empty file as an error,
not as "no session", so a crash mid-write cannot make resolution silently fall
through to git or the OS user (DES-074).

## Declaring a persona

`ethos session iam <persona>` sets the persona of the caller's own participant
record. `ethos session` prints the current roster; `join` and `leave` add and
remove participants. The SessionStart hook creates the roster with the human
as the root participant and the primary agent, and SubagentStart and
SubagentStop add and remove subagents.

## Stale sessions

`Store.Purge` removes rosters whose session has ended. A roster with no
participants is stale. A roster with one participant (a solo session) ages out
after 24 hours. Otherwise the primary agent is participant index 1: a numeric
`agent_id` is stale when that process is no longer alive; a non-numeric one
ages out after 24 hours. A roster that cannot be read is deleted under its
lock. Deletion failures are reported and returned as refused, not dropped.

`PurgeTombstoned` adds the audit guard. Before removing a stale session bound
to a repository, it checks the session's live audit file. If that file still
holds lines past the sealed watermark, the purge refuses unless forced, and a
forced purge leaves a flagged tombstone so the seal can still find the
session. A session bound to a different repository identity is left for a purge
run in that repository, because its live files are under another checkout.

## Related pages

- [Identities, attributes and resolution](identity-and-resolution.md)
- [Claude Code lifecycle hooks and agent generation](../hooks/claude-code-hooks.md)
- [Audit log, sealing and redaction](../audit/audit-log-and-sealing.md)
