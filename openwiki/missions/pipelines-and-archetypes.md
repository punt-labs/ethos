---
type: concept
title: Pipelines and mission types
description: How pipeline templates built into the binary expand into one mission contract per stage, how layers override them, what the pipeline command and MCP tool check before creating anything, what depends_on does and does not enforce, and how mission types add per-type constraints and budget defaults on top of contract validation.
tags: [mission, pipeline, archetype, mission-type, templates, depends-on]
verified:
  - by: openwiki/0.9.0
    at: 2026-12-28T21:55:43.843Z
sources:
  - id: openwiki-source-bae8e236596c1e9ddfbd6f50
    resource: repo://cmd/ethos/pipeline_pick.go
  - id: openwiki-source-b29409267832321d4cef5d29
    resource: repo://cmd/ethos/pipeline.go
  - id: openwiki-source-0c272e1e03574f7a9214ac16
    resource: repo://internal/mission/archetype.go
  - id: openwiki-source-9b2b60c3c6d07da0e34684e1
    resource: repo://internal/mission/filter.go
  - id: openwiki-source-1835a54002aedc0b24a3bb1a
    resource: repo://internal/mission/layers.go
  - id: openwiki-source-6132a354bca22dcd35369f48
    resource: repo://internal/mission/machine.go
  - id: openwiki-source-4ecf76922515c67f39cd1606
    resource: repo://internal/mission/mission.go
  - id: openwiki-source-353549ba6d50676bbf1197fa
    resource: repo://internal/mission/pipeline_create.go
  - id: openwiki-source-197780d7a1abbef34978c5cd
    resource: repo://internal/mission/pipeline.go
  - id: openwiki-source-1939d6891d70969af3389a50
    resource: repo://internal/mission/store.go
  - id: openwiki-source-d43836e6c22007a9e8ed3a91
    resource: repo://internal/mission/validate.go
  - id: openwiki-source-5e3cb9ce0f0a393fba0b5833
    resource: repo://internal/seed/sidecar/archetypes.go
  - id: openwiki-source-c148d43a0cfb13bfa7b5b076
    resource: repo://internal/seed/sidecar/pipelines.go
generated: { by: "claude-code", at: "2026-12-28T21:55:43.843Z" }
---

# Pipelines and mission types

A pipeline is a YAML template that creates several related missions at once,
one per stage. A mission type (an "archetype" in the code and in YAML) is a
named kind of mission that adds constraints and a default budget to the base
contract rules in
[Mission contracts and lifecycle](contracts-and-lifecycle.md). Both are
compiled into the binary; `ethos seed` writes neither.

## Where templates and types come from

`PipelineStore` and `ArchetypeStore` share one layered lookup
(`internal/mission/layers.go`). A name is answered by the first layer that
has it:

1. the repository, `.punt-labs/ethos/pipelines/` or `archetypes/`;
2. the active bundle's directory of the same name;
3. the built-in set embedded in the binary
   (`internal/seed/sidecar/pipelines`, `internal/seed/sidecar/archetypes`);
4. the machine store, `~/.punt-labs/ethos/`.

The machine store supplies only names the binary does not ship. A name the
binary ships, in any letter case, is refused there, so a stale copy an older
`ethos seed` wrote can never shadow the built-in one. A repository that
resolves repo-only skips the machine layer. When the repository's
configuration cannot be read or names an unknown resolution, the lookup
fails: a repository that may be repo-only is never answered from the machine
store (`machineLayer`, `internal/mission/machine.go`). The active bundle is resolved on each lookup, so a
long-running process follows the repository's configuration.

A file a layer holds but the store will not read is an error, not a miss:
a `.yml` file where `.yaml` is expected, a dangling symlink, or a name that
could leave its directory. `List` still returns the names that load and
reports the refused files beside them.

## Pipelines

`mission.Pipeline` (`internal/mission/pipeline.go`) has a `name`, a
`description`, an optional `when` (the situation the template fits), an
optional `ends_with` (the deliverable a run ends in) and a list of stages.
Each stage has a `name` (unique in the pipeline), an `archetype`, and
optional `description`, `worker`, `evaluator`, `write_set`, `inputs_from`,
`budget`, `success_criteria` and `context`.

A pipeline name must be a slug (`^[a-z0-9][a-z0-9-]*$`) and must equal its
file name. A pipeline with no stages, an empty stage name, an empty
archetype or a duplicate stage name is rejected when loaded.

Twelve templates are built in. Each states the situation it fits:

| Pipeline | When | Ends with |
|---|---|---|
| `accept` | a story split into several tasks, all merged | each acceptance criterion shown met |
| `build` | what to change is known | a verified merge and a closed issue |
| `conceive` | a new idea nobody has decided to pursue | a PR/FAQ ruled on and merged |
| `design` | how it should work inside is undecided | an accepted decision record or specification |
| `diagnose` | a bug whose cause is unknown | the cause recorded and the fix merged |
| `document` | documentation of what already exists | merged documentation |
| `groom` | the backlog is stale or unranked | every open issue checked and ranked |
| `iterate` | one iteration is ending | the next iteration's issues ready |
| `prototype` | how it should look is undecided | approved screenshots attached to issues |
| `release` | merged work is ready to publish | a published release |
| `shape` | an issue lacks criteria or an estimate | an issue with a story, criteria and an estimate |
| `spike` | one factual question blocks a decision | the answer recorded on the issue |

The built-in templates are straight chains: each stage's `inputs_from` names
the stage before it. `build`, for example, runs open, implement, review, fix,
demo, pr, land. Templates are tracker-neutral: a stage that touches the issue
tracker reads the `tracker` line of `.punt-labs/ethos.yaml` and works the
tracker out from the repository when the line is absent.

### Commands

`pipeline` is a top-level command in the Mission group
(`cmd/ethos/pipeline.go`), and the MCP `pipeline` tool offers the same
`list`, `show` and `start`:

- `ethos pipeline list` prints every template that loads, with its `when`
  and `ends_with`, then exits 1 naming any file that did not load.
- `ethos pipeline pick` prints one row per template that has a `when` line,
  sorted by name. It is the table `ethos enable` writes into the deposited
  guide (see
  [Enable, seed and host files](../integrations/enable-seed-and-host-files.md)).
- `ethos pipeline show <name>` prints a template's stages.
- `ethos pipeline start <name>` creates one mission per stage.

The plugin's `/ethos:pipeline` slash command drives the same operations.

### Starting a run

`pipeline start` takes `--leader` (required), `--worker` and `--evaluator`
defaults, repeatable `--stage-worker stage=handle` and
`--stage-evaluator stage=handle`, repeatable `--var key=value`, `--context`,
`--ticket`, `--budget-minutes`, an optional `--id`, and `--dry-run`. The MCP
arguments are `stage_workers`, `stage_evaluators`, `vars`, `context`,
`ticket`, `budget_minutes`, `id` and `dry_run`.

1. `mission.ExpandPipeline` checks the run ID is a slug, refuses a stage
   override that names no stage or carries an empty handle, and reports every
   stage that resolves no worker or evaluator in one error.
2. `mission.Instantiate` builds one unsaved contract per stage:
   - the worker and evaluator come from the stage, else from the default; a
     per-stage override then wins over both;
   - `{key}` tokens in `write_set`, `context` and `success_criteria` are
     replaced from the variables (`{{` and `}}` are literal braces; an
     unknown or empty token is an error);
   - a variable holding several paths yields one write-set entry per path,
     with the rest of the entry repeated around each; an entry that expands
     to no path is an error;
   - the budget comes from the stage, else from the mission type's default;
   - `type` is the stage's archetype, `pipeline` is the run ID
     (`<name>-<YYYY-MM-DD>-<6 hex>` when not given), and `current_round` is 1.
   The shared `context` is appended to each stage's own, and `ticket` and
   `budget_minutes` are set on every stage.
3. The command prints a note for each stage whose write set grew or shrank
   during expansion, because a variable value containing a space becomes two
   paths and widens the claim.
4. `mission.CheckPipelineMissions` runs, for every stage, the checks
   `Store.Create` runs before it writes: evaluator resolution, contract
   validation, mission-type constraints, the write-set overlap scan against
   open missions, and the redaction of the record. It also checks that the
   day's ID counter has an ID for every stage, that the counter will not
   issue an ID already stored, and that no stored mission already carries the
   run ID. It stores nothing and allocates no ID. Every failing stage is
   named, and one failure creates no mission at all.
5. `--dry-run` stops there and prints the contracts. Otherwise
   `mission.CreatePipelineMissions` stores the contracts in stage order, each
   with its real ID, its evaluator hash and a `depends_on` re-derived from
   `inputs_from`.

After the checks pass, only a mission another process stores in the
meantime, or an I/O failure, can stop creation part way. The earlier stages
then remain and must be abandoned before retrying.

Stages of one run never conflict with each other on write sets, because the
overlap scan skips missions that share the run's pipeline ID. Two different
runs whose stages claim the same file do conflict, and the second is refused.

Starting a run binds no agent spawn to a mission. The leader runs
`ethos mission claim <id>` just before spawning a stage's worker. To change
one stage's contract before its worker starts, abandon that stage's mission
and dispatch a replacement with the run's `pipeline` ID and the same
`depends_on`.

### What `depends_on` enforces

`depends_on` is advisory. The store does not block creating or working a
mission whose dependency is still open. Contract validation checks only that
each entry is a valid mission ID and not the mission itself. `mission list`
uses it to order missions so that a mission appears after the missions it
depends on (`internal/mission/filter.go`). The built-in templates tell each
stage's worker to check that the mission it depends on closed with a pass;
ordering the work is the leader's job.

## Mission types

`mission.Archetype` (`internal/mission/archetype.go`) is loaded from
`archetypes/<name>.yaml` through the layers above. `LoadLayer` also reports
which layer answered (`repo-local`, `bundle`, `embedded` or `global`), which
`ethos doctor` uses to say where a shadowing type lives. Fields:

| Field | Effect |
|---|---|
| `budget_default` | budget used when a stage or contract gives none |
| `allow_empty_write_set` | relaxes the non-empty write-set rule |
| `required_fields` | contract fields that must be set |
| `write_set_constraints` | glob patterns every write-set entry must match |
| `extract_into_constraints` | glob patterns every `extract_into` entry must match (DES-052) |
| `require_delegated_worker` | forbids the leader being its own worker; set on `implement` |

Eleven current types are built in: `decide`, `demo`, `git`, `implement`,
`inbox`, `investigate`, `prototype`, `review`, `task`, `tracker` and `write`.
`decide`, `demo`, `git`, `inbox` and `tracker` allow an empty write set.

Five retired types stay compiled in: `audit`, `design`, `orchestrate`,
`report` and `test` (`sidecar.RetiredArchetypes`). `Load` still reads them,
so a stored mission keeps the rules it was created with. `Exists` and `List`
leave them out, so a new mission cannot use one unless the repository or the
active bundle holds its file.

A contract's `type` names its mission type, and
`Contract.ValidateWithArchetype` applies these constraints on top of the 21
numbered base rules and the `round_decisions` check. Every mission store
reads types through one store (`hook.ArchetypeStore`), so a mission is read
back under the type it was created with.

## Related pages

- [Mission contracts and lifecycle](contracts-and-lifecycle.md)
- [Enable, seed and host files](../integrations/enable-seed-and-host-files.md)
