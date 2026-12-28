---
type: concept
title: Pipelines and archetypes
description: How the twelve built-in pipeline templates (each with when and ends_with) expand into one mission contract per stage, how mission types (archetypes) built into the binary add constraints and budget defaults, how layered lookup resolves both, and how the ethos mission pipeline CLI and /ethos:pipeline plugin command drive instantiation.
tags: [mission, pipeline, archetype, templates, depends-on, instantiate]
verified:
  - by: openwiki/0.9.0
    at: 2026-12-28T08:05:38.863Z
sources:
  - id: openwiki-source-b29409267832321d4cef5d29
    resource: repo://cmd/ethos/pipeline.go
  - id: openwiki-source-9e9e030bc5353019646986c5
    resource: repo://internal/mcp/pipeline_tools.go
  - id: openwiki-source-9d839ae0924257390b8e498a
    resource: repo://internal/mission/archetype_enforce.go
  - id: openwiki-source-0c272e1e03574f7a9214ac16
    resource: repo://internal/mission/archetype.go
  - id: openwiki-source-9b2b60c3c6d07da0e34684e1
    resource: repo://internal/mission/filter.go
  - id: openwiki-source-1835a54002aedc0b24a3bb1a
    resource: repo://internal/mission/layers.go
  - id: openwiki-source-4ecf76922515c67f39cd1606
    resource: repo://internal/mission/mission.go
  - id: openwiki-source-90fdad59e892bbfd8019c2f3
    resource: repo://internal/mission/pathlist.go
  - id: openwiki-source-353549ba6d50676bbf1197fa
    resource: repo://internal/mission/pipeline_create.go
  - id: openwiki-source-197780d7a1abbef34978c5cd
    resource: repo://internal/mission/pipeline.go
  - id: openwiki-source-1939d6891d70969af3389a50
    resource: repo://internal/mission/store.go
  - id: openwiki-source-d43836e6c22007a9e8ed3a91
    resource: repo://internal/mission/validate.go
  - id: openwiki-source-c6035cc47360b304db489ec3
    resource: repo://internal/seed/seed.go
  - id: openwiki-source-093aea112fb09b2854f336cb
    resource: repo://internal/seed/sidecar/archetypes/audit.yaml
  - id: openwiki-source-2f74d6cc46b87a98991c1c58
    resource: repo://internal/seed/sidecar/archetypes/implement.yaml
  - id: openwiki-source-c98b08605e010af85710cb26
    resource: repo://internal/seed/sidecar/archetypes/write.yaml
  - id: openwiki-source-c148d43a0cfb13bfa7b5b076
    resource: repo://internal/seed/sidecar/pipelines.go
  - id: openwiki-source-576009d3c0b68134f4aec6d3
    resource: repo://internal/seed/sidecar/pipelines/build.yaml
  - id: openwiki-source-6025a6592eb80f62a0052abf
    resource: repo://internal/seed/sidecar/pipelines/diagnose.yaml
  - id: openwiki-source-032b90c3400ca489e915c3f4
    resource: repo://plugin/commands/pipeline.md
generated: { by: "openwiki/0.9.0", at: "2026-12-28T08:05:38.863Z" }
---

# Pipelines and archetypes

A pipeline is a YAML template that creates several related missions at once,
one per stage. An archetype (a mission type) is a named set of constraints and
a default budget that sits on top of the base contract rules in
[Mission contracts and lifecycle](contracts-and-lifecycle.md). Both are data:
the binary ships a built-in set, and a repository, bundle or machine can add
or replace entries. See
[Layered stores, bundles and vendor](../concepts/layered-stores-bundles-vendor.md)
for the layering model and
[Enable, seed and host files](../integrations/enable-seed-and-host-files.md)
for how seeding relates to it.

## Where a type or template comes from

`PipelineStore` and `ArchetypeStore` share one `layers` helper
(`internal/mission/layers.go`). For a name, the first layer that has the file
wins:

1. the repository: `<repo>/.punt-labs/ethos/pipelines/` or `archetypes/`;
2. the active bundle's `pipelines/` or `archetypes/`;
3. the copy compiled into the binary (`internal/seed/sidecar`);
4. the machine store, `~/.punt-labs/ethos/pipelines/` or `archetypes/`.

The machine store supplies only names the binary does not ship. A name that
the binary ships is refused there in any letter case, so a case-insensitive
filesystem cannot open a stale machine copy. Under `resolution: repo-only`
the machine layer is not read. A name must be safe to join onto a directory,
and a dangling symlink is an error rather than a fall-through to a lower
layer. To change a shipped template or type, put a file of that name in the
repository or a bundle.

`ethos seed` does not write mission types or templates. It only removes
copies an earlier seed wrote and nobody edited (`seedRetiredContent` in
`internal/seed/seed.go`).

## Pipelines

`mission.Pipeline` (`internal/mission/pipeline.go`) has a `name`,
`description`, optional `when` (the situation the template fits) and
`ends_with` (the deliverable a run ends in), and a list of stages. Each stage
has a `name` (unique in the pipeline), an `archetype`, and optional
`description`, `worker`, `evaluator`, `write_set`, `inputs_from`, `budget`,
`success_criteria` and `context`.

Parsing rejects a name that is not a slug (`^[a-z0-9][a-z0-9-]*$`), an empty
stage list, an empty stage name or archetype, and a duplicate stage name.
`description`, `when` and `ends_with` are folded to a single line, because
every surface prints them in one table row.

### The twelve built-in templates

Twelve pipelines are compiled into the binary, so they work without
`ethos seed`. They replace the earlier set of eight (`quick`, `docs`,
`coverage`, `standard`, `coe`, `product`, `formal`, `full`).

| Pipeline | Stage archetypes, in order | Ends with |
|---|---|---|
| `conceive` | investigate, write, review, decide, write, git, tracker | A PR/FAQ ruled on and merged, and issues for what was approved |
| `groom` | investigate, review, decide, tracker | Every open issue checked, ranked and updated in the tracker |
| `shape` | write, decide, tracker | An issue with a story, criteria and an estimate |
| `prototype` | prototype, review, decide, tracker | Approved screenshots attached to issues as the specification |
| `design` | write, review, decide, write, git, tracker | An accepted, merged decision record or specification, and issues to build it |
| `spike` | write, investigate, tracker | The answer recorded on the issue |
| `iterate` | investigate, write, decide, write, tracker | The last iteration closed and the next one's issues ready |
| `build` | git, implement, review, implement, demo, git, git | A verified merge and a closed issue |
| `diagnose` | git, investigate, implement, review, implement, demo, git, git | The cause recorded, the fix merged, the issue closed |
| `document` | git, write, review, write, git, git | Merged documentation |
| `accept` | demo, decide, tracker | Each acceptance criterion shown met, and the story closed or reopened |
| `release` | investigate, write, decide, git, tracker | A published release and its issues closed |

Each file carries a `when` line, which is the selection guide: for example
`diagnose` fits "a bug whose cause is unknown" and `build` fits "what to
change is known". [`docs/archetypes-and-pipelines.md`](../../docs/archetypes-and-pipelines.md)
lists the stage names, write sets and which of the `{feature}` and `{target}`
variables each template takes.

### Instantiation

```mermaid
flowchart TD
    A["load pipeline and archetype stores"] --> B["ExpandPipeline: check ID, overrides, worker and evaluator per stage"]
    B --> C["Instantiate: one unsaved contract per stage"]
    C --> D["apply stage overrides, context, ticket, budget minutes"]
    D --> E["CheckPipelineMissions: every stage checked, nothing stored"]
    E -->|"dry run"| F["print plan with placeholder IDs"]
    E -->|"real run"| G["CreatePipelineMissions: allocate IDs, create stage by stage"]
```

Caption: the instantiate path. Everything before the create loop is
side-effect free.

`ethos mission pipeline instantiate <name>` (`cmd/ethos/pipeline.go`) takes
`--leader` (required), `--worker` and `--evaluator` defaults, repeatable
`--var key=value`, `--stage-worker stage=handle` and
`--stage-evaluator stage=handle` (repeatable), `--context`, `--ticket`,
`--budget-minutes`, an optional `--id`, and `--dry-run`.

1. `mission.ExpandPipeline` (`internal/mission/pipeline_create.go`) refuses a
   non-slug `--id`, an override naming an unknown stage, an empty handle, a
   negative time box, and any stage that resolves no worker or no evaluator.
   All unresolved stages are reported in one error.
2. `mission.Instantiate` (`internal/mission/pipeline.go`) requires a leader and
   builds one unsaved contract per stage:
   - the worker and evaluator come from the stage, else from the option;
   - `{key}` tokens in `write_set`, `context` and `success_criteria` are
     replaced from `--var` (`{{` and `}}` are literal braces; an unknown or
     empty token is an error);
   - a `write_set` entry whose variable holds several paths, separated by
     commas or whitespace, expands to one entry per path with the entry's own
     prefix kept on each. An entry that expands to no path, or that uses two
     multi-path variables, is an error;
   - the budget comes from the stage, else from the archetype's
     `budget_default` (an archetype that cannot be found leaves it zero);
   - `type` is the stage's archetype, `pipeline` is the pipeline ID
     (`<name>-<YYYY-MM-DD>-<6 hex>` when not given), `current_round` is 1, and
     mission IDs are `m-placeholder-NNN` so no counter slot is spent.
3. `ExpandPipeline` then applies the per-stage overrides, which win over the
   stage and the defaults; appends `--context` after the stage's own context;
   sets the ticket on every contract; and sets `budget.minutes` when
   `--budget-minutes` is positive.
4. The command prints a note to stderr for each stage whose write set grew or
   shrank during expansion (`WriteSetNotes`). A `--var` value with a stray
   space becomes two paths and widens the write-set claim that admission
   control enforces.
5. `CheckPipelineMissions` runs, for every stage, the checks `Store.Create`
   runs before it writes: evaluator resolution, contract and archetype
   validation, self-verification, the write-set overlap scan against open
   missions, and redaction. It also checks that the day's ID counter can issue
   an ID per stage without colliding with a stored mission, and that no stored
   mission already carries the run's pipeline ID. Every failing stage is named
   and nothing is stored. `--dry-run` stops here and prints the contracts with
   placeholder IDs.
6. `CreatePipelineMissions` repeats that check, then creates contracts in
   stage order through the same path as `mission create`. For each stage it
   applies the server-assigned ID, timestamps and evaluator hash, carries the
   pipeline ID across, and re-derives `depends_on` from `inputs_from` using the
   real ID of the upstream stage. The first stage goes through
   `Store.CreateFirstStage`, which refuses a pipeline ID already in use
   atomically under the create lock.

Because of the preflight, a refused stage creates nothing. Only a mission
another process stores between the check and the create loop, or an I/O
failure, can stop the loop part way. Then the earlier stages remain and must
be retired (`ethos mission abandon <id> --reason <text>`) before retrying.

`ethos mission pipeline list` prints `NAME`, `STAGES` and `DESCRIPTION`, with
each template's `when` and `ends_with` under its row; a template that fails to
load becomes a stderr warning rather than aborting the list. `--json` emits
`name`, `description`, `when`, `ends_with` and `stages`. `ethos mission
pipeline show <name>` prints the stages with archetype, worker, evaluator,
`inputs_from` and write set.

### The plugin command

`/ethos:pipeline` (`plugin/commands/pipeline.md`) wraps the same operations
through the `pipeline` MCP tool, whose methods are `list`, `show` and
`instantiate`. Its subcommands are `list` (the default), `show <name>`,
`pick [goal]` and `start <name> [ticket]`.

- `pick` compares the user's goal with each template's `when` line (or its
  description when there is none), recommends one with a one-sentence reason,
  and creates nothing.
- `start` shows the template, asks for the values it cannot know (`vars`,
  workers and evaluators, `ticket`, `context`, `budget_minutes`), runs
  `instantiate` with `dry_run: true`, shows the plan and asks for
  confirmation, and only then runs it for real. Template names are never
  assumed; they come from `list` because templates differ between
  repositories.
- If the real call fails, the command must not retry it. It reports the
  error, points the user to `ethos mission list` (this run's missions carry a
  pipeline ID starting with the template's name and the date) and to
  `ethos mission abandon`, and retries only after the user says they are
  cleared.

### What `depends_on` enforces

`depends_on` is advisory. The store does not block creating or working a
mission whose dependency is still open. Contract validation checks only that
each entry is a valid mission ID and not the mission itself. `mission list`
uses it to order missions so that a mission appears after the missions it
depends on (`internal/mission/filter.go`). Ordering the work is the leader's
job.

## Archetypes

`mission.Archetype` (`internal/mission/archetype.go`) is loaded from
`archetypes/<name>.yaml` through the layers above. The compiled-in copy lets a
mission with an archetype load on a machine that never ran `ethos seed`, and
it is what answers for a shipped name even if the machine store holds an older
seeded file. `LoadLayer` also reports which layer answered (`repo-local`,
`bundle`, `embedded` or `global`), which `ethos doctor` uses to point at a
stale or shadowing file. Fields:

| Field | Effect |
|---|---|
| `budget_default` | budget used when a stage or contract gives none |
| `allow_empty_write_set` | relaxes the non-empty write-set rule (for example for decisions, demos and tracker work) |
| `required_fields` | contract fields that must be set, as dotted paths such as `context` or `inputs.files` |
| `write_set_constraints` | glob patterns every non-directory write-set entry must match |
| `extract_into_constraints` | glob patterns every `extract_into` entry must match (DES-052) |
| `require_delegated_worker` | forbids the leader being its own worker, so code is written by a delegated specialist |

### Built-in types

The binary embeds sixteen archetype files. Eleven are current, named for what
the stage produces:

| Archetype | Default rounds | Write set | Required fields |
|---|---|---|---|
| `write` | 2 | required | `context` |
| `prototype` | 2 | required | `context` |
| `implement` | 3 | required | none; `require_delegated_worker` is set |
| `investigate` | 2 | required | `context` |
| `review` | 1 | required | `context` |
| `demo` | 1 | may be empty | `context` |
| `decide` | 2 | may be empty | `context` |
| `tracker` | 2 | may be empty | `context` |
| `git` | 3 | may be empty | `context` |
| `task` | 3 | required | `context` |
| `inbox` | 1 | may be empty | none |

Five older types, `audit`, `design`, `orchestrate`, `report` and `test`, are
listed in `sidecar.RetiredArchetypes`. Their files stay embedded so a stored
mission of that type still loads under the rules it was created with, but
`ArchetypeStore.List` omits them and `Exists` refuses them for a new mission
unless the repository or active bundle holds a file of that name. `implement`
is the only built-in that sets `require_delegated_worker`, and none of the
built-ins restricts write-set globs.

### Where archetype rules apply

A contract's `type` names its archetype. `Store.validateContract` loads it and
calls `Contract.ValidateWithArchetype`, which runs the `round_decisions` check
and the 21 numbered base rules, relaxing the non-empty write-set rule when the
archetype allows an empty write set. A type that no layer knows falls back to
plain `Validate`; a type whose file exists but cannot be parsed is an error
instead of silently swapping rules.

The remaining families are enforced by `enforceArchetypeConstraints`
(`internal/mission/archetype_enforce.go`) at create time only: write-set globs
(directory entries ending in `/` are exempt), `extract_into` globs, required
fields and `require_delegated_worker`. Delegation is checked only when both
leader and worker are set.

## Extension points

- Add or override a pipeline or archetype by dropping a YAML file in the
  repository's `.punt-labs/ethos/` tree or in a bundle. Add a machine-wide
  one only for a name the binary does not ship.
- A new stage worker or evaluator needs no code: set `worker` or `evaluator`
  on the stage, or pass `--stage-worker` and `--stage-evaluator`.

## Tests to read

`internal/mission/pipeline_test.go` covers loading, expansion, multi-path
variables and instantiation; `internal/mission/archetype_enforce_test.go`
covers the constraint families, including that `ValidateWithArchetype` does
not enforce the delegated-worker rule; `internal/mission/builtin_test.go`
covers the retired and embedded sets; `internal/mcp/pipeline_tools_test.go`
covers the `pipeline` MCP tool.

## Related pages

- [Mission contracts and lifecycle](contracts-and-lifecycle.md)
- [Layered stores, bundles and vendor](../concepts/layered-stores-bundles-vendor.md)
- [Enable, seed and host files](../integrations/enable-seed-and-host-files.md)
