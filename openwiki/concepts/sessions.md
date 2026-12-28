---
type: concept
title: Sessions
description: How ethos models a session as a locked roster of human and agent participants with personas, how a session is started explicitly or by Claude Code hooks, how every command resolves which session it is in, and how stale sessions are purged without losing unsealed audit lines.
tags: [session, roster, persona, iam, explicit-session, ETHOS_SESSION, process-tree, purge]
verified:
  - by: openwiki/0.9.0
    at: 2026-12-28T08:05:38.863Z
sources:
  - id: openwiki-source-c60e112c1ebd98b2a441e468
    resource: repo://cmd/ethos/iam.go
  - id: openwiki-source-20eff631b7c589467d4b6890
    resource: repo://cmd/ethos/session.go
  - id: openwiki-source-70991026f1538e8215a8789e
    resource: repo://docs/development.md
  - id: openwiki-source-a874da3f164c6c2a74d8a23a
    resource: repo://internal/mcp/tools.go
  - id: openwiki-source-ae38d3f05ecf27ab90847282
    resource: repo://internal/mission/paths.go
  - id: openwiki-source-9e117920a6a028c4ba3f88f0
    resource: repo://internal/mission/session_id_test.go
  - id: openwiki-source-de83489e129bc16d854fba67
    resource: repo://internal/process/tree.go
  - id: openwiki-source-b8e5a9529362d2f7297aeb1e
    resource: repo://internal/resolve/resolve.go
  - id: openwiki-source-4bef797dbe32aa44f7214c55
    resource: repo://internal/session/match.go
  - id: openwiki-source-c3138a2e20a1bb95abc1c522
    resource: repo://internal/session/session.go
  - id: openwiki-source-94505456902c51956f25046e
    resource: repo://internal/session/store.go
generated: { by: "openwiki/0.9.0", at: "2026-12-28T08:05:38.863Z" }
---

# Sessions

A session roster records who is taking part in one working session: the human,
the primary agent, and any subagents, each with an optional persona (an
identity handle). Identity resolution reads it first, so the persona declared
for a session decides who `whoami` and the hooks think the caller is. See
[Identities, attributes and resolution](identity-and-resolution.md).

A session can begin in two ways, and both end up in the same store with the
same schema:

- **Implicitly**, by the Claude Code SessionStart hook, which receives the
  session id from Claude Code and writes a pointer file keyed on the Claude
  process.
- **Explicitly**, with `ethos session start`, from any shell. The session id is
  carried in the `ETHOS_SESSION` environment variable instead of a pointer file.

## Data model

`session.Roster` (`internal/session/session.go`) holds:

| Field | Meaning |
|---|---|
| `session` | Opaque session id |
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

Participant position carries meaning. `Store.Create` collapses root and primary
into one participant when both resolve to the same agent id (a solo session
where the agent is the human), so agent ids stay unique within a roster. The CLI
derives display roles from position: index 0 is `root`, index 1 is `primary`,
and later participants with a parent are `teammate`.

## Session ids

The session id is an opaque token. ethos itself mints 32 hex characters (16
bytes from `crypto/rand`); Claude Code supplies UUIDs; `ETHOS_SESSION` may carry
any sane identifier. Nothing keys on the id's shape, only on its stability for
the life of the session, because the same id names the roster, the audit zone
and the per-session sidecar directories.

Because the id becomes a path component, two checks bound it. Code that builds
paths under `sessions/<id>/` (mission active-mission, dispatch-pending and
delegation-binding sidecars) accepts only ids matching
`^[A-Za-z0-9][A-Za-z0-9._-]{0,199}$`. Writers refuse anything else with
`invalid session id`, readers and clearers treat it as a no-op, and nothing is
created under the global root (`internal/mission/session_id_test.go`). Ids such
as `..`, `a/b`, `_invalid`, `.hidden`, `a b` and `-x` are rejected; harness
UUIDs, 32-hex mints and `a.b_c-d` are accepted. Separately, `ethos session
start` only echoes an id into its `export` line when it matches
`^[A-Za-z0-9._-]+$`, so a hostile `ETHOS_SESSION` cannot inject shell.

## Starting and ending a session explicitly

`ethos session start` (`cmd/ethos/session.go`) is the harness-neutral primitive
(DES-061, `docs/harness-sessions.md`). Typical use from a plain terminal:

```bash
eval "$(ethos session start --persona bwk)"
```

Its sequence:

1. **Validate `--persona`.** The value must be a valid handle (lowercase
   alphanumeric with hyphens) and must load and validate as a real identity,
   before any roster is written. A typo therefore fails instead of minting a
   session whose primary resolves to nothing and silently degrades `whoami` to
   the git or OS identity. Rejected values never reach stdout.
2. **Re-attach if possible.** If `ETHOS_SESSION` already names a loadable
   roster, that session is reported and no second one is minted, so re-running
   in an rc file or subshell is safe. With `--persona`, the persona is
   upsert-joined as a child of the roster's recorded root, unless it is the root
   itself. A not-found id is stale and a fresh session is minted. An existing
   but unparseable roster is a crash artifact that probably holds unsealed audit
   lines, so the command fails and leaves it in place rather than minting over
   it.
3. **Mint and resolve.** The root is the human, resolved through the identity
   chain only (git, then OS user); the ambient session is deliberately skipped
   so starting a session inside a live Claude session does not inherit its
   persona as the root. The primary is `--persona`, else `ETHOS_AGENT_ID`, else
   the repository default agent, else the human.
4. **Create the roster** through `Store.CreateInCheckout`, with repo and host
   resolved the way the hook resolves them. If the repository cannot be
   resolved, the command fails and writes no roster. It writes no current-pointer
   file, because outside Claude Code `ETHOS_SESSION` is the discovery channel.
5. **Print the contract.** Stdout carries only `export ETHOS_SESSION=<id>`
   (plus `export ETHOS_AGENT_ID=<persona>` when `--persona` was given), POSIX
   single-quoted; the human-readable confirmation goes to stderr so `eval`
   captures just the exports. `--json` emits `{"session", "created"}` and
   `agent_id` when a persona was given.

`ethos session end` deletes the roster and is idempotent. It resolves the
session without verifying an env-sourced id, and treats "no session context",
"session could not be identified" and "roster not found" as a no-op with a note.
An unreadable roster is refused and left in place. It removes the Claude PID
current-pointer only when that pointer names the session just ended, so ending a
stale or other session does not sever a live Claude session. It hints
`unset ETHOS_SESSION` only when that variable names the session just ended.

Stale `ETHOS_SESSION` values are not silent: since DES-074 a stale export fails
loudly in commands such as `whoami` instead of falling through to the git or OS
identity.

## Resolving which session a command is in

Session lookup is an ordered chain (`resolveSession` in `cmd/ethos/iam.go` and
`resolve.SessionID`):

```mermaid
flowchart TD
    A["explicit --session or session_id"] -->|"not given"| B["ETHOS_SESSION env"]
    B -->|"empty"| C{"Under Claude Code?"}
    C -->|"no"| E["no session: errNoSession"]
    C -->|"yes"| D["CLAUDE_PID corroborated, read pointer file"]
    D -->|"uncorroborated or unreadable"| F["ErrNoSession: expected but unidentified"]
    D -->|"found"| G["session id"]
    A -->|"given"| H["MatchByPrefix: full id or unique prefix"]
    B -->|"set"| G
```

Caption: session resolution order. An explicit id or `ETHOS_SESSION` bypasses
the process walk entirely.

- An explicit `--session` (or MCP `session_id`) is matched by full id or unique
  prefix with `Store.MatchByPrefix`; zero matches and ambiguous prefixes are
  errors.
- `ETHOS_SESSION` is next. A value of only whitespace counts as unset. Explicit
  beats ambient, so a stale `ETHOS_SESSION` in a nested shell shadows a live
  Claude session; `ethos session show` reveals which session is in effect.
- Otherwise, under Claude Code, the pointer file keyed on the corroborated
  `CLAUDE_PID` is read.
- Otherwise the result depends on the failure kind. Not running under Claude
  Code (`resolve.ErrNotUnderClaudeCode`) is a normal state, and state-writing
  commands report `errNoSession`: ``no active session; run `ethos session start` (or pass --session)``.
  Running under Claude Code with an unidentifiable session
  (`resolve.ErrNoSession`) is returned as-is so callers fail loudly and do not
  substitute another identity source or treat it as nothing to do.

State-writing consumers (`iam`, `mission claim` and `release`, and `session
join` and `leave` when no `--session` is given) use the hard variant, which
also verifies that an env-sourced id names a real roster; otherwise a stale
`ETHOS_SESSION` could stage a phantom mission binding. Inspectors differ:
`ethos session show` prints "No active session." whether none was expected or
one could not be identified, because it attributes nothing. Mission commands
that append logs use a best-effort variant that returns an empty id rather than
failing, which yields the legacy tracked-log behavior outside a session. The
MCP `session` and `iam` tools follow the same chain, with the same
`ethos session start` hint when not under Claude Code, and `iam` keys the
participant on `ETHOS_AGENT_ID` before the Claude PID.

The process walker stays `claude`-only by decision: other harnesses use
`ETHOS_SESSION`, not process-name guessing.

## Commands

| Command | Purpose |
|---|---|
| `ethos session` / `session show [id]` | Print a roster (current session, or by id or prefix); `--json` supported |
| `session list` | One row per roster: short id, participant count, repo, start time; unreadable rosters are warned about and skipped |
| `session start [--persona p]` | Start or re-attach to an explicit session |
| `session end [--session id]` | Tear down a session |
| `session iam <persona>` | Set the persona of the caller's own participant |
| `session join --agent-id ...` | Add a participant (`--persona`, `--parent`, `--agent-type`) |
| `session leave --agent-id ...` | Remove a participant |

`iam` keys the caller's participant on `ETHOS_AGENT_ID` when set (exact, plain
`Join`); otherwise on the Claude PID via `JoinSelf`, which also tolerates a
participant filed under the legacy walk-derived PID so no duplicate is created.
The Claude plugin no longer ships a `plugin/commands/session.md` command file.
The hidden `session create` plumbing verb described in the design document is
also absent from the CLI; `session start`, the SessionStart hook and the store's
`Create` calls are the paths that make rosters.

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
running under Claude Code at all (headless, CI, SDK, plain terminal — no
session expected) and running under Claude Code with an unresolvable session (a
session was expected, so resolution fails loudly). It checks `CLAUDE_PID`,
`CLAUDECODE`, and the process walk.

## Session pointers

The SessionStart hook writes a pointer file
`sessions/current/<claude-pid>` containing the session id. Only the Claude Code
path writes pointers; explicit sessions never do.
`WriteCurrentSession` rejects a blank PID or session id and writes through a
temp file, fsync and rename, so a reader sees either the old or the new id and
never a partial file. `ReadCurrentSession` treats an empty file as an error,
not as "no session", so a crash mid-write cannot make resolution silently fall
through to git or the OS user (DES-074). A reader that races SessionStart and
finds no pointer yet retries briefly; other failures are reported immediately.

## Declaring a persona

`ethos session iam <persona>` sets the persona of the caller's own participant
record; `--persona` on `session start` folds that first declaration into
creation. The SessionStart hook creates the roster with the human as the root
participant and the primary agent, and SubagentStart and SubagentStop add and
remove subagents. See
[Claude Code lifecycle hooks and agent generation](../hooks/claude-code-hooks.md).

## Stale sessions

`Store.Purge` removes rosters whose session has ended. A roster with no
participants is stale. A roster with one participant (a solo session) ages out
after 24 hours. Otherwise the primary agent is participant index 1: a numeric
`agent_id` is stale when that process is no longer alive; a non-numeric one
ages out after 24 hours. Explicit sessions, whose primary is a persona handle,
are therefore reclaimed by the 24 hour TTL; there is no liveness check for
arbitrary harnesses, so `ethos session end` is the way to clean up promptly. A
roster that cannot be read is deleted under its lock. Deletion failures are
reported and returned as refused, not dropped.

`PurgeTombstoned` adds the audit guard. Before removing a stale session bound
to a repository, it checks the session's live audit file. If that file still
holds lines past the sealed watermark, the purge refuses unless forced, and a
forced purge leaves a flagged tombstone so the seal can still find the
session. A session bound to a different repository identity is left for a purge
run in that repository, because its live files are under another checkout. See
[Audit log, sealing and redaction](../audit/audit-log-and-sealing.md).

## Related pages

- [Identities, attributes and resolution](identity-and-resolution.md)
- [Claude Code lifecycle hooks and agent generation](../hooks/claude-code-hooks.md)
- [Audit log, sealing and redaction](../audit/audit-log-and-sealing.md)
