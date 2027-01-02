# Mission Pipelines

`ethos pipeline start` is implemented. See
[archetypes-and-pipelines.md](archetypes-and-pipelines.md) for the
user-facing guide.

Pipelines compose typed archetype stages into workflows. A pipeline
is orchestration, not an archetype. The orchestrator (leader or
daemon) holds pipeline state. Ethos stores the declaration and
provides query surfaces; it does not execute stages.

## The Pipe Metaphor

McIlroy's pipes work because each program does one thing, the output
of one program is the input to the next, and the composition is
declared upfront. Mission pipelines apply the same principle to
typed delegation:

- Each stage does one thing (an archetype)
- The output contract of stage N matches the input contract of N+1
- Stages are independent and replaceable
- The pipeline is declared before any stage executes
- Failure at any stage is visible and recoverable

The result artifact (DES-036) is the pipe. Stage N produces a
`Result` with `verdict`, `files_changed`, and `evidence`. Stage N+1
reads those outputs as its `inputs.files` or `context`. The leader
or daemon scaffolds each stage's contract from the previous stage's
result -- the same way a shell connects stdout to stdin.

## Pipeline Declaration

A pipeline is a YAML file on the filesystem. It declares the stages
upfront. Each stage names its archetype, write set, and how it
connects to adjacent stages.

### Storage Layout

| Scope | Path | Git-tracked? |
|-------|------|-------------|
| Repo pipelines | `.punt-labs/ethos/pipelines/<name>.yaml` | Yes |
| Bundle pipelines | `<active bundle>/pipelines/<name>.yaml` | As the bundle is |
| Built-in pipelines | compiled into the `ethos` binary | — |
| Machine pipelines | `~/.punt-labs/ethos/pipelines/<name>.yaml` | No |

The layers are searched in that order. The machine store supplies only
names the binary does not ship: to change a shipped template, put a file of
that name in the repository or a bundle. Under `resolution: repo-only` the
machine store is not read.

### YAML Schema

```yaml
# name must match the filename (without .yaml extension).
# Lowercase, hyphenated.
name: feature

# One-line summary for help text and pipeline list output.
description: "Specify, implement, and demonstrate a feature"

# The situation the template fits, and what a run ends in.
when: "A small feature that needs a written specification first"
ends_with: "A demonstrated change"

# Ordered list of stages. Execution proceeds left to right.
# Each stage becomes a mission when the pipeline is started.
stages:
  - name: spec
    archetype: write
    write_set:
      - "docs/{feature}.md"
    context: "Specify {feature}"
    worker: mdm

  - name: implement
    archetype: implement
    write_set:
      - "internal/{feature}/"
    context: "Implement docs/{feature}.md"
    worker: bwk
    # inputs_from names the upstream stage this one depends on.
    inputs_from: spec

  - name: demo
    archetype: demo
    context: "Run {feature} through its real entry point"
    worker: bwk
    inputs_from: implement
```

### Field Reference

| Field | Required | Description |
|-------|----------|-------------|
| `name` | yes | Pipeline name, matches filename |
| `description` | yes | One-line summary |
| `when` | no | The situation the template fits |
| `ends_with` | no | What a run ends in |
| `stages` | yes | Ordered list, at least 1 entry |
| `stages[].name` | yes | Stage label, unique within the pipeline |
| `stages[].archetype` | one of the two | Archetype name (must exist in the archetype store) |
| `stages[].pipeline` | one of the two | Template the stage starts child runs of, one for each item ([run records](run-record.md#stages-that-start-pipelines)). Such a stage takes only `name`, `description`, `inputs_from` and this |
| `stages[].description` | no | One-line stage label |
| `stages[].write_set` | no | Write set template; `{key}` is expanded at start |
| `stages[].worker` | no | Worker handle; wins over `--worker` and the role |
| `stages[].worker_role` | no | Role whose first team member is the worker |
| `stages[].inputs_from` | no | Name of the upstream stage this stage depends on |
| `stages[].evaluator` | no | Evaluator handle; wins over `--evaluator` and the role |
| `stages[].evaluator_role` | no | Role whose first team member is the evaluator |
| `stages[].budget` | no | Override for the archetype's budget default |
| `stages[].success_criteria` | no | Stage-specific criteria |
| `stages[].context` | no | Stage-specific context template |

A stage's worker is the first of these that is set, and its evaluator the same
way:

1. `--stage-worker stage=handle` (`--stage-evaluator`).
2. The stage's `worker` (`evaluator`) handle.
3. `--worker` (`--evaluator`).
4. The first member holding the stage's `worker_role` (`evaluator_role`) in the
   team named by `team:` in `.punt-labs/ethos.yaml`, else in the team with the
   active bundle's name.

A role that no member holds stops the start before any mission is created. So
does one identity as both worker and evaluator of a stage. A worker and
evaluator who share a role are refused. All thirteen built-in
templates name roles; the stages the leader acts in name `coo` as worker.

### Template Variables

Write set entries, context strings and success criteria may contain
`{feature}` (or any `{key}`) placeholders. The leader supplies values
when the pipeline starts. A variable that a stage uses and that is missing or
blank stops the start:

```bash
ethos pipeline start feature --var feature=walk-diff \
  --leader claude --evaluator djb
```

This creates the first stage's mission, expanding `{feature}` to
`walk-diff`, and records a plan for each later stage. `ethos pipeline
next <run>` creates a later mission once the stage it waits on has
passed. The missions share a `pipeline` field and carry `depends_on`
edges matching the `inputs_from` declarations.

## Pipeline Templates

Pick the template whose `when` line fits the situation.

| Template | Stages | When to use | Ends with |
|----------|--------|-------------|-----------|
| conceive | research, prfaq, critique, decide, revise, land, tracker (7) | A new product or feature idea that nobody has decided to pursue | A PR/FAQ ruled on and merged, and issues for what was approved |
| groom | enumerate, assess, decide, tracker (4) | The whole backlog is stale or unranked, at any time | Every open issue checked, ranked and updated in the tracker |
| shape | story, decide, tracker (3) | One issue is wanted but lacks acceptance criteria or an estimate, and no open question blocks writing them | An issue with a story, criteria and an estimate |
| prototype | prototype, critique, decide, tracker (4) | How it should look or behave is undecided, and a person must see it to rule | Approved screenshots attached to issues as the specification |
| design | design, critique, decide, revise, land, tracker (6) | How it should work inside is undecided: architecture, a protocol or a state machine | An accepted, merged decision record or specification, and issues to build it |
| spike | question, investigate, tracker (3) | One factual question blocks an estimate or a decision, and evidence can answer it | The answer recorded on the issue |
| iterate | close, propose, decide, split, tracker, deliver, accept (7) | One iteration is ending and the next must be chosen | The last iteration closed, every chosen issue delivered and each finished story accepted or reopened |
| build | open, implement, review, fix, demo, pr, land (7) | What to change is known: a ready task, or a bug whose cause is known | A verified merge and a closed issue |
| diagnose | open, investigate, implement, review, fix, demo, pr, land (8) | A bug whose cause is unknown | The cause recorded, the fix merged, the issue closed |
| document | open, write, review, fix, pr, land (6) | Documentation of what already exists; no behaviour changes and nothing is being decided | Merged documentation |
| accept | evidence, decide, tracker (3) | A story split into several tasks, all of them merged | Each acceptance criterion shown met, and the story closed or reopened |
| release | scope, notes, decide, release, tracker (5) | Merged work is ready to publish as a version | A published release and its issues closed |
| monitor | checks, watch, decide, act, tracker (5) | A release or deployment has just gone out | The release confirmed healthy for the stated period, or an incident issue filed that says what was rolled back or held |

## How Stages Connect

Each stage's `context` says where to read what earlier stages left:

- a committed document named by `{target}`;
- a file under `.tmp/{feature}/`, in the same checkout;
- an earlier mission's result, read with `ethos mission results <id>`.

```text
Stage 1 (design)    writes docs/walk-diff.md
      |
      v
Stage 2 (critique)  reads it, writes .tmp/walk-diff/critique.md
      |
      v
Stage 3 (decide)    a person rules; the result records the ruling
      |
      v
Stage 4 (revise)    reads the ruling and the critique
```

The leader (or daemon) performs the connection:

1. Wait for stage N to close with a pass.
2. Merge stage N's work into the run's branch.
3. Start stage N+1's worker.

`pipeline next` makes a later stage's mission only once the stage it waits on
has passed. Ethos also refuses a result or a close on a mission while one it
depends on has not passed, or been replaced by a mission that did. The leader sees the data
flowing between stages and can inspect, modify or halt the pipeline at
any point.

`iterate` ends in two such stages. `deliver` starts one `build` run for each
chosen issue. Once every one of them has passed, `accept` starts one `accept`
run for each story whose tasks are then all merged. The `tracker` stage's result
holds the two lists apart; give each with `--stage`. A stage given `[]` passes
with no run. The accept list in that result is a forecast, because delivery may
add or drop a task. After `deliver` passes, check the tracker and give the
stories as they stand then, adding or removing from the list. Give `accept`
`[]` only when that check finds none.

`accept` waits until every `build` run has passed. When one fails:

1. Run `ethos pipeline next <child-run>`. It prints the command that dispatches
   the replacement of the failed mission.
2. If the issue is dropped instead, `deliver` cannot pass. Start acceptance
   yourself, once for each finished story:
   `ethos pipeline start accept --ticket <story> --var feature=<name> --leader <you>`.

## Contract Fields

Three fields on `Contract` support pipeline tracking (the first two are
also described in `docs/mission-archetypes.md`):

```go
// Pipeline is an optional identifier grouping related missions
// into a sequence. All missions in a pipeline share the same
// pipeline value.
Pipeline string `yaml:"pipeline,omitempty" json:"pipeline,omitempty"`

// DependsOn is an optional list of mission IDs that must close with
// a pass, or be replaced by a mission that did, before this mission
// can take a result or close.
DependsOn []string `yaml:"depends_on,omitempty" json:"depends_on,omitempty"`

// Replaces names a mission of the same pipeline run that ended
// without a pass and that this one stands in for.
Replaces string `yaml:"replaces,omitempty" json:"replaces,omitempty"`
```

`Pipeline` is a grouping key. The store enforces `DependsOn` when a
result is submitted and when a mission is closed: each refuses while a
dependency has not closed with a pass and no replacement has. It does not
block create. `pipeline start` creates the stages that wait on no other, and
`pipeline next` each later one. A
contract that lists the mission it replaces in its own `depends_on` is
refused.

## Pipeline Lifecycle

### Starting

```bash
ethos pipeline start design \
  --var feature=walk-diff --var target=docs/walk-diff.md \
  --leader claude --worker bwk --evaluator djb
```

This reads `design.yaml`, expands templates, creates the first stage's
mission and records a plan for the others, which `ethos pipeline next`
creates one at a time. The pipeline identifier is generated from the pipeline
name, the date and six hex digits: `design-2026-04-12-a3f901`. Each
mission carries this value in its `pipeline` field.

Stage ordering maps to `depends_on`, shown here once every mission
exists:

```text
design   -> (no dependency)
critique -> depends_on: [m-2026-04-12-030]   (the design mission)
decide   -> depends_on: [m-2026-04-12-031]   (the critique mission)
```

### Query

```bash
# List all missions in a pipeline
ethos mission list --pipeline design-2026-04-12-a3f901

# JSON output for scripting
ethos mission list --pipeline design-2026-04-12-a3f901 --json
```

The `--pipeline` filter returns missions ordered by their
dependency chain, with status, type, and current round.

### Advancement

When stage N closes with a pass:

1. Leader reads `ethos mission results <stage-N-id>`
2. Leader merges stage N's work into the run's branch
3. Leader claims stage N+1's mission and spawns its worker

Beadle automates this for daemon-driven pipelines: it watches for
mission close events and triggers the next stage's worker.

## Error Handling

A stage that does not close with a pass halts the pipeline at that stage:
no later stage that depends on it can take a result or close. The one
recovery is a replacement. End the stage, then dispatch a mission with the
run's `pipeline`, the same `depends_on` and `replaces` set to the ended
stage. `pipeline next` and the refusal of a dependent mission print that
command in full.

```bash
ethos mission close <stage-id> --status failed   # or: mission abandon <stage-id> --reason <text>
ethos mission dispatch --pipeline <pipeline-id> --replaces <stage-id> \
  --type <type> --depends-on <predecessor-id> --worker <h> --evaluator <h> \
  --write-set <paths> --criteria <text> --context <text>
```

`mission show` of the ended stage prints `Replaced by:` with each
replacement's state.

### Stage Failure Modes

| Failure | Pipeline effect | Recovery |
|---------|----------------|----------|
| `verdict: fail` | Stage is open until closed, then `failed` | Another round while the budget lasts, else close and replace |
| `verdict: escalate` | Stage is open until closed, then `escalated` | Leader intervenes, then closes and replaces |
| Budget exhausted | Stage cannot advance | Close as `failed` and replace |
| Evaluator rejects | Stage stays at current round | Worker revises in the next round |

### Pipeline Status

A pipeline's status is not stored. Read it from its stages:

| Condition | Pipeline status |
|-----------|----------------|
| Every stage, or its replacement, closed with a pass | Complete |
| A stage ended without a pass and has no replacement | Blocked (at that stage) |
| A stage or replacement is open, and none is blocked | In progress |

```bash
# List the stages and their status
ethos mission list --pipeline design-2026-04-12-a3f901
```

```text
Pipeline: design-2026-04-12-a3f901  (in progress)
  1. design     m-2026-04-12-030  closed   round 2/2  pass
  2. critique   m-2026-04-12-031  open     round 1/1  ---
  3. decide     m-2026-04-12-032  open     round 0/2  ---
```

### No Automatic Retry

Pipelines do not retry failed stages automatically. The leader must
decide: replace the stage or stop the pipeline. Automatic retry hides
failures.

## Pipeline Events in Mission Logs

Pipeline lifecycle events appear in the per-mission JSONL event log.
Each event includes a `pipeline` field in `details` when the mission
belongs to a pipeline.

```json
{"ts":"2026-04-12T09:00:00Z","event":"create","actor":"claude","details":{"pipeline":"design-2026-04-12-a3f901","stage":"design","depends_on":[]}}
{"ts":"2026-04-12T09:30:00Z","event":"close","actor":"claude","details":{"pipeline":"design-2026-04-12-a3f901","stage":"design","verdict":"pass"}}
```

These events allow reconstruction of the full pipeline execution
history from the individual mission logs.

## Worked Example: Design Pipeline

A technical design: write it, critique it, rule on it, merge it and
create the issues that build it.

### Stages

| Stage | Archetype | Write set | What it does |
|-------|-----------|-----------|--------------|
| design | write | `{target}` | Write the decision record or specification |
| critique | review | `.tmp/{feature}/critique.md` | Review the design against the code |
| decide | decide | none | A person rules: accept, accept with changes, revise or reject |
| revise | write | `{target}` | Apply the ruling and record status, person and date |
| land | git | `{target}` | Commit and merge the approved design |
| tracker | tracker | none | Create the issues that build it |

### Starting

```bash
ethos pipeline start design \
  --var feature=walk-diff --var target=docs/walk-diff.md \
  --leader claude --worker bwk --evaluator djb
```

The pipeline ID is the template name, the date and six hex digits, such
as `design-2026-04-12-a3f901`.

## Worked Example: Beadle Email Pipeline

Beadle schedules a meeting by email: check the calendar, find
a free slot, reserve it, notify participants. This is a custom
pipeline, built from shipped archetypes.

### Pipeline Declaration

```yaml
# ~/.punt-labs/ethos/pipelines/schedule-meeting.yaml
name: schedule-meeting
description: "Check calendar, find slot, reserve, and notify"

stages:
  - name: check-schedule
    archetype: task
    worker: beadle
    write_set:
      - ".tmp/calendar/{meeting_id}-availability.md"
    context: "Read {organizer}'s calendar for {date_range}"
    success_criteria:
      - "Calendar availability retrieved for the date range"

  - name: find-slot
    archetype: task
    worker: beadle
    inputs_from: check-schedule
    write_set:
      - ".tmp/calendar/{meeting_id}-slot.md"
    context: "Find a {duration} slot when all participants are free"
    success_criteria:
      - "At least one viable slot identified"
      - "All participant conflicts checked"

  - name: reserve
    archetype: task
    worker: beadle
    inputs_from: find-slot
    write_set:
      - ".tmp/calendar/{meeting_id}.ics"
    context: "Reserve the chosen slot on {organizer}'s calendar"
    success_criteria:
      - "Calendar event created"
      - "ICS file written with correct attendees and time"

  - name: notify
    archetype: task
    worker: beadle
    inputs_from: reserve
    write_set:
      - ".tmp/email/{meeting_id}-invite.eml"
    context: "Send meeting invitation to all participants"
    success_criteria:
      - "Invitation email sent to each participant"
      - "Email contains correct time, location, and agenda"
```

### Starting

```bash
ethos pipeline start schedule-meeting \
  --var organizer=jim \
  --var date_range=2026-04-14..2026-04-18 \
  --var duration=30m \
  --var meeting_id=standup-q2 \
  --leader beadle \
  --evaluator claude
```

Four missions are created, each depending on the one before. Beadle
starts each stage when its dependency closes, and replies to the
original email when all have closed.

## Worked Example: Conceive Pipeline

A new product or feature idea: Working Backwards before engineering.
The PR/FAQ forces product thinking before a line of code is written.

| Stage | Archetype | Write set | What it does |
|-------|-----------|-----------|--------------|
| research | investigate | `{target}` | Gather evidence on the users and the problem |
| prfaq | write | `{target}` | Write the PR/FAQ above the evidence |
| critique | review | `.tmp/{feature}/critique.md` | Review the PR/FAQ |
| decide | decide | none | A person rules: pursue, narrow, revise or stop |
| revise | write | `{target}` | Apply the ruling |
| land | git | `{target}` | Merge the approved PR/FAQ |
| tracker | tracker | none | Create issues for what was approved |

```bash
ethos pipeline start conceive \
  --var feature=auto-suggest --var target=docs/auto-suggest-prfaq.md \
  --leader claude --worker bwk --evaluator djb
```

## Worked Example: Diagnose Pipeline

A bug whose cause is unknown. The pipeline forces investigation before
fixing, and a demonstration before merging.

| Stage | Archetype | Write set | What it does |
|-------|-----------|-----------|--------------|
| open | git | none | Claim the issue and open the branch |
| investigate | investigate | `.tmp/{feature}/cause.md` | Reproduce the bug, find the cause, list siblings |
| implement | implement | `{target}` | Write a failing regression test, then fix |
| review | review | `.tmp/{feature}/review.md` | Review the change |
| fix | implement | `{target}` | Fix what the review found |
| demo | demo | none | Run the change through its real entry point |
| pr | git | `{target}` | Open the pull request and clear its review |
| land | git | none | Merge, verify, record the cause and close the issue |

```bash
ethos pipeline start diagnose \
  --var feature=stale-cache --var target=internal/cache/ \
  --ticket PL-1 --leader claude --worker bwk --evaluator djb
```

## Design Invariants

1. **Pipeline is orchestration, not an archetype.** There is no
   `type: pipeline` in the archetype registry. A pipeline is a
   declaration of how archetype-typed stages compose. Adding a
   pipeline archetype would conflate the thing being composed with
   the composition mechanism.

2. **The orchestrator is the leader, not ethos.** Ethos stores the
   pipeline declaration, creates missions, and provides query
   surfaces. It does not execute stages, advance the pipeline, or
   connect outputs to inputs. The leader (or beadle daemon) does
   that. Ethos is the filesystem and the validation layer; the
   orchestrator is the shell.

3. **Stages are independent missions.** Each stage has its own
   mission ID, write set, evaluator, budget, and result. An ended
   stage can be replaced without affecting the pipeline
   declaration. The pipeline groups them; it does not own them.

4. **The result artifact is the pipe.** No new inter-stage data
   format. The existing `Result` type (DES-036) carries
   `files_changed` and `evidence` from stage N to stage N+1. The
   leader extracts what the next stage needs and populates its
   `inputs`.

5. **Dependencies are enforced at result and close.** A stage takes
   no result and does not close until each mission in its `depends_on`
   has closed with a pass, or has been replaced by one that did. The
   leader may create all stages up front.

6. **No implicit wiring.** The leader explicitly reads stage N's
   result and populates stage N+1's inputs. There is no runtime
   that automatically connects outputs to inputs. Explicit wiring
   means the leader can inspect, transform, or augment the data
   between stages.

## Interaction with Existing Primitives

| Primitive | Interaction |
|-----------|-------------|
| Archetypes (mission-archetypes.md) | Each stage declares an archetype; archetype validation applies per-stage |
| DES-031 (contract) | Pipeline adds `pipeline`, `depends_on` and `replaces` fields |
| DES-032 (conflict) | Write-set conflict check is cross-pipeline: stages in different pipelines can conflict on the same file |
| DES-036 (result artifacts) | Results are the inter-stage data channel; no schema change |
| DES-037 (event log) | Pipeline and stage name appear in event details |
| `mission list` | `--pipeline` filter returns all missions in a pipeline |
| `mission show` | `Pipeline:`, `Depends on:`, `Replaces:` and `Replaced by:` lines appear when non-empty |

## What This Is Not

- **Not a DAG executor.** Pipelines are linear sequences. Fan-out (stage N feeds stages N+1a and
  N+1b in parallel) is a future extension, not in this design.

- **Not a workflow engine.** No conditionals, no loops, no
  branching on verdict. The leader makes those decisions. The
  pipeline declares the happy path.

- **Not stored in the mission store.** The pipeline YAML file is a
  declaration template. Started pipelines are a set of
  missions sharing a `pipeline` field value. There is no separate
  pipeline state file -- the state is derived from the missions.
