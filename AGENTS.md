# Developing Ethos

Ethos is a Go CLI, MCP server, and harness integration for identity, delegation,
and code provenance. OpenCode V2 is the primary harness for this work.

## Authority and context

This file governs the development workflow. OpenCode also loads
`docs/opencode-workflow.md` through `opencode.json`. Delegated work runs as
Ethos missions started from a pipeline (see "Working method" below), through
the Ethos MCP tools first and the `ethos` command line as the fallback. The
applicable engineering standards and independent review requirements apply.
Read the relevant sections of `prfaq.tex`, `DESIGN.md`, and the affected
specification before proposing or implementing a change. Verify design claims
against code: an ADR's settled status does not prove implementation is complete.

- Product vision: `prfaq.tex`; keep the product and its promises aligned.
- Architecture and amendments: `DESIGN.md`.
- Engineering reference and quality gates: `docs/development.md` and `Makefile`.
- Native workflow: `docs/opencode-workflow.md`.
- One-time harness setup: `docs/opencode-setup.md` (read when needed).
- Consumer CLI/MCP reference: `docs/agent-guide.md` (read when needed).

Follow the applicable standards checklist in `docs/development.md`. Changes to
mission-lifecycle states or guards must update `docs/spec-mission-lifecycle.tex`
in the same PR, or explain in the PR why the model is unaffected.

## Storage and product invariants

For repository-owned Ethos data, intended Git records belong in
`.punt-labs/ethos/`; everything intended to be ignored belongs in
`.punt-labs/local/ethos/`. Fix a writer's destination instead of adding ignore
exceptions inside the record tree. Configuration and harness integration files
have their documented locations, including `.punt-labs/ethos.yaml`,
`opencode.json`, `.opencode/`, and `.claude/agents/`.

Preserve blame through squash merges and fresh clones, mandatory mission round
decisions, and usable local audit history. Shared store roots and checkout roots
are different in linked worktrees; use the established resolver. Preserve
identity/extension semantics, redaction, atomic writes, and lock ordering.
The approved storage repair shipped in v4.21.0; release acceptance is pending,
so it is not yet a guarantee.

## Working method

The primary agent owns scope, integration, Git/GitHub operations, and final
verification. Use native specialists for bounded implementation, formal/product
work, and independent review. Give each an explicit task, write set, governing
references, and observable acceptance criteria. Check results against the diff
and actual tool evidence. Workers and reviewers use separate contexts.

Proof, delivery order and parallelism rules (operator ruling 2026-11-09):

- A property of this software exists only once a test or an execution has
  proven it. Every fix is preceded by a test that fails on the unfixed code;
  the failing and passing outputs are recorded in the result. A worker's
  report is a claim until the leader has re-run the proof.
- The first commit on a branch is the smallest user-visible fix with its test.
  Design text, surveys, corpora and explainers follow it, never precede it.
- When a settled ADR already fixes the target state, code starts first and the
  ADR records the mechanism commit by commit. A design mission comes first only
  when the target is undecided.
- Independent units run as one parallel wave, each in its own worktree. Up to
  100 concurrent agents are authorized; a step that gates later work must take
  under an hour.
- Every task carries a time box (`budget.minutes`) and "first commit within
  30 minutes". At 15 minutes without a file change: one message. At 30 minutes
  without a commit: stop and respawn on a narrower task.
- Task write-sets name Go files. Shell only for test tooling that never ships,
  and only when the task says so.

Track substantive work in Linear (team `PL`, label `repo:ethos`). Start each
unit's missions from a pipeline: the `pipeline` MCP tool, or
`ethos pipeline start`, makes the first stage's mission and plans the rest. Set each
stage's worker and evaluator from the table in `docs/development.md` with
`stage_workers` and `stage_evaluators`, and
the shared context, ticket and time box, when you start it. A stage's
mission is made by `ethos pipeline next` (or the tool's `next` method), and
its worker starts, when the stages it depends on have passed (or were replaced
by a mission that did) and their work is merged; independent units run at once, each in its own worktree. Dispatch a
single mission (`mission` dispatch, or `ethos mission dispatch`) only for
one-step work. Before editing shared files, list the open missions and the
files their write sets claim. Native OpenCode agents do not imply Claude hook parity or the
proposed DES-078 adapter. Circuit is not a prerequisite.

Preserve unrelated changes and active worktrees. Never stage `.envrc`, local
credentials, or Vox state as incidental work. Commit intended paths explicitly.
Use `.tmp/opencode/` for disposable checks and reports. Use
`.punt-labs/local/ethos/` for persistent machine-local Ethos data.

## Verification and delivery

- `make check`: the required repository quality gate.
- `make check-opencode`: offline harness configuration and helper tests.
- `make doctor-opencode`: live workstation and connection checks.
- `make smoke-opencode`: actual specialist/tool execution checks.
- `make docs-pdf`: compile changed product/formal documents when applicable.

Verify through the real changed entry point. A model listed in a catalog, a
connected transport, or a test suite that exercises nothing is not a pass.
Record the exact tested commit, command, result, and any remaining uncertainty.
Use Qodo and independent review before PR handoff. Address findings and verify
the latest head before squash-merging; retain attribution through that merge.

For the storage effort, deliver in order: harness setup; product and PR/FAQ
alignment plus implementation; verification; the actual punt-kit release
playbook; Ethos repository cleanup; consuming-repository rollout.

## Issue tracking

Read `.punt-labs/punt/CLAUDE.md` before planning or writing to the issue tracker. Linear is the sole tracker of record (team Punt Labs, label `repo:ethos`).

<!-- OPENWIKI:START -->

## OpenWiki

This repository has a generated `openwiki/` evidence index. It is optional just-in-time context, not required startup reading.

- Do not enumerate, preload, or search wikis at task start. Use retrieval when the user asks for it, when unfamiliar architecture or dependency behavior materially affects the task, or when source inspection leaves an important uncertainty. Stop once the question is grounded.
- When those conditions apply and OpenWiki retrieval tools are available, use `openwiki_search` for just-in-time context and `openwiki_read` for the relevant complete sections. If search returns `workspace_required`, ask which listed workspace to use and retry with its ID.
- Use `openwiki_list_workspaces` or `openwiki_list_wikis` when workspace membership itself needs to be discovered.
- If the retrieval tools are unavailable, read `openwiki/quickstart.md` and follow its links to the relevant pages.
- Treat source code and tests as authoritative. A brief's unknowns and review items are verification gaps, not automatic requirements.
- Prefer the narrowest quiet validation that proves the changed behavior. Preserve complete failure output.

Use the repository's documented maintenance process to refresh generated pages after source changes. Check its configuration and completed runs before relying on automatic updates. Do not hand-edit generated OpenWiki pages unless explicitly asked; prefer updating source code/docs and letting OpenWiki regenerate.

<!-- OPENWIKI:END -->
