---
type: concept
title: Mission contracts and lifecycle
description: The mission contract that pins leader, worker, evaluator, write set, success criteria and round budget for one delegated unit of work; its 21 validation rules, storage layout, results, reflections and round decisions, and the guards on advance, close and abandon, with the Z specification that models them.
tags: [mission, contract, lifecycle, results, reflections, abandon, z-spec]
verified:
  - by: openwiki/0.9.0
    at: 2026-12-28T08:05:38.863Z
sources:
  - id: openwiki-source-f322ddb1aa3530420a0824e7
    resource: repo://docs/spec-mission-lifecycle.tex
  - id: openwiki-source-4ecf76922515c67f39cd1606
    resource: repo://internal/mission/mission.go
  - id: openwiki-source-869085f10872bb3e33fbb718
    resource: repo://internal/mission/mutation_outcome.go
  - id: openwiki-source-ae38d3f05ecf27ab90847282
    resource: repo://internal/mission/paths.go
  - id: openwiki-source-04d05abf68fced19c88b80d6
    resource: repo://internal/mission/reflection.go
  - id: openwiki-source-5f725d9d8961ebc90d66e314
    resource: repo://internal/mission/result.go
  - id: openwiki-source-1939d6891d70969af3389a50
    resource: repo://internal/mission/store.go
  - id: openwiki-source-d43836e6c22007a9e8ed3a91
    resource: repo://internal/mission/validate.go
generated: { by: "openwiki/0.9.0", at: "2026-12-28T08:05:38.863Z" }
---

# Mission contracts and lifecycle

A mission is one delegated unit of work. Its contract
(`internal/mission/mission.go`) is the trust boundary: it is validated when
parsed and on every load, stored under a per-mission lock, and every change
appends an event to an append-only log. `ethos mission dispatch` or
`mission create` writes the contract; a separate agent spawn does the work.

## Contract fields

| Field | Meaning |
|---|---|
| `mission_id` | `m-YYYY-MM-DD-NNN` |
| `status` | `open`, `closed`, `failed`, `escalated` or `abandoned` |
| `leader`, `worker` | identity handles |
| `evaluator` | handle, `pinned_at`, and a sha256 `hash` of the evaluator's personality, writing style, talents and role, set at creation |
| `inputs` | `ticket`, `files` the worker must read, `references` it may read, optional `trigger` |
| `write_set` | repository-relative paths the worker may change |
| `extract_into` | directories where the worker may create new files but not modify existing ones (DES-052) |
| `tools` | tools the worker may use |
| `success_criteria` | at least one non-empty criterion |
| `budget` | `rounds` (1–10), `reflection_after_each`, and optional `minutes`, an advisory time box that is shown but never enforced |
| `current_round` | 1-based round the worker is in |
| `round_decisions` | the accepted decision for each round; shared workflow authority |
| `pipeline`, `depends_on` | pipeline grouping and ordering; `depends_on` is advisory and not enforced by the store |
| `preconditions`, `strict_preconditions` | files that must have been read before a non-Read tool call (DES-054); unevaluable predicates block by default |
| `delegations` | spawn patterns whose child agents inherit this contract |
| `write_set_released_at` | set by force-release so the write set stops blocking new missions while staying on record |

## Validation

`Contract.Validate` applies 21 numbered rules on create, update and every
read. Before the numbered rules it validates the inline `round_decisions`
block, a check the code comment's count of 21 does not include. Among them: the ID pattern; the status set; `closed_at` empty exactly
when the status is `open`; non-empty leader, worker and evaluator without
control characters; a non-empty write set whose entries are relative, have no
`..` segment and no control characters; `budget.rounds` in 1–10;
`budget.minutes` positive when set; `current_round` in 1–`budget.rounds`;
`depends_on` entries must be well-formed mission IDs other than the mission
itself (their status is never checked); `extract_into` entries must be
directories, not files with code extensions; preconditions need a message;
spawn patterns must compile as anchored regular expressions;
`write_set_released_at` must be RFC3339 when set. An archetype may
allow an empty write set. Validation does not check that handles name real
identities.

## Storage

In a repository, each mission has a directory
`.punt-labs/ethos/missions/<id>/` with `contract.yaml`, `results.yaml`,
`reflections.yaml`, `corrections.yaml` and a `delegations/` directory. The
blame records selected for git are described in
[Storage layout](../storage/storage-layout.md); the live event log is local.
A legacy single-root layout under the global store
(`missions/<id>.yaml`, `<id>.jsonl`, `<id>.results.yaml`,
`<id>.reflections.yaml`) is still read. The store resolves a mission
repository-first, then globally, and operates on a legacy mission in place
rather than migrating it; new missions are written to the repository tree
when the store is in repository (two-tree) mode with a repository root, and
to the global tree otherwise.

Every mutation holds the per-mission lock and writes through a temp file and
rename. A mutation that writes the contract then fails to append its required
event restores the previous contract bytes, so the on-disk state is unchanged.
Lock order when nested: global mission create lock, repository mission create
lock, per-mission lock, per-delegation lock, per-session lock.

Mutations return a `MutationOutcome` whose warnings are advisory: they never
revoke accepted authority and never report an unaccepted write as installed.

## Results and reflections

A worker submits a result for the current round (`mission result`). A result
has the round, author, a `verdict` (`pass`, `fail` or `escalate`), a
confidence in [0, 1], `files_changed` (each path must be inside the write
set), at least one `evidence` check with a status, optional open questions and
prose. A result for any round other than the current one is refused.

The leader records a reflection after each round (`mission reflect`): whether
the work is converging, at least one signal, a `recommendation` (`continue`,
`advance`, `pivot`, `stop` or `escalate`) and a reason. The accepted decision
is written inline into the contract's `round_decisions`; the full reflection
prose stays in the local trace. Reads distinguish a decision submitted with
detail unavailable here from one never submitted.

## Guards

- **Advance** (`mission advance`) refuses when the mission is not open, the
  current round has no reflection, the reflection recommended `stop` or
  `escalate` (the refusal quotes the leader's reason), or the next round would
  exceed `budget.rounds`. On success it increments `current_round` and logs
  `round_advanced`.
- **Close** (`mission close`) moves an open mission to `closed`, `failed` or
  `escalated` only when a result exists for the current round. The gate is in
  the store, so neither the CLI nor MCP can bypass it, and it has no override.
- **Abandon** (`mission abandon --reason`) retires a mission no work was done
  against. It refuses when any blocking delegation record or any result for
  any round exists. A delegation with `verdict: aborted` (refused before its
  worker ran) never blocks. A delegation proven to be a dispatch-sidecar
  misattribution can be excluded with `--disclaim <delegation-id>` (DES-076).
  `abandoned` is distinct from the other terminal states so a reader can tell
  a mission that produced a verdict from one that never started. Abandoning a
  mission frees its write set for new missions at once, because write-set
  conflict checks consider only open missions.

## Formal specification

`docs/spec-mission-lifecycle.tex` is a Z specification of one mission's
lifecycle: the status and recommendation free types, the state and
shared-authority relation, and the operations Delegate, DelegateAborted,
DisclaimDelegation, SubmitResult, Reflect, AdvanceRound, Close, Abandon and
Idle, plus decision preparation and acceptance, theorems, and a historical
model of the abandon regression it caught. A change to status values,
recommendation values, or the guards on these operations must amend the
specification in the same PR.

## Related pages

- [Pipelines, archetypes and templates](pipelines-and-archetypes.md)
- [Write-set and verifier enforcement](write-set-and-verifier-enforcement.md)
- [Provenance and publication](../operations/provenance-and-publication.md)
