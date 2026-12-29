# Mission Archetypes

Typed subtypes of the mission contract. An archetype constrains what
a valid mission looks like for a given kind of work: which fields
are required, what the budget defaults to, how validation tightens,
and who is authorized to create one.

## Why Archetypes

The mission contract (DES-031) gives every mission the same schema.
Archetypes add what differs by kind of work:

1. **Structural enforcement of mission kind.** A `write` mission must
   carry `context`. An `implement` mission must name a worker other
   than the leader. A `demo` mission may have an empty write set.
   Lint (`lint.go`) is advisory; archetypes are structural.

2. **A hook for authorization.** When beadle uses missions as the
   orchestrator control plane, the question is: can this contact
   create this type of mission? The type names the kind of work, so
   the orchestrator can decide.

3. **Pipeline composition.** A feature lifecycle is a sequence of
   typed stages: write, review, decide, implement, demo. Each stage
   has its own validation rules, worker and evaluator. Typed
   archetypes make the stages machine-readable.

## Archetype Definition

An archetype is a named set of constraints applied on top of the
base `Contract.Validate()` rules (13 rules as of DES-034).

Archetypes are YAML files discovered from the filesystem, following
the same layered-store pattern as identities, roles, teams, talents,
and personalities. There is no Go registration API -- tools add
archetypes by dropping YAML files into the appropriate directory.

### Storage Layout

| Scope | Path | Git-tracked? |
|-------|------|-------------|
| Repo archetypes | `.punt-labs/ethos/archetypes/<name>.yaml` | Yes |
| Bundle archetypes | `<active bundle>/archetypes/<name>.yaml` | As the bundle is |
| Built-in archetypes | compiled into the `ethos` binary | — |
| Machine archetypes | `~/.punt-labs/ethos/archetypes/<name>.yaml` | No |

The layers are searched in that order. The machine store supplies only
names the binary does not ship: to change a shipped type, put a file of
that name in the repository or a bundle. Under `resolution: repo-only` the
machine store is not read.

### YAML Schema

```yaml
# name must match the filename (without .yaml extension).
# Lowercase, hyphenated. Examples: write, implement, inbox.
name: write

# One-line summary for help text and mission show output.
description: "Write mission — output is prose, not code"

# Applied when the contract omits budget or uses zero values.
budget_default:
  rounds: 2
  reflection_after_each: true

# When true, skips the base validation rule that requires write_set
# to be non-empty (rule 10). Used by archetypes such as demo and
# decide, whose output is delivered via the result mechanism, not
# file writes.
allow_empty_write_set: false

# Contract fields that must be non-empty beyond the base Validate
# rules. Dot-separated paths for nested fields.
# Examples: "context", "inputs.files".
required_fields:
  - context

# Optional glob patterns the write_set must match. When present,
# every write_set entry must match at least one pattern.
# Examples: "docs/*.md", "*.md", "internal/**/*_test.go".
# No shipped archetype sets any.
write_set_constraints: []

# Optional glob patterns every extract_into entry must match.
extract_into_constraints: []

# When true, mission creation rejects any contract whose leader is
# also its own worker (leader == worker). The leader specifies and
# reviews the work but does not execute it, so shipped code is
# written by a distinct delegated specialist. Enabled on the
# implement archetype. Enforced at create time only; existing open
# missions are never retroactively invalidated. Archetypes that omit
# the field keep the leader == worker allowance.
require_delegated_worker: false
```

## Contract Schema

The `Contract` struct carries the type:

```go
type Contract struct {
    // ... other fields ...

    // Type is the archetype name. Defaults to "implement" when
    // empty or absent.
    Type string `yaml:"type,omitempty" json:"type"`

    // ... other fields ...
}
```

**Placement:** after `Repo` and before `Leader`, grouping the
mission's classification metadata together.

**Validation rule 14:** `type`, when non-empty, must match a
discovered archetype name (a YAML file in the layered store). When
empty, it is rewritten to `"implement"` by `Store.Create` (same
pattern as `CurrentRound` being rewritten to 1). Create rejects an
unknown type name such as `type: foobar`.

**Wire compatibility:** `omitempty` on the YAML tag means a mission
file without a `type` field decodes cleanly. The JSON tag always
emits `"type"` so consumers see a consistent shape (same pattern as
`Evaluator.Hash`).

## Archetype Registry

Eleven archetypes ship with ethos, each named for what its stage
produces. All are YAML files compiled into the binary, and a repository
overrides one by committing a file of the same name under
`.punt-labs/ethos/archetypes/`.

No Go code, no import dependency. A tool such as beadle adds archetypes
the same way any tool adds identities or talents -- by writing files.

### Work Archetypes

#### write

For missions whose output is prose, not code: a story, PR/FAQ, design,
specification or documentation.

| Property | Value |
|----------|-------|
| Default budget | 2 rounds |
| Required fields | `context` |
| Write set | Required |

#### prototype

For missions whose output is something to look at, plus screenshots
of it.

| Property | Value |
|----------|-------|
| Default budget | 2 rounds |
| Required fields | `context` |
| Write set | Required |

#### implement

The default archetype. For missions that produce code.

| Property | Value |
|----------|-------|
| Default budget | 3 rounds |
| Required fields | (none beyond base) |
| Write set | Required |
| Delegated worker | Required: the leader cannot be the worker |

A mission with no `type` is an `implement` mission.

#### investigate

Reproduce, trace, and fix with evidence.

| Property | Value |
|----------|-------|
| Default budget | 2 rounds |
| Required fields | `context` |
| Write set | Required |
| `extract_into` | `docs/**` or `.tmp/**` |

#### review

Critique or code review. The output is findings; the reviewed files
are not changed.

| Property | Value |
|----------|-------|
| Default budget | 1 round |
| Required fields | `context` |
| Write set | Required: the findings file |

A review mission defaults to 1 round because the reviewer's job is
to read and report, not iterate. The leader can override to 2 if
they want a revision cycle.

### Gate and Delivery Archetypes

#### demo

The output is what the real entry point printed, with the tested
commit. 1 round, requires `context`, may have an empty write set.

#### decide

The agent prepares the question and the options; only the person
rules, and a message from an agent is never a ruling. 2 rounds,
requires `context`, may have an empty write set.

#### tracker

Propose issue-tracker changes, get one approval, then write them.
2 rounds, requires `context`, may have an empty write set.

#### git

Branch, pull request and merge steps. 3 rounds, requires `context`,
may have an empty write set.

### General Archetypes

The beadle daemon creates missions triggered by email, using these
two.

#### inbox

Process unread email. Read-only: the worker reads, classifies, and
routes -- no file mutations.

| Property | Value |
|----------|-------|
| Default budget | 1 round |
| Required fields | (none beyond base) |
| Write set | May be empty |

The base `Contract.Validate()` requires `write_set` to be non-empty
(rule 10). The `inbox` archetype sets `allow_empty_write_set: true`,
which causes the archetype validation layer to skip that check. See
"Per-Archetype Validation" below.

#### task

Execute a specific instruction from an x-permitted contact. The
write_set varies by task -- it is required and validated normally.

| Property | Value |
|----------|-------|
| Default budget | 3 rounds |
| Required fields | `context` (the instruction to execute) |
| Write set | Required |

Task missions are the general-purpose "do this thing" archetype.
Budget defaults to 3 rounds but the leader can set 1-3 depending
on complexity.

### Extensibility

Tools add archetypes by dropping YAML files into the archetype
directories. No Go code, no import, no registration API.

```text
# One machine adds a type the binary does not ship:
~/.punt-labs/ethos/archetypes/research.yaml

# A project adds a custom archetype by committing a file:
.punt-labs/ethos/archetypes/deploy.yaml
```

This is the same pattern as identities (`identities/<handle>.yaml`),
talents (`talents/<slug>.md`), and roles (`roles/<name>.yaml`) --
filesystem discovery via a layered store, searched in the order under
Storage Layout.

A type is found by its file name. A repository or bundle file overrides
the built-in type of that name.

### Retired types

`audit`, `design`, `orchestrate`, `report` and `test` are retired. Their
definitions stay built in, so a stored mission of one of these types still
loads by its rules. A new mission of a retired type is refused, unless the
repository or the active bundle holds a file for it.

## Per-Archetype Validation

Archetype validation is a second pass after `Contract.Validate()`.
The base 13+1 rules always run first. The archetype constraints
(derived from the YAML fields) run only if the base passes.

```text
Contract.Validate()           -- base rules + rule 14 (type)
  |                               (rule 10 skipped if archetype.allow_empty_write_set)
  v (pass)
archetype constraints         -- per-type, derived from YAML fields
  |
  v (pass)
Store.Create proceeds
```

This layering means:

1. A contract that fails base validation is always rejected,
   regardless of archetype.
2. Archetype validation can assume the contract is well-formed
   (non-nil, valid timestamps, etc.).
3. Adding an archetype never weakens the base rules -- except for
   `allow_empty_write_set`, which is an explicit opt-out from rule
   10 for archetypes whose output is not a file. The archetype flag
   resolves the contradiction at load time, not by silently ignoring
   the error.

### How YAML Fields Map to Validation

| YAML field | Validation behavior |
|------------|-------------------|
| `required_fields` | Each listed field path must be non-empty in the contract |
| `allow_empty_write_set` | When true, skips base rule 10 (write_set non-empty) |
| `write_set_constraints` | Every write_set entry must match at least one glob pattern |
| `extract_into_constraints` | Every extract_into entry must match at least one glob pattern |
| `require_delegated_worker` | When true, rejects a contract whose `leader` equals its `worker` (enforced at create time only) |
| `budget_default` | Applied when the contract omits budget or uses zero values |

The Go code that interprets these fields is generic -- it does not
know about "write" or "inbox" specifically. It reads the YAML,
checks `required_fields` against the contract, matches
`write_set_constraints` globs against `write_set` entries, and
applies `budget_default` when needed. Adding a new archetype is
adding a YAML file, not writing Go.

## Authorization Model

### The x-bit: Binary Gate

The x-bit is binary: can this contact cause autonomous action, yes
or no. There are no per-archetype x variants.

| Permission | Meaning in beadle context |
|------------|--------------------------|
| r (read)   | Can read mission status and results |
| w (write)  | Can submit results and reflections to existing missions |
| x (execute)| Can create missions (any type) |

What gets done is constrained by the contract -- write_set, budget,
success criteria, and archetype validation rules. Who triggers it
is constrained by the x-bit. The two concerns are orthogonal.

```yaml
# ~/.punt-labs/beadle/contacts/ceo.yaml (example)
permissions:
  read: true
  write: true
  execute: true    # can trigger any mission type
```

```yaml
# ~/.punt-labs/beadle/contacts/ci-bot.yaml (example)
permissions:
  read: true
  write: false
  execute: true    # can trigger missions; contract constrains scope
```

```yaml
# ~/.punt-labs/beadle/contacts/vendor.yaml (example)
permissions:
  read: true
  write: false
  execute: false   # cannot trigger missions
```

A CI bot with `execute: true` can only do what the contract allows.
If the contract says `type: task` with `write_set: [deploy/]`, the
archetype and write_set rules enforce the scope -- not the x-bit.
The x-bit answers one question: should beadle act on this message
at all?

### Authorization Check Flow

```text
beadle receives inbound message (email, webhook, etc.)
  |
  v
resolve contact identity
  |
  v
contact.permissions.execute == true?
  |
  +-- YES: classify message → select archetype → build contract
  |         ethos mission create --file <contract.yaml>
  |         (archetype validation enforces structural constraints)
  |
  +-- NO:  reject with:
            "beadle: contact <handle> not authorized to trigger missions"
```

The authorization check happens in beadle, before the `ethos
mission create` call. Ethos does not enforce authorization -- it
validates the contract. Beadle enforces who can create missions.
This separation keeps ethos's trust boundary clean: ethos answers
"is this contract well-formed?" and beadle answers "is this contact
allowed to create it?"

### Why Authorization Lives in Beadle, Not Ethos

Ethos is an identity service. It knows who people are and what
roles they have. It does not know who is allowed to do what in a
given operational context -- that is the orchestrator's job.

If ethos enforced authorization, it would need to know about
contacts, permission records, and inbound message routing -- all
beadle concepts. The boundary would leak. Instead:

- **Ethos** validates the `type` field against the archetype
  registry (structural correctness).
- **Beadle** checks the contact's `execute` bit before creating a
  mission (operational authorization). The contract's archetype,
  write_set, and budget constrain what gets done.
- **Biff** routes archetype-aware notifications when missions
  create, advance, or close (collaboration protocol from Layer 3).

Three tools, three concerns. The x-bit gates entry. The contract
constrains scope.

## Pipeline Composition

Pipeline is an orchestration pattern on top of archetypes, not a
separate archetype. A pipeline chains missions of different types
into a sequence. Beadle's "scheduled" pattern (run this task at
09:00 daily) is likewise orchestration -- a cron trigger that
creates a mission of an existing archetype.

### Typed Stages

A pipeline is a sequence of missions piped together. The `design`
template runs:

```text
write | review | decide | write | git | tracker
```

Each stage is an archetype. The output of one stage becomes the
input to the next. The pipeline is not a new runtime primitive --
it is a convention enforced by the leader (or by beadle when it
orchestrates sprints).

### How Stages Connect

The connection is what a stage leaves behind: a committed file, a file
under `.tmp/`, or the result artifact (DES-036). Each mission produces
a `Result` with `files_changed`, `evidence`, and a `verdict`. Each
later stage's context says what to read.

```text
Stage 1: write mission (design)
  write_set: [docs/feature-x.md]
      |
      v
Stage 2: review mission (critique)
  reads docs/feature-x.md
  write_set: [.tmp/feature-x/critique.md]
      |
      v
Stage 3: decide mission
  reads the document and the critique; a person rules
  result: the question, the answer, who and when
      |
      v
Stage 4: write mission (revise)
  reads the ruling and the critique
  write_set: [docs/feature-x.md]
```

### Pipeline Contract Fields

Two optional fields on `Contract` support pipeline tracking without
breaking the existing schema:

```go
type Contract struct {
    // ... existing fields ...

    // Type is the archetype name.
    Type string `yaml:"type,omitempty" json:"type"`

    // Pipeline is an optional identifier grouping related missions
    // into a sequence. All missions in a pipeline share the same
    // pipeline value. Format is free-form (the leader picks it).
    // Example: "feature-x-2026-04-12".
    Pipeline string `yaml:"pipeline,omitempty" json:"pipeline,omitempty"`

    // DependsOn is an optional list of mission IDs that must be in
    // a terminal status (closed, failed, escalated) before this
    // mission's worker should begin. Advisory -- the store does not
    // block Create on dependency status. The leader or beadle
    // enforces ordering.
    DependsOn []string `yaml:"depends_on,omitempty" json:"depends_on,omitempty"`

    // ... existing fields ...
}
```

**Pipeline field** is a grouping key. `ethos mission list --pipeline
feature-x` filters to all missions in the pipeline. No enforcement
-- the field is metadata for the leader and for beadle's sprint
view.

**DependsOn field** is advisory. `Store.Create` does not refuse a
mission whose dependencies are still open -- the leader may want to
pre-create the full pipeline and let each stage block on its
predecessor at execution time. Beadle can enforce ordering at
orchestration time by checking dependency status before sending the
worker's trigger message.

### Pipeline Query

```bash
# List all missions in a pipeline
ethos mission list --pipeline feature-x-2026-04-12
```

### Pipeline in Practice

```bash
# Create one mission per stage of the design template
ethos pipeline start design \
  --leader claude --worker bwk --evaluator djb \
  --var feature=walk-diff --var target=docs/walk-diff.md

# Query pipeline status, with the ID the command printed
ethos mission list --pipeline <pipeline-id> --json
```

The list returns every mission in the run with its status, type and
dependencies. The leader, or beadle, starts each stage when the one it
depends on has closed with a pass, or has been replaced by a mission
that did.

## Mission Create

```yaml
# The type constrains what is valid.
type: write
leader: claude
worker: mdm
evaluator:
  handle: bwk
context: |
  Mission archetypes are typed subtypes that constrain valid state
  for missions. Motivated by beadle's orchestrator control plane
  and pipeline composition.
write_set:
  - docs/mission-archetypes.md
success_criteria:
  - Design doc defines what a mission archetype is and why typed subtypes matter
budget:
  rounds: 2
  reflection_after_each: true
```

```bash
ethos mission create --file contract.yaml
```

The `write` archetype checks that `context` is non-empty. A contract of
type `implement` whose `leader` equals its `worker` is rejected, because
`implement` requires a delegated worker. A type that no layer has is
rejected too.

### mission show Output

```text
Mission:    m-2026-04-12-020
Type:       write
Status:     open
...
Pipeline:   design-2026-04-12-a3f901
Depends on: m-2026-04-12-019
```

The `Type:` line appears after `Mission:` and before `Status:`.
`Pipeline:` and `Depends on:` appear after `Budget:` when
non-empty. Omitted when empty (no noise for missions outside a
pipeline).

## Defaults for Optional Fields

- An empty `type` is written as `implement` at create time.
- `pipeline` and `depends_on` are optional. A mission without them
  loads, validates and operates as a standalone mission.
- Lint warnings stay advisory for every type.
