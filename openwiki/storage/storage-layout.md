---
type: "Reference"
title: "Storage layout and roots"
description: "On-disk layout of the repository record tree, local zone and global stores: roots S and C, recording modes, locks, mission paths, private overlay relocation, git environment and acceptance cases."
tags: [storage, layout, roots, overlays, recording-mode, locks]
openwiki_generated: true
verified:
  - by: openwiki/0.9.0
    at: 2026-12-28T08:05:38.863Z
sources:
  - id: openwiki-source-c78ef1ce46b3b20391be0843
    resource: repo://cmd/ethos/roots.go
  - id: openwiki-source-9d79b83567652bb2bc399804
    resource: repo://docs/storage-layout.md
  - id: openwiki-source-e581f4b5ac9c6b57e6ec5f50
    resource: repo://internal/autorepair/step_overlays.go
  - id: openwiki-source-e0238011abd612a87fcae6a3
    resource: repo://internal/gitenv/gitenv.go
  - id: openwiki-source-85f5d75e1a94363f57553a8d
    resource: repo://internal/gitenv/index.go
  - id: openwiki-source-a08014527a1db807bd36fb6a
    resource: repo://internal/identity/overlay_relocate.go
  - id: openwiki-source-042b628752ab2275e244ae1e
    resource: repo://internal/layout/policy.go
  - id: openwiki-source-ae38d3f05ecf27ab90847282
    resource: repo://internal/mission/paths.go
  - id: openwiki-source-b8e5a9529362d2f7297aeb1e
    resource: repo://internal/resolve/resolve.go
  - id: openwiki-source-5b4255ae48fa081dca945811
    resource: repo://scripts/storage_acceptance.py
generated: { by: "openwiki/0.9.0", at: "2026-12-28T08:05:38.863Z" }
---


# Storage layout and roots

The normative contract is `docs/storage-layout.md`. This page explains how the
code implements its main rules.

## Two roots: S and C

- **S, the store root.** Found from git's common directory, so every linked
  worktree of one repository shares the same S. In an ordinary checkout S is
  the checkout itself.
- **C, the checkout root.** The checkout that invoked the command or is making
  the commit.

`resolve.Roots()` locates both once per command. It runs
`git rev-parse --show-toplevel --absolute-git-dir --git-common-dir` and derives
S from the common directory. A git too old to answer with three paths falls
back to a manual walk with a warning. A damaged `.git` that git passed over is
an error; the repository around it never answers in its place.

The CLI calls this once in the root `PersistentPreRunE` (`cmd/ethos/roots.go`),
and every store the command builds reads that one result. A failed lookup is
stored as an error, not as an empty path. Store commands are refused when the
lookup failed. Two command classes run without a repository store:
commands that use only global stores, and commands that report or repair the
failure themselves (`doctor`, `serve`, `enable`, `disable`, `setup`, `seed`,
hooks and `audit`).

Consequence in a linked worktree: missions dispatched there write their
contract and logs into S, the main checkout. The feature branch in C receives
them only through `ethos mission publish`. See
[Provenance, publication and export](../operations/provenance-and-publication.md).

## Record tree and local zone

`layout.Policy` is an immutable snapshot of S, C and the recording mode. It
does no discovery or filesystem reads. Its path methods:

| Method | Path | Contents |
|---|---|---|
| `RecordRoot` | `S/.punt-labs/ethos/` | identities, attributes, roles, teams, mission contracts, results, delegation records, corrections, `missions.jsonl`, ADRs. Intended for git. |
| `LocalRoot` | `S/.punt-labs/local/ethos/` | live logs, retained trace, overlays, locks, receipts, scratch, staging. Never published. |
| `TraceArchiveRoot` | `S/.punt-labs/local/ethos/trace/` | retained prompts, reflections and sealed chunks, in both modes. |
| `TempDir` | `S/.punt-labs/local/ethos/tmp/` | staging files for atomic writes. |
| `CheckoutRecordRoot` | `C/.punt-labs/ethos/` | publication destination only. |

The local zone is excluded from git by one `.gitignore` rule,
`.punt-labs/local/`, written at enable or setup. A personal-scope checkout
uses `.git/info/exclude` instead. Ethos never adds ignore exceptions inside the
record tree; a writer that targets the wrong tree is fixed instead.

Global data (session rosters, ID counters, delegation locks, global
identities and seeded content) stays under `~/.punt-labs/ethos/`.

## Recording modes

`record` in `S/.punt-labs/ethos.yaml` is `blame` (the default when omitted) or
`full`. Any other value fails the request visibly. The value is read once per
request and carried in the `Policy`, including for each MCP call.

- **blame:** trace is kept only in the local zone. Sealing does not touch the
  git index.
- **full:** the same local trace is kept, and eligible prompts, reflections,
  mission chunks and sealed session audit chunks are also copied into C.

Eligibility is recorded per entry when it is written. Switching modes changes
only future entries. It does not publish older private entries and does not
remove published ones.

## Atomic writes and locks

Writes stage a file in the local zone, sync it and rename it into place. A
cross-device rename (`EXDEV`) fails and leaves the old file intact. No
fallback stages a file next to the target or copies over it.

`Policy.LockPath(domain, key)` returns
`S/.punt-labs/local/ethos/locks/<domain>/<sha256(key)>.lock`. The domain is a
lower-case slug and the key is hashed, so the path cannot escape the lock
directory. The recording mode and checkout do not affect lock identity, so
two worktrees contend for the same lock. Shared host files such as
`CLAUDE.md` use a separate `.<name>.punt-import.lock` beside the file, which
every Punt Labs tool takes.

## Mission paths and layers

`internal/mission/paths.go` builds the per-mission paths. `RepoStatePath(repoRoot, ...)`
joins `.punt-labs/ethos` onto a repository root; `EthosRepoStateRoot` names that
suffix. A mission lives in exactly one layer:

- **Repository layer** (two-tree storage with a repo root): `<repo>/.punt-labs/ethos/missions/<id>/`
  holding `contract.yaml`, `results.yaml` and the other per-mission files. All new
  missions are written here.
- **Global layer** (legacy): `<root>/missions/<id>.yaml` and siblings. It is read
  as a fallback and operated on in place, never silently migrated.

`resolveLayer` checks the repository layer first, then the global one, and
returns "not found" when neither has a contract.

Guards in the same file keep paths inside the store:

- Mission IDs must match `m-YYYY-MM-DD-NNN`. A delegation ID must be one plain
  component (`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`). A session ID used as a path
  component must start with a letter or digit and contain no separator. A
  malformed ID yields the placeholder segment `_invalid` in a path builder that
  cannot return an error, and writers refuse the ID before touching disk.
- Loaders, lock acquirers and writers refuse symlinks at mission, delegation and
  artifact paths (`refusing to follow symlink`). For repository records the
  check walks every existing ancestor from the filesystem root, so a dangling
  or ancestor redirect is caught. It is a placement check for cooperative
  paths, not protection against concurrent replacement.
- A repository record path must lie inside the named repository's
  `.punt-labs/ethos` tree; a root is never rediscovered from a redirected target.

## Private identity overlays

A repository identity's private extension overlay lives in the local zone, not
beside the identity. `Policy.LocalExtensionPath` maps handle and namespace to
`S/.punt-labs/local/ethos/identities/<handle>.ext/<ns>.local.yaml`; the base
extension stays in the source layer. Handle and namespace must be lower-case
slugs, and the namespace must start with a letter.

Overlays written before this layout sat at
`S/.punt-labs/ethos/identities/<handle>.ext/<ns>.local.yaml`.
`identity.Store.RelocateLegacyOverlays` moves them; the `overlays` step of the
automatic upgrade ([Automatic storage upgrade](autorepair.md)) calls it. It does
nothing outside a repository store.

| Local destination | Outcome |
|---|---|
| Absent | Legacy file is renamed to the local path (bytes kept), set to mode `0600`, and both directory entries are confirmed. |
| Present, parses, holds no keys | Legacy file replaces it (`Replaced`). |
| Present and parses | Keys only the legacy copy holds are merged in (the local value wins any shared key), the result is re-encoded (comments and key order are lost), and only after the local copy is confirmed durable is the legacy copy deleted (`Kept`). |
| Either copy unparseable; a merged key or value invalid for an extension; union above `MaxKeysPerNS`; symlinked path; durability unconfirmed | Both files stay and the pair is reported as a residual. The step retries on a later run. |

Other mechanics:

- Each handle is processed under its identity lock via a try-lock. A handle whose
  lock is held elsewhere is skipped and reported as `busy`, which defers the step.
- The merged identity is never read or written, and diagnostics carry paths and
  key names, never values.
- The move puts credentials in the local zone, so the step first proves git
  ignores `.punt-labs/local/` and leaves legacy overlays in place otherwise.
- `LeaveLegacyOverlaysWhere` lets a personal-scope pass skip files git tracks. It
  guards the local destination always and, for a personal checkout, the legacy
  source too, reporting them instead of moving them.
- If the rename or removal applied but only its durability is unconfirmed, the
  change counts as applied and the step does not fail.

## Git environment wrapper

`internal/gitenv` runs every git command whose output ethos parses:

- Each command has a 10-second bound. A git that has not answered is killed
  and reported as `ErrTimeout`; some layouts, such as a FIFO commondir, make
  git block forever.
- `Parsed()` removes repository-local variables (`GIT_DIR`, `GIT_WORK_TREE`,
  `GIT_INDEX_FILE`, `GIT_COMMON_DIR` and others), removes `GIT_TRACE*`, and
  sets `LC_ALL=C`. Without this, a pre-commit hook's exported `GIT_DIR` would
  make git answer for the wrong repository, and translated messages would not
  match the English text ethos checks for.
- `ActualIndexEnv()` keeps `GIT_INDEX_FILE` so publication and index
  verification act on the index git is actually committing, including an
  alternate index.
- `Inherited()` keeps the full environment except locale, for the seal inside
  a pre-commit hook.

## Acceptance

`make check` includes `check-storage`, which runs `scripts/storage_acceptance.py`
against the built CLI, hook wrappers, MCP server and installed git hooks in
scratch repositories. Its `CASES` are `default_seal`, `modes`, `audit_recovery`,
`lifecycle`, `required_event_failure`, `worktree_retention`, `full_export`,
`publish_squash`, `mcp_modes` and `upgrade`, and a run fails unless every case
passes. The script does not inject crashes, fsync failures or `EXDEV`; Go tests
cover those boundaries. `worktree_retention` shows that removing a linked
checkout leaves sealed audit, the unsealed tail and reflections readable from S.
`upgrade` runs every released layout in the committed corpus through the
automatic upgrade.

## Related pages

- [Identity and resolution](../concepts/identity-and-resolution.md)
- [Layered stores, bundles and vendor](../concepts/layered-stores-bundles-vendor.md)

- [Audit log and sealing](../audit/audit-log-and-sealing.md)
- [Provenance, publication and export](../operations/provenance-and-publication.md)
- [Automatic storage upgrade](autorepair.md)
