# Archetypes and Pipelines Guide

How to use mission archetypes and pipelines, and how to create your own.
This guide covers the workflow layer of ethos — the part that turns
prose delegation into typed contracts with file-level boundaries, bounded
rounds, and audit trails.

**Prerequisite:** Install ethos first — see
[Quick Start](../README.md#quick-start). Identity must resolve. Run
`ethos doctor` to confirm.

## Why

When you hand work to an agent as prose — "please fix the bug in the
validator and add a regression test" — two things go wrong regularly:

- **The agent drifts.** It modifies files you didn't expect. It revises
  its own success criteria mid-round. The reviewer's standards drift
  between rounds. You rediscover the intent later from chat history.
- **You lose the decision context.** Three rounds later nobody can
  answer "why did we choose approach A over B?" because nothing captured
  the reasoning at the time.

Mission contracts fix both. A contract declares who the worker is, who
the evaluator is (with a content hash pinned at launch so the criteria
cannot drift), which files are in-bounds, what success looks like, and
how many rounds the work gets. Results and reflections are append-only.
The audit log is JSONL; one corrupt line does not erase the tail.

## Your first mission

Write a contract. Here is a minimal one:

```yaml
# .tmp/missions/fix-validator.yaml
leader: claude
worker: bwk
evaluator:
  handle: djb
write_set:
  - internal/mission/validate.go
success_criteria:
  - make check passes
  - every new error message names the field that failed validation
budget:
  rounds: 2
  reflection_after_each: true
```

Create the mission:

```bash
ethos mission create --file .tmp/missions/fix-validator.yaml
```

Ethos assigns an ID, pins the evaluator's content hash, and creates an
event log at `<repo>/.punt-labs/ethos/missions/<id>/log-*.jsonl`. The worker
opens the mission, implements the change, submits a structured result,
and the leader reflects. Full walkthrough:
[docs/example/](example/).

The contract is the trust boundary. The store refuses:

- Overlapping write-sets between open missions
- Self-review (evaluator is the same as worker or leader)
- Close without a result for the current round
- Advance without a reflection

## Archetypes: typed mission conventions

An archetype is a named set of constraints applied on top of the base
contract validator. Declaring `type: write` on a mission means the
contract must have a non-empty `context` field. Declaring `type: demo`
means the write-set may also be empty, because the output is what the
real entry point printed.

### Built-in archetypes

Eleven archetypes are built into the `ethos` binary, each named for what
its stage produces, so they are available without any installed file.

| Archetype | Output | Budget default | Write-set | Required fields |
|-----------|--------|----------------|-----------|-----------------|
| `write` | Prose: a story, PR/FAQ, design, specification or documentation | 2 rounds | required | `context` |
| `prototype` | Something to look at, plus screenshots of it | 2 rounds | required | `context` |
| `implement` | Code | 3 rounds | required | — |
| `investigate` | Reproduce, trace, and fix with evidence | 2 rounds | required | `context` |
| `review` | Findings; the reviewed files are not changed | 1 round | required | `context` |
| `demo` | What the real entry point printed, with the tested commit | 1 round | empty allowed | `context` |
| `decide` | A person's ruling; the agent prepares the question and options | 2 rounds | empty allowed | `context` |
| `tracker` | Proposed issue-tracker changes, one approval, then the writes | 2 rounds | empty allowed | `context` |
| `git` | Branch, pull request and merge steps | 3 rounds | empty allowed | `context` |
| `task` | A specific instruction carried out | 3 rounds | required | `context` |
| `inbox` | Processed unread email, read-only | 1 round | empty allowed | — |

No built-in restricts write-set entries by file pattern, so a single
file is accepted wherever a directory is. `implement` requires a
worker other than the leader. In a `decide` mission only the person
rules; a message from an agent is never a ruling.

### Where a type or template comes from

Mission types and pipeline templates are looked up by name in this order,
and the first file found wins:

1. the repository: `.punt-labs/ethos/archetypes/` or `pipelines/`
2. the active bundle's `archetypes/` or `pipelines/`
3. the ones built into the binary
4. the machine store: `~/.punt-labs/ethos/archetypes/` or `pipelines/`

The machine store supplies only names the binary does not ship. To change a
shipped type or template, put a file of that name in the repository or in a
bundle. A name that differs from a shipped one only in letter case is not
read from the machine store either. Under `resolution: repo-only` the machine
store is not read.

`ethos seed` does not write mission types or templates. It removes the copies
an earlier seed wrote and nobody edited.

### Declaring an archetype

Set the `type` field on your contract:

```yaml
type: write
leader: claude
worker: mdm
evaluator:
  handle: djb
write_set:
  - docs/pipeline-walkthrough.md
success_criteria:
  - document covers problem, options considered, decision, migration
context: |
  Users don't understand when to use build, diagnose or design.
  The guide should show three worked examples with context.
```

Ethos looks up `archetypes/write.yaml`, applies its constraints on top
of the base validation, and rejects the contract if something doesn't
fit, for example if `context` is empty.

### Creating your own archetype

An archetype is a YAML file. Put it in
`.punt-labs/ethos/archetypes/<name>.yaml` (repo-local), in a bundle's
`archetypes/` directory, or, for a name the binary does not ship, in
`~/.punt-labs/ethos/archetypes/<name>.yaml`:

```yaml
# .punt-labs/ethos/archetypes/security-review.yaml
name: security-review
description: Security review — read-only threat analysis with numbered findings
budget_default:
  rounds: 1
  reflection_after_each: true
allow_empty_write_set: false
required_fields:
  - inputs.files
  - context
write_set_constraints:
  - "*.md"
  - "docs/**"
```

Field reference:

| Field | Purpose |
|-------|---------|
| `name` | Archetype slug (must match filename) |
| `description` | One-line description |
| `budget_default.rounds` | Default round cap applied at create time |
| `budget_default.reflection_after_each` | Whether reflection is required between rounds |
| `allow_empty_write_set` | If true, contracts of this type may omit `write_set` |
| `required_fields` | Fields that must be non-empty beyond base validation |
| `write_set_constraints` | Glob patterns every write-set entry must match |
| `require_delegated_worker` | If true, rejects contracts where `leader` equals `worker`; the leader must delegate to a distinct specialist. Enforced at create time only. Enabled on `implement` |

Rules:

- The filename without `.yaml` is the archetype name.
- Required fields use dotted paths: `inputs.files`, `inputs.ticket`,
  `context`, `success_criteria`. The `inputs.ticket` field accepts any
  issue-tracker ticket ID (Linear, Jira, GitHub issues, beads, etc.).
  The older name `inputs.bead` is accepted as a deprecated alias.
- Write-set constraints use `filepath.Match` glob syntax. Entries must
  match at least one pattern.
- Archetypes are extensible without modifying ethos — add a YAML file
  under `archetypes/` and it is available for use from any contract's
  `type:` field. There is no CLI listing for archetypes today.

Design reference: [mission-archetypes.md](mission-archetypes.md).

## Pipelines: archetypes in sequence

A pipeline is a declaration of how archetype-typed stages compose. It
is orchestration, not an archetype. The `write → review → decide →
write` sequence becomes one YAML file; you start it and get
four mission contracts wired together with `depends_on` edges.

### Built-in pipelines

Thirteen pipelines are built into the `ethos` binary, so they are available
without `ethos seed`. See
[Where a type or template comes from](#where-a-type-or-template-comes-from)
for how to change one. Each template states the situation it fits and what a
run ends in:

| Pipeline | Stages | Use when | Ends with |
|----------|--------|----------|-----------|
| `conceive` | research → prfaq → critique → decide → revise → land → tracker | A new product or feature idea that nobody has decided to pursue | A PR/FAQ ruled on and merged, and issues for what was approved |
| `groom` | enumerate → assess → decide → tracker | The whole backlog is stale or unranked, at any time | Every open issue checked, ranked and updated in the tracker |
| `shape` | story → decide → tracker | One issue is wanted but lacks acceptance criteria or an estimate, and no open question blocks writing them | An issue with a story, criteria and an estimate |
| `prototype` | prototype → critique → decide → tracker | How it should look or behave is undecided, and a person must see it to rule | Approved screenshots attached to issues as the specification |
| `design` | design → critique → decide → revise → land → tracker | How it should work inside is undecided: architecture, a protocol or a state machine | An accepted, merged decision record or specification, and issues to build it |
| `spike` | question → investigate → tracker | One factual question blocks an estimate or a decision, and evidence can answer it | The answer recorded on the issue |
| `iterate` | close → propose → decide → split → tracker → deliver → accept | One iteration is ending and the next must be chosen | The last iteration closed, every chosen issue delivered and each finished story accepted or reopened |
| `build` | open → implement → review → fix → demo → pr → land | What to change is known: a ready task, or a bug whose cause is known | A verified merge and a closed issue |
| `diagnose` | open → investigate → implement → review → fix → demo → pr → land | A bug whose cause is unknown | The cause recorded, the fix merged, the issue closed |
| `document` | open → write → review → fix → pr → land | Documentation of what already exists; no behaviour changes and nothing is being decided | Merged documentation |
| `accept` | evidence → decide → tracker | A story split into several tasks, all of them merged | Each acceptance criterion shown met, and the story closed or reopened |
| `release` | scope → notes → decide → release → tracker | Merged work is ready to publish as a version | A published release and its issues closed |
| `monitor` | checks → watch → decide → act → tracker | A release or deployment has just gone out | The release confirmed healthy for the stated period, or an incident issue filed that says what was rolled back or held |

The files each stage may write:

| Pipeline | Stage write sets (stages not listed have none) |
|----------|------------------------------------------------|
| `conceive` | research, prfaq, revise, land: `{target}`; critique: `.tmp/{feature}/critique.md` |
| `groom` | enumerate, assess: `.tmp/{feature}/<stage>.md` |
| `shape` | story: `.tmp/{feature}/story.md` |
| `prototype` | prototype: `{target}`; critique: `.tmp/{feature}/critique.md` |
| `design` | design, revise, land: `{target}`; critique: `.tmp/{feature}/critique.md` |
| `spike` | question, investigate: `.tmp/{feature}/<stage>.md` |
| `iterate` | close, propose, split: `.tmp/{feature}/<stage>.md` |
| `build` | implement, fix, pr: `{target}`; review: `.tmp/{feature}/review.md` |
| `diagnose` | implement, fix, pr: `{target}`; investigate: `.tmp/{feature}/cause.md`; review: `.tmp/{feature}/review.md` |
| `document` | write, fix, pr: `{target}`; review: `.tmp/{feature}/review.md` |
| `accept` | none |
| `release` | scope: `.tmp/{feature}/scope.md`; notes, release: `{target}` |
| `monitor` | checks, watch: `.tmp/{feature}/<stage>.md` |

Inspect one:

```bash
ethos pipeline show build
```

### Running a pipeline

`ethos pipeline start` reads a pipeline YAML, expands
template variables, creates the first stage's mission and records a plan
for each later one. `ethos pipeline next <run>` creates a later stage's
mission once the stage it waits on has passed, with a `depends_on` edge
pointing at that mission. See [Run records](run-record.md#next).

> **Built-in pipelines take `{feature}`**, a short name with no spaces.
> Some also take `{target}`, the files the run changes. `monitor` takes
> `{period}`, how long to watch, and `{signals}`, what to watch. Run
> `ethos pipeline show <name>` to see which a template uses.
>
> ```bash
> ethos pipeline start build \
>   --leader claude --ticket PL-1 \
>   --var feature=walk-diff \
>   --var target=internal/walk-diff/
> ```
>
> All thirteen built-ins ship with `write_set`, `context`, and
> `success_criteria` defaults. To change them for your team, copy one to
> `.punt-labs/ethos/pipelines/<name>.yaml` and edit it.

**Variables and ticket by pipeline:**

| Pipeline | `{feature}` | `{target}` | Ticket |
|----------|-------------|------------|:------:|
| `conceive` | a short name | the PR/FAQ file | no |
| `groom` | a short name | — | no |
| `shape` | a short name | — | yes |
| `prototype` | a short name | the prototype directory | no |
| `design` | a short name | the document file | no |
| `spike` | a short name | — | yes |
| `iterate` | the iteration | — | no |
| `build` | a short name | every file or directory the change touches, tests included | yes |
| `diagnose` | a short name | a first guess at every file or directory to change, tests included | yes |
| `document` | a short name | every document to change | yes |
| `accept` | a short name | — | yes |
| `release` | the version | the one release notes file | no |
| `monitor` | the version or deployment | — | for a healthy ruling |

A stage that needs a ticket reads it from the mission's ticket field, so
pass `--ticket`. `{target}` may name several paths, separated by commas.

Each built-in stage names a `worker_role` and an `evaluator_role`. The team
named by `team:` in `.punt-labs/ethos.yaml`, else the team with the active
bundle's name, fills them; the first member listed with a role wins. A worker
and evaluator who share a role are refused.

```bash
ethos pipeline start design \
  --leader claude \
  --var feature=walk-diff \
  --var target=docs/walk-diff.md
```

Output, abbreviated:

```text
Pipeline: design-2026-04-13-a3f901
  1. design     m-2026-04-13-030  open  (no dependencies)
  2. critique   m-2026-04-13-031  open  depends_on: [m-2026-04-13-030]
  3. decide     m-2026-04-13-032  open  depends_on: [m-2026-04-13-031]
  4. revise     m-2026-04-13-033  open  depends_on: [m-2026-04-13-032]
  5. land       m-2026-04-13-034  open  depends_on: [m-2026-04-13-033]
  6. tracker    m-2026-04-13-035  open  depends_on: [m-2026-04-13-034]
```

The worker picks up stage 1 (design), writes the document and submits a
result. The next stage starts when that mission has closed with a pass,
or a mission replacing it has.
Each later stage's context says where to read what came before: the
document, a `.tmp/{feature}/` file or an earlier mission's result.

Query all missions in a pipeline:

```bash
ethos mission list --pipeline design-2026-04-13-a3f901
```

Use `--dry-run` to preview generated contracts without creating them:

```bash
ethos pipeline start design --leader claude \
  --var feature=walk-diff --var target=docs/walk-diff.md --dry-run
```

The preview shows each stage's worker, evaluator, write set, success
criteria, context, ticket and time box. `--worker` and `--evaluator` replace the
role's member in every stage with no handle of its own, so check who reviews
and who merges.

### Template variables

Pipelines can contain `{key}` placeholders in stage `write_set`,
`context`, and `success_criteria`. Pass values with `--var key=value`
(repeatable):

```yaml
# .punt-labs/ethos/pipelines/feature.yaml
name: feature
stages:
  - name: spec
    archetype: write
    write_set:
      - "docs/{feature}.md"
    context: "Write a specification for {feature}"
  - name: implement
    archetype: implement
    write_set:
      - "internal/{feature}/"
    inputs_from: spec
```

Start:

```bash
ethos pipeline start feature \
  --leader claude --worker bwk --evaluator djb \
  --var feature=walk-diff
```

The write-set expands to `docs/walk-diff.md` and `internal/walk-diff/`.
An unknown variable is a hard error — the command fails and names the
missing token.

### Choosing a template

Match your situation to a template's `when` line, shown in the table
above and by `ethos pipeline list`.

### Creating your own pipeline

A pipeline is a YAML file. Put it in
`.punt-labs/ethos/pipelines/<name>.yaml`, in a bundle's `pipelines/`
directory, or, for a name the binary does not ship, in
`~/.punt-labs/ethos/pipelines/<name>.yaml`:

```yaml
# .punt-labs/ethos/pipelines/announce-release.yaml
name: announce-release
description: Release process — changelog, tag, announce
when: Merged work is ready to tag and announce
ends_with: A tagged version the team has heard about
stages:
  - name: changelog
    archetype: write
    description: Finalize CHANGELOG for this release
    write_set:
      - CHANGELOG.md
    context: "Freeze the [Unreleased] section as version {version}"
    success_criteria:
      - version header stamped with today's date
      - every change is attributed to a PR or commit
  - name: tag
    archetype: git
    description: Cut the tag and push
    inputs_from: changelog
    context: "Create and push v{version} tag"
    success_criteria:
      - git tag v{version} exists on origin
      - GitHub release created with the CHANGELOG excerpt
  - name: announce
    archetype: task
    description: Post to team
    inputs_from: tag
    write_set:
      - ".tmp/announce-{version}.md"
    context: "Announce v{version} release via /wall"
    success_criteria:
      - wall message posted
      - recap email sent to the founder
```

Start:

```bash
ethos pipeline start announce-release \
  --leader claude --worker bwk --evaluator djb \
  --var version=3.4.0
```

Field reference:

| Field | Purpose |
|-------|---------|
| `name` | Pipeline slug (must match filename) |
| `description` | One-line description |
| `when` | Optional. The situation the template fits |
| `ends_with` | Optional. What a run ends in |
| `stages[].name` | Stage slug; unique within the pipeline |
| `stages[].archetype` | Archetype name (must exist) |
| `stages[].description` | One-line human-readable label |
| `stages[].worker` | Worker handle for this stage (wins over `--worker` and the role; `--stage-worker` wins over it) |
| `stages[].worker_role` | Role whose first team member is the worker |
| `stages[].evaluator` | Evaluator handle for this stage (wins over `--evaluator` and the role; `--stage-evaluator` wins over it) |
| `stages[].evaluator_role` | Role whose first team member is the evaluator |
| `stages[].inputs_from` | Upstream stage name; populates `depends_on` |
| `stages[].write_set` | Template write-set (supports `{key}` expansion) |
| `stages[].context` | Template context (supports `{key}` expansion) |
| `stages[].success_criteria` | Template criteria (supports `{key}` expansion) |
| `stages[].budget` | Override for the archetype's budget default |

Rules:

- Stage order in the YAML is the execution order. Each stage can only
  reference upstream stages via `inputs_from`.
- `depends_on` is binding. A mission takes no result and does not close
  until each dependency has closed with a pass, or a mission replacing it
  has. `create` is not blocked.
- A stage cannot be skipped: every stage after it waits for it.
- To replace a stage that ended without a pass (failed, escalated,
  abandoned, or closed with another verdict), dispatch a mission into the
  same run that names it in `replaces`. The `mission` tool's `dispatch`
  takes `pipeline` and `replaces`; a contract file takes the same fields.
- A blocked mission can be abandoned even after its worker was spawned,
  as long as it has no result.
- Pipelines are extensible without modifying ethos — same pattern as
  archetypes.

Design reference: [mission-pipelines.md](mission-pipelines.md).

## Traceability

When a mission closes, `Store.Close` auto-appends a one-line JSON
summary to `<repo>/.punt-labs/ethos/missions.jsonl`. This file is
commit-ready — add it to your PR and the mission history is part of
the repo's permanent record. No manual bookkeeping required.

The summary includes mission ID, status, worker, archetype, pipeline
ID (if any), round count, and timestamps. See DES-050 in
[DESIGN.md](../DESIGN.md) for the schema.

## When to use what

| Situation | Approach |
|-----------|----------|
| One-off code change, scope is clear | Write a contract directly, archetype `implement` |
| How it should work inside is undecided: architecture, a protocol or a state machine | Pipeline `design` |
| A bug whose cause is unknown | Pipeline `diagnose` |
| A new product or feature idea that nobody has decided to pursue | Pipeline `conceive` |
| What to change is known: a ready task, or a bug whose cause is known | Pipeline `build` |
| How it should look or behave is undecided, and a person must see it to rule | Pipeline `prototype` |
| Merged work is ready to publish as a version | Pipeline `release` |
| Documentation of what already exists; no behaviour changes and nothing is being decided | Pipeline `document` |

## See also

- [Live mission example](example/) — real walkthrough with every
  command and output
- [Team setup guide](team-setup.md) — roles, teams, agent generation
- [Mission archetypes design](mission-archetypes.md) — deeper design
  discussion and rationale
- [Mission pipelines design](mission-pipelines.md) — pipeline
  semantics, error handling, events
- [Agent guide](agent-guide.md) — CLI, MCP tools, hooks
