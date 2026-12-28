---
type: subsystem
title: Automatic storage upgrade
description: How ethos converts every older on-disk layout to the current one on its own (DES-084) — the layout stamps, repair locks, the 18 ordered steps, time budgets, repair modes by enablement state, residuals reported by doctor, the one-line notice, and the narrow obsolete-trace deletion package it uses.
tags: [storage, autorepair, migration, des-084, layout-stamp]
verified:
  - by: openwiki/0.9.0
    at: 2026-12-28T08:05:38.863Z
sources:
  - id: openwiki-source-1720fb05f7f3c815eb49fbb8
    resource: repo://cmd/ethos/ensure.go
  - id: openwiki-source-c39e22c056ea1c26b2c319e5
    resource: repo://cmd/ethos/hook_precommit.go
  - id: openwiki-source-f5f9e0f70b695c3010a39564
    resource: repo://cmd/ethos/hook.go
  - id: openwiki-source-f1f1ef886732dc91c0d35d6a
    resource: repo://internal/autorepair/autorepair.go
  - id: openwiki-source-08483f57cea5590c384225e9
    resource: repo://internal/autorepair/bundle_types_test.go
  - id: openwiki-source-cdab568ac7742fd5c96a9faa
    resource: repo://internal/autorepair/engine.go
  - id: openwiki-source-682d95502d5362f28642516f
    resource: repo://internal/autorepair/mode.go
  - id: openwiki-source-de0de68015e46d364d5c8bee
    resource: repo://internal/autorepair/precommit.go
  - id: openwiki-source-deae059c7e37064c15302141
    resource: repo://internal/autorepair/stamp.go
  - id: openwiki-source-e581f4b5ac9c6b57e6ec5f50
    resource: repo://internal/autorepair/step_overlays.go
  - id: openwiki-source-55fd9cfc8b490a59ecbf2109
    resource: repo://internal/autorepair/step_record_tree_trace.go
  - id: openwiki-source-15f28c107c45d571657d8a70
    resource: repo://internal/autorepair/step_round_decisions.go
  - id: openwiki-source-f5a2a22d6d14ce0c12fbd362
    resource: repo://internal/autorepair/step_sessions.go
  - id: openwiki-source-f92e1b6afb6aa308f5938785
    resource: repo://internal/autorepair/types.go
  - id: openwiki-source-6f65977b38bdd4c42c2e183e
    resource: repo://internal/repair/repair.go
generated: { by: "openwiki/0.9.0", at: "2026-12-28T08:05:38.863Z" }
---

# Automatic storage upgrade

Ethos upgrades its own storage; no migration command exists. Every entry point
— CLI commands, hooks, and each MCP tool call — calls `autorepair.Ensure`
(`internal/autorepair`) before reading storage. When something changed it
prints one line:

`ethos: upgraded storage (N items; see ~/.punt-labs/ethos/logs/ethos.log)`

A repair step failure is logged and retried on a later run; it is never
returned to the command that triggered it. The one exception is the
pre-commit unstaging of `.punt-labs/local/` described below: a git failure
there blocks the commit, because a local path left in the index would be
committed.

## Layout stamps

A stamp file `layout.yaml` records that a store was converted to a layout:

- the global store: `~/.punt-labs/ethos/layout.yaml`;
- a repository: `S/.punt-labs/local/ethos/layout.yaml`, in the local zone of
  the shared store root, with a separate personal stamp for a checkout that
  ethos repairs in personal mode.

`LayoutVersion` (currently 6) names the layout the binary writes, independent
of the release number. It increases when a step is renamed or split. When
both stamps are current, `Ensure` costs two stats and two small reads. A
missing or older stamp runs every step in order. Stamps are written
atomically, and only when no step deferred.

## Steps

Each step has a stable name, a scope (global, repository, or both) and a
`Run` function that must be idempotent by observed state. `StepOrder` fixes
the order:

1. `global-missions`
2. `global-audit`
3. `round-decisions`
4. `scrub-records`
5. `record-tree-trace`
6. `live-tails`
7. `corrupt-chunks`
8. `overlays`
9. `untrack-local`
10. `gitignore`
11. `config-file`
12. `repo-adrs`
13. `voice-field`
14. `bead-alias`
15. `leftovers`
16. `hook-sections`
17. `sessions`
18. `gitignore-rewrite` (always last)

A step registered but not in this list fails a test. A name in the list with
no registered step counts as deferred, so a binary missing a step never
stamps a store current.

Repository steps run only when a repository was located cleanly and has used
ethos. Steps get the store root and checkout root only through accessors that
fail when the repository pass is inactive.

### Mission and trace steps

Three steps interact with mission authority and local-zone data, and they
share a mission type store (`missionTypes` in `internal/autorepair/types.go`).
That store resolves the active bundle from the repository config, so a mission
whose type exists only in an active bundle (for example a bundle `review`
archetype that allows an empty write set) is read under the type it was
created with rather than refused by the built-in type. A bundle resolution
failure surfaces as an error from the step, not a silent fallback.

- **`round-decisions`** (step 3) gives each repository mission written before
  v4.21.0 its shared round decisions and corrections authority, imported from
  its own complete legacy evidence (DES-079). `Items` counts missions
  imported. Each mission is upgraded under a non-blocking record lock: a busy
  lock defers the step. A mission whose crossed-round history is incomplete,
  damaged or refused by redaction is left untouched, stays fenced from
  lifecycle writes and becomes a residual; nothing is fabricated for it. The
  residual is `settled` when the history itself is the final verdict, and
  `actionable` (naming the file that must become readable, valid or
  writable) for an I/O failure, an undecodable contract, damaged
  reflections or corrupt corrections.
- **`record-tree-trace`** (step 5) moves trace that older releases wrote into
  the shared record tree (frozen audit and log files, sealed chunks,
  delegation prompts, diagnostic `.corrupt` and `.quarantine` files, and
  per-mission `reflections.yaml`) into the local archive as redacted copies,
  then deletes the record-tree original. `repair.Inventory` decides what is
  obsolete; explicit exports, full-mode publications and agent artifacts are
  never listed. Each original is deleted only when all of these hold: the
  lock a current writer takes for the same data is acquired (the
  mission-state lock, or the audit stream lock for session data; a busy lock
  defers), the bytes still hash to the inventory digest, the content is valid
  UTF-8, and the archived copy has been read back byte-equal. An archive
  destination that already holds different content is a collision and the
  original stays. Anything left in place becomes an actionable residual.
  Every JSONL line passes through the same line guard the seal and quarantine
  paths use, and a sealed chunk must still decode strictly afterwards. A
  prompt is archived with its consent record first and is never published.
- **`reflections.yaml` handling** inside `record-tree-trace` depends on
  `round-decisions`. Until the contract has `round_decisions`, the aggregate is
  the mission's only round authority and stays, reported as a residual that
  names `round-decisions`. Afterwards each round becomes a local envelope that
  joins the contract's decision, and the aggregate is deleted. A current
  publication (a decision a live reflect allocated, or an envelope a live
  reflect wrote) is kept with no item, residual or log line;
  `repair.ClassifyReflections` makes that call, so a full-mode repository's
  published history is never removed by a repair or a mode switch.
- **`overlays`** (step 8) moves repository identity overlays from their
  pre-DES-079 location beside the identity into the local zone. Because that
  places credentials in the local zone, the step first proves in the same pass
  that git ignores the zone; otherwise legacy overlays stay and an actionable
  residual "clears once git ignores `.punt-labs/local/`". A destination that
  already exists wins every key both copies hold; keys only the old copy holds
  are merged into it before the old copy is deleted. An overlay that the index
  or HEAD tracks is part of the shared tree and is left and reported, not moved
  or deleted. In personal mode a tracked legacy source is also left alone; in
  full mode the shared record is the pass's to change, so only a tracked
  local-zone destination blocks. Only paths and key names are logged, never
  values. A publication (durability) error after a change applied is not
  treated as a failure.

## Locks and budgets

`Ensure` holds a per-user global repair lock under `~/.punt-labs/ethos/locks/`
and a repository repair lock, waiting up to 2 seconds for each. A busy lock
defers the work to the next run. Each step has a 5-second budget and the whole
pass 30 seconds. A step that exceeds its budget is abandoned: its result is
discarded, the stamp is withheld, no later step runs in that pass, and the
locks are held until its goroutine returns or the pass budget ends.

`ethos doctor` calls `EnsureUnbounded`, which has no budgets and re-runs the
steps that own actionable residuals, so one `doctor` run finishes a large
conversion.

Two hooks run a small pass on every event, without reading stamps:

- **Session start** calls `autorepair.SessionStart` after taking the global
  repair lock without waiting; a busy lock skips the pass. It runs the
  `sessions` step, then `corrupt-chunks` when a repository is located.
  Session start combines this count with the `Ensure` count into one notice
  line in its JSON output.
- **Pre-commit** calls `autorepair.PreCommit`, which takes no repair lock. It
  first removes every path under `.punt-labs/local/` from the committing
  index (the files stay on disk), then runs `live-tails` and `hook-sections`.
  `untrack-local` is not run at commit time, because its record-tree
  deletions would ride along in the user's commit.

`CheapPass`, a general entry for running named steps, exists but has no
production caller; its doc comment still names the hooks above.

## Repair modes

`RepairModeFor` decides how much of the repository pass a checkout gets, and
both the command gate and `doctor` use it:

| Enablement | Mode | Effect |
|---|---|---|
| project marker | full | all steps |
| personal marker only | personal | local zone excluded through `.git/info/exclude`; no tracked file written |
| opted out, locally disabled, or unreadable state | off | no repository write; global pass only |
| no marker, but `.gitignore` holds the old ethos block | full | the old block is converted |
| no marker otherwise | off | global pass only |

The MCP server runs no repair at all where ethos is off.

## Outcomes and residuals

A step returns the number of conversions, whether it deferred, and residuals:
conditions it cannot convert. A residual is `settled` (a final, correct state)
or `actionable`, with an action a person can take. Residuals are recorded in
the stamp so they are not retried on every run, and `ethos doctor` shows
actionable ones in its Storage row. Every file a step changes, moves or
deletes is logged through the prose redactor, without file contents.

## What it never touches

Shared identities, contracts, results, corrections, provenance and ADRs,
private credentials, configuration, global data and agent-owned files are
never moved or deleted. Ethos makes no commit. The one index change it makes
is to remove tracked machine-local files (the local zone and obsolete trace)
from the git index while leaving them on disk.

`internal/repair` is the narrow deleter the `record-tree-trace` and
`untrack-local` steps use. It inventories a bounded set of obsolete trace
files in the record tree with each file's SHA-256, and under its lock deletes
a file only when its digest still matches, so a file that changed since the
inventory is never removed. It never migrates data or changes mission
authority.

## Related pages

- [Storage layout](storage-layout.md)
