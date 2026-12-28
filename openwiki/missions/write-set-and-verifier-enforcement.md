---
type: concept
title: Write-set and verifier enforcement
description: What the PreToolUse hook enforces for missions — Agent-spawn dispatch and delegation records, the delegation-depth limit, contract preconditions, and the verifier file allowlist built from the write set — and what it does not enforce, plus the MCP tool classification shared by the runtime deny and the build-time role-grant check (DES-069).
tags: [mission, write-set, verifier, pretooluse, mcpclass, des-069, des-054]
verified:
  - by: openwiki/0.9.0
    at: 2026-12-28T21:55:43.843Z
sources:
  - id: openwiki-source-c26f7863a139cbc7a08f32a0
    resource: repo://cmd/validate-content/mcp_classification.go
  - id: openwiki-source-cc7175a0c3a0d5f1359efcc1
    resource: repo://docs/workflow.md
  - id: openwiki-source-5b5a43e2f46167e742830fd6
    resource: repo://internal/hook/pretooluse_dispatch.go
  - id: openwiki-source-676e56e9939b751ced597705
    resource: repo://internal/hook/pretooluse.go
  - id: openwiki-source-b606110300f7102d8eb7dcf7
    resource: repo://internal/hook/subagent_start.go
  - id: openwiki-source-337cc2e642fcd0d487a1c901
    resource: repo://internal/mcpclass/mcpclass.go
  - id: openwiki-source-e55949c16525eaa1d839ce88
    resource: repo://internal/mission/delegation.go
generated: { by: "claude-code", at: "2026-12-28T21:55:43.843Z" }
---

# Write-set and verifier enforcement

A mission's `write_set` is enforced mechanically only for **verifier** spawns
(an evaluator reviewing a mission), and only for the `Write` and `Edit`
tools. It is not a sandbox. A worker's writes, any `Bash` command, and the
write methods of most MCP tools are outside the mechanical check. For a
worker, the write set is a contract term that the reviewer checks in the
diff (DES-069). Scope `Bash` and MCP grants on that basis.

All runtime checks run in the PreToolUse hook (`internal/hook/pretooluse.go`).
The hook can only deny. It never emits "allow", because in Claude Code "allow"
approves a call past the user's own permission rules (DES-074).

## Order of checks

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
- **Tier B, inherited:** a parent delegation exists and an ancestor contract
  has a `delegations` entry whose `spawn_pattern` matches the child's agent
  type with `inherits_contract: true`. Errors in this walk fall through to
  Tier A.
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
- The path must be contained by an allowlist entry, using the same
  segment-boundary and glob rules as the contract's own write-set check
  (`internal/hook` must not drift from `mission.PathContainedBy`).
  `internal/hook` does not admit `internal/hookextra/file.go`.
- A path outside the allowlist is still allowed when it lies under an
  `extract_into` directory **and does not exist yet**. Once a file exists, it
  can only be modified through the write set. A stat error other than
  "does not exist" denies.

Every other tool passes the allowlist check; verifiers may read anything.

## MCP tool classification

`internal/mcpclass` sorts plugin MCP tools, by the `<server>__<tool>` suffix
of their name, into three sets:

| Set | Examples | Verifier spawn |
|---|---|---|
| `ReadOnly` | `quarry__find`, `quarry__show`, `zspec__browse`, `self__status` | allowed |
| `WritesOutsideRepo` | `quarry__remember`, `self__session`, `tty__plan` | allowed; cannot touch repository files |
| `WritesInRepo` | `self__identity` (method `create` only), `self__mission`, `self__pipeline`, `self__enablement`, `zspec__check`, `zspec__test` | denied |

Of the ethos server's own tools, only `status` and `session` are allowed in
a verifier spawn, plus the read methods of `identity`. Every other ethos
tool is in `WritesInRepo`: `mission`, `pipeline`, `adr`, `talent`,
`personality`, `writing_style`, `role`, `team`, `ext`, `vendor`,
`enablement` and `doctor`. A tool whose read methods share its name with a
write method is denied whole. `doctor` is there because its hook probe
executes the checkout's installed git hooks, which are repository code.

Each entry records the source location that justifies its classification.
`mcpclass.DenyReason` denies an `mcp__` tool that is in `WritesInRepo` or in
no set at all, including a direct MCP server tool without the plugin prefix,
so an unclassified tool fails closed.

The same maps drive a build-time check: `cmd/validate-content` fails the
build when a role grants an `mcp__` tool that is in none of the three sets or
cannot be parsed. The runtime deny and the build check read one definition,
so a tool added to `WritesInRepo` is denied and validated together.
`self__identity` is a write only for `create`; a test fails if the identity
tool gains another write method without updating the gate.

## Related pages

- [Claude Code lifecycle hooks and agent generation](../hooks/claude-code-hooks.md)
- [Mission contracts and lifecycle](contracts-and-lifecycle.md)
