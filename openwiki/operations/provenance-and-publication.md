---
type: workflow
title: Provenance, publication and export
description: How ethos keeps the link between code lines and the missions and delegations that wrote them across a GitHub squash merge — commit trailers, `mission publish` snapshots and provenance manifests, `provenance message` and `provenance verify`, the `provenance check` gate on pull requests — and how `mission export` and `--full` differ from publication in what they share.
tags: [provenance, publication, squash-merge, trailers, export, blame, ci]
verified:
  - by: openwiki/0.9.0
    at: 2026-12-28T21:55:43.843Z
sources:
  - id: openwiki-source-32e5121265bda123156aa6a0
    resource: repo://.github/workflows/provenance.yml
  - id: openwiki-source-f5f9e0f70b695c3010a39564
    resource: repo://cmd/ethos/hook.go
  - id: openwiki-source-598758115a0bddf2d313b71a
    resource: repo://cmd/ethos/mission_publish.go
  - id: openwiki-source-21aad5caaa2643beccbae8dd
    resource: repo://cmd/ethos/mission.go
  - id: openwiki-source-52ebe0bda53d807c6e39db7f
    resource: repo://cmd/ethos/provenance.go
  - id: openwiki-source-cc109ed10271952c0760a50d
    resource: repo://internal/provenance/check.go
  - id: openwiki-source-95ffbeb11ff9590e2f11be1b
    resource: repo://internal/provenance/provenance.go
  - id: openwiki-source-e15412719b65783aa1e50106
    resource: repo://internal/provenance/verify.go
generated: { by: "claude-code", at: "2026-12-28T21:55:43.843Z" }
---

# Provenance, publication and export

Ethos records which mission and delegation produced each commit so that
`git blame` on a line can be traced back to a mission contract. A squash merge
replaces the branch commits, and local git hooks do not run on GitHub's merge
server. Publication copies the needed records into the branch and writes a
manifest so the association survives the squash. Ethos makes no remote calls;
the person merging runs `gh`.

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
but never installs a partial index. The command prints the manifest path,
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

## `ethos provenance check --base <ref>`

`provenance check` is the gate that makes publication a condition of merging.
`.github/workflows/provenance.yml` runs it on every pull request to `main`:
it checks out the pull request's head with full history, builds `ethos` from
that head, and runs `ethos provenance check --base origin/<base branch>`.

`Repository.Check` (`internal/provenance/check.go`) lists the paths changed
from the merge base of `<ref>` and `HEAD`. Every path is code except those
under the top-level `.punt-labs/` or `docs/` directories and `*.md` files.
Renames are not detected, so code moved to an exempt name still counts as a
deleted code path. The check passes when one of these holds:

- no code changed;
- the range adds a file under `.punt-labs/ethos/provenance/` and deletes or
  renames none there;
- a commit in the range carries the trailer
  `Ethos-Provenance-Exempt: <reason>`.

Otherwise it exits 1, lists the code paths, and names both fixes. A pass
prints its reason, so an exemption shows in the CI log; `--json` prints the
whole result.

The check refuses, as an error, three inputs that would give a wrong answer:

- a shallow repository, which gives a wrong merge base and hides trailers;
- a base older than history merged into `HEAD`, because the range would then
  count the base branch's own manifests and exemptions (the workflow passes
  the base branch's current tip, not the event's base commit, for this
  reason);
- a branch that merged another unmerged branch.

It checks that a manifest was added, not what the manifest says;
`provenance verify` does that. `Ethos-Provenance-Exempt` is a different
trailer from `Ethos-Provenance`, which `verify` reads as a manifest
reference.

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
