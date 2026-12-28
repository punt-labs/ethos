---
type: workflow
title: Provenance, publication and export
description: How ethos keeps the link between code lines and the missions and delegations that wrote them across a GitHub squash merge — commit trailers, `mission publish` snapshots and provenance manifests, `provenance message` and `provenance verify` — and how `mission export` and `--full` differ from publication in what they share.
tags: [provenance, publication, squash-merge, trailers, export, blame]
verified:
  - by: openwiki/0.9.0
    at: 2026-12-28T08:05:38.863Z
sources:
  - id: openwiki-source-f5f9e0f70b695c3010a39564
    resource: repo://cmd/ethos/hook.go
  - id: openwiki-source-598758115a0bddf2d313b71a
    resource: repo://cmd/ethos/mission_publish.go
  - id: openwiki-source-21aad5caaa2643beccbae8dd
    resource: repo://cmd/ethos/mission.go
  - id: openwiki-source-52ebe0bda53d807c6e39db7f
    resource: repo://cmd/ethos/provenance.go
  - id: openwiki-source-f5552a0b65c7a70f5387efe8
    resource: repo://internal/mission/publication_snapshot.go
  - id: openwiki-source-95ffbeb11ff9590e2f11be1b
    resource: repo://internal/provenance/provenance.go
  - id: openwiki-source-c4b00c6be3777850c5b0e90a
    resource: repo://internal/provenance/publish.go
  - id: openwiki-source-e15412719b65783aa1e50106
    resource: repo://internal/provenance/verify.go
generated: { by: "openwiki/0.9.0", at: "2026-12-28T08:05:38.863Z" }
---

# Provenance, publication and export

Ethos records which mission and delegation produced each commit so that
`git blame` on a line can be traced back to a mission contract. A squash merge
replaces the branch commits, and local git hooks do not run on GitHub's merge
server. Publication copies the needed records into the branch and writes a
manifest so the association survives the squash. Ethos makes no remote calls;
the operator runs `gh`.

## Commit trailers

When ethos is enabled at project scope, the `commit-msg` git hook calls
`ethos hook commit-trailers` and adds the committing session's mission and
delegation to the commit message as trailers. A trailer records an
association, not authenticated authorship. When a commit has several missions
or delegations, the ambiguity is kept rather than resolved to the first one.

## `ethos mission publish <id>...`

`mission publish` snapshots the selected missions' blame records from the
store and copies them into the checkout and its actual git index:

- each contract with its inline round decisions, all results, delegation
  records and shared corrections;
- the selected rows of `.punt-labs/ethos/missions.jsonl`;
- ADRs linked from the missions, plus any named with `--adr`;
- a provenance manifest under `.punt-labs/ethos/provenance/`.

Forensic trace (prompts, full reflection prose, event logs) is excluded.
Unrelated checkout files and staged changes are left alone. Publication
refuses when a selected target in the checkout diverges, or when the source
and index blobs differ. A failure may leave reported copies in the checkout
but never installs a partial index.

The store-side cut (`SnapshotSelection`) also enforces consistency before
anything is copied:

- Mission IDs must be valid and unique. A mission needing migration (global
  only, legacy flat, or lacking shared round decisions or corrections) is
  fenced from publication.
- Each mission contributes at most one summary row. A terminal mission with
  no row, or any mission with more than one row in `missions.jsonl`, fails
  with "missing or duplicate terminal summary"; a row whose status, close
  time or round count disagrees with the contract also fails. An open mission
  may have no row. When merging into the checkout or index summary, the
  publisher also refuses a selected row that differs from an existing row for
  the same mission, and conflicting duplicates in either file.
- Every selected record is strictly decoded (unknown fields and duplicate
  keys fail) and passed through the typed redactor; merged summary files are
  guarded so unrelated existing rows are never rewritten. The command prints the manifest path,
whether the index was installed, the index durability state, and the copied
files; `--json` gives the same receipt.

`--base` (default `HEAD^`) names the branch base used to collect line
evidence. The manifest (`provenance.Manifest`) holds the branch head, the
base, the missions, the mission–delegation associations, the SHA-256 of each
published record and summary row, and for each changed source file its blob
and line ranges with candidate associations. The evidence for each range
(commit, path, line and trailers) is stored in the manifest itself, so
verification does not need the branch commits to survive.

## Squash merge

1. Commit the publication and push. Review it like any other commit; a source
   change after publication requires publishing again.
2. `ethos provenance message <head>` checks that the commit adds a manifest
   and writes a squash body with an `Ethos-Provenance` trailer naming it.
   It refuses a commit that adds no manifest. Write the body under the store's
   local zone, not the record tree.
3. `gh pr merge <pr> --squash --match-head-commit <head> --body-file <body>`
   merges only if the PR head is the reviewed commit.
4. Fetch the actual merge commit and run `ethos provenance verify <mergeSHA>`.

`provenance verify` reads the `Ethos-Provenance` references from the real
commit message, loads each manifest from that commit, and checks every
recorded record and source blob there. It never reads the current store and
does not need the branch objects. A missing reference, a duplicate reference,
a tampered manifest or an unexpected blob fails verification.

`ethos provenance verify-index <manifest>...` checks manifests in the actual
committing index, including alternate index files. With `--staged` it checks
only manifests added or modified in the index relative to `HEAD`; an ordinary
commit with none makes no provenance claim and passes.

## `ethos mission export`

`mission export <id>` is a simpler copy: it writes the contract and the last
result to `<dir>/<id>.contract.yaml` and `<dir>/<id>.result.yaml` (default
directory `.punt-labs/ethos/missions/` under the repository root). An open
mission without a result exports only the contract, with a warning.

`--full` first seals the mission's unsealed event tail locally, then also
exports retained prompts, accepted reflection detail and mission event chunks
under `<dir>/<id>/`. This shares private history explicitly, whatever the
recording mode. Missing expected detail is reported as incomplete. Session
audits, scratch, agent artifacts and transcripts are never exported. No
export changes the git index; stage files with ordinary `git add`, never a
force-add.

`ethos export <handle> --to soulspec|claude-md` is unrelated: it exports an
identity to another format and drops roles, teams and extensions.

## Related pages

- [Mission contracts and lifecycle](../missions/contracts-and-lifecycle.md)
- [Storage layout](../storage/storage-layout.md)
