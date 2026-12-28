---
type: concept
title: Write-set and verifier enforcement
description: How a mission's write set is enforced — create-time conflict admission and archetype constraints, the sink guard on mission-tree writes, the PreToolUse hook (Agent-spawn dispatch and inheritance, delegation depth, preconditions, the verifier file allowlist) — what is not enforced, and the MCP tool classification shared by the runtime deny and the build-time role-grant check (DES-069).
tags: [mission, write-set, verifier, pretooluse, mcpclass, conflict, guard, des-069, des-054]
verified:
  - by: openwiki/0.9.0
    at: 2026-12-28T08:05:38.863Z
sources:
  - id: openwiki-source-c26f7863a139cbc7a08f32a0
    resource: repo://cmd/validate-content/mcp_classification.go
  - id: openwiki-source-cc7175a0c3a0d5f1359efcc1
    resource: repo://docs/workflow.md
  - id: openwiki-source-5b5a43e2f46167e742830fd6
    resource: repo://internal/hook/pretooluse_dispatch.go
  - id: openwiki-source-d8a5667e4f8a9eac5bf5be6b
    resource: repo://internal/hook/pretooluse_inherit.go
  - id: openwiki-source-676e56e9939b751ced597705
    resource: repo://internal/hook/pretooluse.go
  - id: openwiki-source-b606110300f7102d8eb7dcf7
    resource: repo://internal/hook/subagent_start.go
  - id: openwiki-source-337cc2e642fcd0d487a1c901
    resource: repo://internal/mcpclass/mcpclass.go
  - id: openwiki-source-9d839ae0924257390b8e498a
    resource: repo://internal/mission/archetype_enforce.go
  - id: openwiki-source-03716da408747ef44e0257d2
    resource: repo://internal/mission/conflict.go
  - id: openwiki-source-e55949c16525eaa1d839ce88
    resource: repo://internal/mission/delegation.go
  - id: openwiki-source-281901538d39d1b9906d2dfa
    resource: repo://internal/mission/guard.go
  - id: openwiki-source-2a4de7e84322d2e912205a63
    resource: repo://internal/mission/log.go
  - id: openwiki-source-1939d6891d70969af3389a50
    resource: repo://internal/mission/store.go
generated: { by: "openwiki/0.9.0", at: "2026-12-28T08:05:38.863Z" }
---

# Write-set and verifier enforcement

A mission's `write_set` is enforced mechanically in two places. At **create
time** it is checked against other open missions and the archetype. At
**runtime** it is enforced only for **verifier** spawns (an evaluator
reviewing a mission), and only for the `Write` and `Edit` tools. It is not a
sandbox. A worker's writes, any `Bash` command, and the write methods of most
MCP tools are outside the mechanical runtime check. For a worker, the write
set is a contract term that the reviewer checks in the diff (DES-069). Scope
`Bash` and MCP grants on that basis.

All runtime checks run in the PreToolUse hook (`internal/hook/pretooluse.go`).
The hook can only deny. It never emits "allow", because in Claude Code "allow"
approves a call past the user's own permission rules (DES-074).

## Create-time admission

`Store.Create` in `internal/mission` validates a staged contract before it is
written. Three checks concern the write set.

### Archetype constraints

`enforceArchetypeConstraints` (`archetype_enforce.go`) runs after base
validation and applies the contract's archetype:

- **`write_set_constraints`:** every non-directory `write_set` entry must match
  at least one pattern. A pattern matches the entry's base name with
  `filepath.Match` (for `*_test.go`, `*.md`) or, for `dir/**`, the full-path
  prefix. Directory entries (trailing slash) are exempt as scope markers.
- **`extract_into_constraints`:** the same matching applies to every
  `extract_into` entry, with one trailing slash trimmed first. No constraints
  means any entry is accepted.
- **`required_fields`:** `context`, `inputs.files`, `inputs.ticket` and
  `success_criteria` must be non-empty; an unknown field name in the archetype
  is an error.
- **`require_delegated_worker`:** the leader must differ from the worker for
  code archetypes, complementing the worker ≠ evaluator rule.

A malformed constraint pattern is an error, so archetype configuration bugs
surface at create time.

### Cross-mission write-set conflicts

`checkAdmission` runs under the directory-level create lock, so the scan and
the write are atomic with respect to concurrent creates. `checkWriteSetConflicts`
collects the other **open** missions and calls `findWriteSetConflicts`. It
skips:

- the mission itself,
- missions whose write-set claim was explicitly released
  (`WriteSetReleasedAt`),
- missions in the same `pipeline`, where overlap between stages is expected.

A mission that fails to load is skipped with a stderr warning, unless a claim
can still be read from it, in which case its write set is counted anyway.

The relation follows DES-052 over three entry kinds: `ws-file`, `ws-dir`
(trailing slash) and `ei-dir` (`extract_into`).

| New × existing | Conflict when |
|---|---|
| file × file | paths overlap |
| file × dir (`write_set` or `extract_into`) | the dir is a prefix of the file |
| dir × dir, `write_set` dir × `extract_into` dir | paths overlap |
| `extract_into` × `extract_into` | never |

Overlap is a segment-prefix comparison after normalization (trim whitespace
and trailing slashes, `\` to `/`, drop `.` and empty segments). It is
case-sensitive. A glob entry is compared by the literal prefix before its first
glob segment, and a first-segment glob overlaps everything. Truncation can only
turn a non-conflict into a conflict, so admission refuses more, never less.

Each blocker yields one error line naming the existing mission, its worker, and
which field (`write_set`, `extract_into`, or both) the overlapping paths came
from. `WriteSetsConflict` exposes the same relation as a yes/no for advisory
checks.

### Containment

`mission.PathContainedBy` is the directional counterpart: the entry's segments
must match a prefix of the file's. `*` and `?` match within a segment and `**`
matches any number of segments. A file that climbs out with `..` is inside
nothing. File and entry must agree on absoluteness, including Windows
drive-letter and UNC forms, so a relative glob never admits an absolute target.
A parent of a declared file is not contained, which is what rejects a result
claiming `cmd` against an entry `cmd/ethos/serve.go`.

The result-containment check and the PreToolUse verifier allowlist both use this
one function so they cannot drift.

## Sink guard on mission-tree writes

Every writer under the mission tree (contracts, results, reflections,
delegation records and prompts, event logs, trace exports, migrations) passes
its bytes through `guardWrite` (`guard.go`) and writes the returned bytes, not
the originals. The guard refuses content that names a home directory
(`LeakRule`; repo-relative values in path-tagged fields are judged only against
this machine's own home). When the home directory cannot be resolved, every
absolute path is refused.

`.yaml`, `.yml`, `.json` and `.jsonl` files are checked for valid UTF-8 and
unpaired surrogate escapes, decoded into their record type, checked key by key
and value by value, and re-encoded. Only the re-encoded bytes reach disk, so
comments, anchors, aliases, tags and byte-order marks cannot carry unchecked
content. Multi-document streams and empty records in results or reflections
lists are refused, as is a file that cannot be decoded. Other files are checked
as text and written unchanged. Refusals wrap `ErrGuardRefused`, name the file's
base name and the place, and never quote the value. `CheckBytes` runs the guard
without writing.

## Order of PreToolUse checks

`routePreToolUse` handles one tool call:

1. **Agent spawns** go to `dispatchAgent`, which attaches the spawn to a
   mission and enforces the delegation-depth limit.
2. **Preconditions.** When a mission is active (`MISSION_ID`), the contract's
   preconditions must hold before any non-read tool call; Read, Grep and
   Glob are skipped.
3. **Verifier allowlist.** When `ETHOS_VERIFIER_ALLOWLIST` is unset, the call
   passes. Otherwise in-repository MCP writes are denied, and `Write` or
   `Edit` must target a path on the allowlist.

## Agent-spawn dispatch (DES-054)

`dispatchAgent` decides which mission, if any, a new subagent works for:

- **Tier B, explicit:** `MISSION_ID` is set. The hook loads the contract,
  allocates a delegation ID, and passes `DELEGATION_ID`, `MISSION_ID` and
  `PARENT_SESSION_ID` to the child. A `MISSION_ID` whose contract cannot be
  loaded blocks the spawn with a reason.
- **Tier B, inherited:** `MISSION_ID` is unset but `PARENT_DELEGATION_ID` is
  present, and an ancestor contract has a `delegations` entry whose
  `spawn_pattern` matches the child's agent type with `inherits_contract: true`
  (`tryTierBByInheritance`). The resolver walks the parent-delegation chain
  using records found under `.punt-labs/ethos/missions/*/delegations/<id>/`.
  It is non-blocking: a missing record, malformed ID or pattern, contract load
  failure, depth overflow or cycle writes a stderr warning and falls through to
  Tier A. A contract that fails to load only skips that ancestor. The spawn is
  marked `BoundViaInherited`.
- **Tier A:** no governance context. The spawn proceeds with a delegation ID
  and a one-line suggestion on stderr to use `ethos mission dispatch`.
  `ETHOS_QUIET_ADVICE=1` or a parent session silences the suggestion.

A leader inside Claude Code cannot set `MISSION_ID` in its own environment.
`ethos mission claim` and `ethos mission dispatch` bridge that gap with
per-session files under the global sessions directory: a sticky claim slot,
and a per-mission pending-dispatch record that binds only the next spawn whose
agent type matches the contract's worker (DES-076). Pending dispatches are
checked before the claim.

### Delegation depth

Each spawn's delegation record links to its parent. `enforceDelegationDepth`
walks that chain and refuses a spawn whose depth would exceed
`max_delegation_depth` from `.punt-labs/ethos.yaml` (default 16). A negative
or unreadable limit, or a missing or corrupt ancestor, also refuses, so a
broken chain cannot hide a runaway recursive spawn. Every refusal closes the
new delegation record with `verdict: aborted`; such records never block
`mission abandon`.

## Preconditions

A contract's `preconditions` require that files were read in the session
before a non-read tool call: `implicit` requires the target file itself;
`explicit` requires each `require_read` entry, with `${inputs.X}`
substitution. The hook reads the session's audit log to decide. A violated
predicate blocks with the contract's message. An unevaluable predicate (bad
substitution, missing input, unreadable audit log, contract that cannot be
loaded) blocks by default and only warns when the contract sets
`strict_preconditions: false`.

## Verifier allowlist

When a verifier is spawned for an open mission that names it as evaluator,
the SubagentStart hook sets `ETHOS_VERIFIER_ALLOWLIST` to a colon-separated
list: the mission's write-set entries (relative) plus the absolute path of
its `contract.yaml`. With `extract_into` entries it also sets
`ETHOS_VERIFIER_EXTRACT_INTO`.

For each `Write` or `Edit`:

- The target is resolved against the located checkout, following symlinks.
  If the checkout cannot be located, the call is denied rather than compared
  as a raw path.
- The path must be contained by an allowlist entry, using `mission.PathContainedBy`
  (segment-boundary and glob rules above). `internal/hook` does not admit
  `internal/hookextra/file.go`.
- A path outside the allowlist is still allowed when it lies under an
  `extract_into` directory **and does not exist yet**. Once a file exists, it
  can only be modified through the write set. A stat error other than
  "does not exist" denies.

Every other tool passes the allowlist check; verifiers may read anything.

## MCP tool classification

`internal/mcpclass` sorts plugin MCP tools, by the `<server>__<tool>` suffix
of their name, into three maps. `Suffix` strips the
`mcp__plugin_<name>[-dev]_<server>__` prefix, so the released and `-dev` plugin
names share one entry, and returns `""` for a name that does not parse.

| Set | Examples | Verifier spawn |
|---|---|---|
| `ReadOnly` | `quarry__find`, `zspec__browse`, `self__status` | allowed |
| `WritesOutsideRepo` | `quarry__remember`, `self__session`, `tty__plan` | allowed; cannot touch repository files |
| `WritesInRepo` | `self__mission`, `self__role`, `self__team`, `self__adr`, `self__enablement`, `zspec__check`, `zspec__test`, and `self__identity` (method `create` only) | denied |

Each entry records the source location that justifies its classification. The
`self__*` tools that manage identities, attributes, roles, teams, ADRs,
missions, pipelines, extensions, vendoring, enablement and `doctor` are
`WritesInRepo`. Where a consolidated tool shares read and write methods under
one name, the whole tool is denied, except `self__identity`, whose method is
read from the tool input.

`mcpclass.DenyReason` denies an `mcp__` tool that is in `WritesInRepo` or in
no set at all, including a direct MCP server tool without the plugin prefix,
so an unclassified tool fails closed. For `self__identity` only `method:
create` is denied; the other methods are reads. A test fails if the identity
tool gains another write method without updating the gate. The reason string
names the tool, never a path.

The same maps drive a build-time check: `cmd/validate-content` fails the
build when a role grants an `mcp__` tool that is in none of the three sets,
cannot be parsed, or is classified in more than one set. The runtime deny and
the build check read one definition, so a tool added to `WritesInRepo` is
denied and validated together.

## Related pages

- [Claude Code lifecycle hooks and agent generation](../hooks/claude-code-hooks.md)
- [Mission contracts and lifecycle](contracts-and-lifecycle.md)
- [MCP server](../integrations/mcp-server.md)
