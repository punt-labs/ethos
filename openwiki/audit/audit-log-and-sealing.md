---
type: subsystem
title: Audit log, sealing and redaction
description: How ethos records every tool call into a per-session live audit file, seals live lines into immutable timestamp-named chunks shared with the mission event log, redacts personal data and credentials, and blocks a commit when sealing fails.
tags: [audit, sealing, redaction, hooks, storage, git-hooks]
verified:
  - by: openwiki/0.9.0
    at: 2026-12-28T08:05:38.863Z
sources:
  - id: openwiki-source-70991026f1538e8215a8789e
    resource: repo://docs/development.md
  - id: openwiki-source-689830f6599f2277f60564f3
    resource: repo://internal/audit/names.go
  - id: openwiki-source-09fb820758439d87cd0ef511
    resource: repo://internal/audit/paths.go
  - id: openwiki-source-120abf55b6a9b76b20f40a9c
    resource: repo://internal/audit/seal.go
  - id: openwiki-source-14cd3ee85c313574cdbc620b
    resource: repo://internal/hook/audit_log.go
  - id: openwiki-source-6caca87780222b1dbf71633f
    resource: repo://internal/hook/audit_paths_session_test.go
  - id: openwiki-source-0a8366e69d2a39cbd0f46c1c
    resource: repo://internal/hook/audit_paths.go
  - id: openwiki-source-2a4de7e84322d2e912205a63
    resource: repo://internal/mission/log.go
  - id: openwiki-source-1b12bdfadc53a77fea7a7fec
    resource: repo://internal/redact/redact.go
  - id: openwiki-source-e5431c17ff6d6dbcb3557c88
    resource: repo://plugin/hooks/pre-commit.sh
generated: { by: "openwiki/0.9.0", at: "2026-12-28T08:05:38.863Z" }
---

# Audit log, sealing and redaction

Ethos keeps a per-session trail of tool calls (the audit log) and a per-mission
trail of mission events (the mission event log). Both use one mechanism from
`internal/audit`: append to a machine-local live file, then seal the new lines
into immutable chunk files. The package is line-type-agnostic; it works on raw
JSONL bytes plus a `ts` field, so the session audit (`internal/hook`) and the
mission log (`internal/mission`) share it without importing each other.

## Writing an audit line

The PostToolUse hook (`plugin/hooks/audit-log.sh` → `ethos hook audit-log`)
calls `hook.HandleAuditLog` once per tool call. Audit logging is advisory: it
never blocks the tool call. Every lost entry (unreadable payload, missing
`session_id`, unresolvable path, failed write) is reported on stderr and
returned as an error wrapping `ErrAuditDropped`, which the caller shows in the
session.

Inside a repository the line goes to the machine-local live file
`.punt-labs/local/ethos/sessions/<session-id>.audit.jsonl`, under a
per-session flock beside it. Outside a repository the hook falls back to the
legacy global file `<globalSessionsDir>/<session-id>.audit.jsonl`, so cron jobs
and ad-hoc sessions still record something.

### Session directory resolution

`internal/hook/audit_paths.go` resolves where a session's directory lives and
is shared by the writer and the reader. Every entry point first runs
`mission.CheckSessionID`; a malformed id (`..`, `/abs`, an embedded NUL, `_invalid`,
empty) is refused before any directory is created. The tracked per-session
directory is `.punt-labs/ethos/sessions/<YYYY-MM-DD>-<session-id>/`, where the
date is the UTC session-start date. `findSessionDir` reuses an existing
directory with any date prefix, so a session that crosses midnight keeps
resolving to one place; it matches through `audit.SessionDirMatches`, the same
structural matcher the sealed-tree resolver uses, so an id like `abc` never
collides with `x-abc`. Outside a repository `resolveAuditWritePath` creates the
global sessions directory (mode 0700) and returns
`<globalSessionsDir>/<session-id>.audit.jsonl`.

Building the entry follows a fixed order: extract the raw `tool_input`, rewrite
`$HOME/…` and repository paths to portable tokens, apply the per-tool content
policy (for example outbound email bodies), and only then hash and preview the
result. The hash is over the stored bytes, so the same logical call on two
machines produces the same hash.

### Monotonic timestamps

`audit.AppendMonotonic` gives every line in a live file a strictly increasing
nanosecond timestamp. It truncates a torn (unterminated) tail, recovers the
largest `ts` over complete lines, takes the floor as the larger of that and the
caller's watermark, and allocates `ts = max(now, floor + 1ns)`. It then appends
and fsyncs. If the write is short or the fsync fails after a full write, it
truncates back to the pre-write length and fsyncs the truncate, so a caller
that reports "nothing persisted" is telling the truth and a retry cannot
duplicate the line.

## The line guard and redaction

`internal/lineguard` is the check at the sink of every audit appender, plus the
legacy-line guards used by sealing and quarantine. `internal/redact` holds the
content passes: an email sweep (`[redacted-email]`), a credential sweep
(`[redacted-secret]`), a home-path sweep, and a reflective walker that applies a
string function to every field of a record. Every writer of mission records,
audit lines, ADRs and publication records uses `redact`, so there is one
definition of what counts as an address or a credential.

The identity graph is deliberately not redacted: identities, extensions,
attributes, roles, teams, generated agent files, `.punt-labs/ethos.yaml` and
vendor manifests keep their email addresses, because an identity's email is its
beadle binding. Redaction is a backstop, not a vault: contracts and commands
must not contain credentials in the first place.

The email pattern requires a lettered top-level domain, which keeps short Go
module versions and digests out but still matches `git@github.com`. For values
known to be file paths, `PathEmailPattern` exempts image scale suffixes such as
`icon@2x.png`.

## Chunks and the watermark

A sealed chunk is an immutable file holding a contiguous run of one stream's
lines. Its name encodes the first and last line timestamps as 19-digit
zero-padded Unix nanoseconds, so a directory listing sorts chronologically and
the watermark (the last sealed `ts`) is computable from names alone:

```text
session namespace:  audit-<first>-<last>.jsonl
mission namespace:  log-<session-id>-<first>-<last>.jsonl
```

The mission name carries the sealing session id because every session seals
into one shared per-mission directory. A directory entry is classified as a
valid chunk, a near miss (has the prefix but does not parse — the seal fails
loudly rather than skip it, because skipping would lose its `<last>` from the
watermark), a retired corrupt chunk, a quarantine marker, a stale temp file, or
a held-loss record.

Sealing selects the live lines strictly past the watermark
(`SelectLiveTail`: complete lines only, unparseable lines skipped with a stderr
count) and copies their exact bytes into a temp file, fsyncs, and renames it to
the chunk name (`WriteChunkAtomic`). It refuses to overwrite an existing chunk.
A corrupt chunk is salvaged by ethos on its next run (`audit.SalvageChunk`,
`RecoverHeldQuarantine`); a chunk whose content the redaction check would
change is withheld and its original bytes kept in the local quarantine zone.

## Mission event log writes

`mission.Store.appendEventLocked` redacts each event before writing, so both
the live log and the tracked log are covered. In the two-tree repository
layout every event append, including a sessionless one, goes to the
machine-local per-(mission, session) live log with a monotonic timestamp, so
the tracked tree stays clean between seals. Outside that layout the event is
appended as one JSON line to the mission's `log.jsonl` under the per-mission
flock, and any partial write is truncated back to the pre-write length.
`LoadEvents` unions sealed chunks and live tails for a repository mission,
and for a legacy mission reads the single log with a 16 MiB cap, decoding
each line strictly and reporting undecodable lines as warnings.

## Where sealed history lives

Under the DES-079 storage contract, sealed session and mission chunks are
retained locally under `.punt-labs/local/ethos/trace/` in both record modes.
With `record: full`, the seal additionally publishes eligible per-entry copies
into the checkout's record tree and index; the default `record: blame` performs
no index access. `hook.SealRepo` reports these separately: `SealResult` counts
sessions and lines sealed, chunks staged, rows withheld from publication, rows
published before the current guard existed, and work-tree copies left
unarchived. See [Storage layout and roots](../storage/storage-layout.md).

## The pre-commit seal

When ethos is enabled with project scope, `ethos enable` chains
`plugin/hooks/pre-commit.sh` into the repository's git pre-commit hook. The
shim:

1. Passes the host hook's status through untouched when ethos is opted out
   (`.punt-labs/ethos/opt-out`) or locally disabled, or when ethos is dormant
   in this checkout (no `enabled` marker).
2. Refuses the commit when `.punt-labs`, `.punt-labs/ethos` or an `enabled`
   marker is a dangling link, not a readable directory, or (for a marker) not a
   regular file.
3. Finds the `ethos` binary on `PATH` or at `~/.local/bin/ethos`; if neither
   exists it prints that the audit was not sealed and passes the host status
   through.
4. Runs `ethos hook pre-commit` and blocks the commit with exit 2 if the
   command fails or prints anything on stdout. A binary that predates the
   subcommand is detected by its `--help` and told to upgrade.

The seal itself is fail-closed in the CLI: `ethos audit seal` returns
`failClosed`, which exits 2 after printing its own remedy.

## Legacy audit import

`internal/auditimport` reads the global legacy session audit files written by
ethos v3.0–v3.11, redacts them, and merges them into a repository's local
archive. It is a leaf below `internal/hook` and `internal/autorepair` so the
automatic upgrade can run it from the session-start hook without an import
cycle.

## Reading the trail

`ethos audit show --delegation <id>` reconstructs one delegation's tool-call
trail. Readers union sealed chunks with live lines past the watermark
(`LiveLinesPastWatermark`), verify each chunk's content against its name
(`ReadChunkVerified`), and report recorded gaps from quarantine markers
(`GapMarkers`).

## Related pages

- [Claude Code lifecycle hooks and agent generation](../hooks/claude-code-hooks.md)
- [Storage layout and roots](../storage/storage-layout.md)
- [Automatic storage upgrade](../storage/autorepair.md)
