---
type: "Reference"
title: "Storage layout and roots"
openwiki_generated: true
verified:
  - by: openwiki/0.9.0
    at: 2026-12-16T13:32:04.349Z
sources:
  - id: openwiki-source-c78ef1ce46b3b20391be0843
    resource: repo://cmd/ethos/roots.go
  - id: openwiki-source-9d79b83567652bb2bc399804
    resource: repo://docs/storage-layout.md
  - id: openwiki-source-e0238011abd612a87fcae6a3
    resource: repo://internal/gitenv/gitenv.go
  - id: openwiki-source-85f5d75e1a94363f57553a8d
    resource: repo://internal/gitenv/index.go
  - id: openwiki-source-042b628752ab2275e244ae1e
    resource: repo://internal/layout/policy.go
  - id: openwiki-source-b8e5a9529362d2f7297aeb1e
    resource: repo://internal/resolve/resolve.go
generated: { by: "claude-code", at: "2026-12-16T13:32:04.349Z" }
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

## Related pages

- [Audit log and sealing](../audit/audit-log-and-sealing.md)
- [Provenance, publication and export](../operations/provenance-and-publication.md)
- [Automatic storage upgrade](autorepair.md)
