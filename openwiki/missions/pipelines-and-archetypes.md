---
type: concept
title: Pipelines and archetypes
description: How pipeline templates expand into one mission contract per stage, how template variables, worker and evaluator defaults and inputs_from dependencies resolve, what depends_on does and does not enforce, and how archetypes add per-type constraints and budget defaults on top of contract validation.
tags: [mission, pipeline, archetype, templates, depends-on]
verified:
  - by: openwiki/0.9.0
    at: 2026-12-16T14:07:37.229Z
sources:
  - id: openwiki-source-b29409267832321d4cef5d29
    resource: repo://cmd/ethos/pipeline.go
  - id: openwiki-source-0c272e1e03574f7a9214ac16
    resource: repo://internal/mission/archetype.go
  - id: openwiki-source-9b2b60c3c6d07da0e34684e1
    resource: repo://internal/mission/filter.go
  - id: openwiki-source-4ecf76922515c67f39cd1606
    resource: repo://internal/mission/mission.go
  - id: openwiki-source-197780d7a1abbef34978c5cd
    resource: repo://internal/mission/pipeline.go
  - id: openwiki-source-d43836e6c22007a9e8ed3a91
    resource: repo://internal/mission/validate.go
generated: { by: "claude-code", at: "2026-12-16T13:32:04.349Z" }
---

# Pipelines and archetypes

A pipeline is a YAML template that creates several related missions at once,
one per stage. An archetype is a named mission type that adds constraints and
a default budget to the base contract rules in
[Mission contracts and lifecycle](contracts-and-lifecycle.md).

## Pipelines

`mission.Pipeline` (`internal/mission/pipeline.go`) has a name, a description
and a list of stages. Each stage has a `name` (unique in the pipeline), an
`archetype`, and optional `worker`, `evaluator`, `write_set`, `inputs_from`,
`budget`, `success_criteria` and `context`.

`PipelineStore` reads `pipelines/<name>.yaml` from three layers, repository
first, then the active bundle, then global. A pipeline name must be a slug
(`^[a-z0-9][a-z0-9-]*$`), and a pipeline with no stages, an empty stage name,
an empty archetype or a duplicate stage name is rejected when loaded.

`ethos seed` ships eight pipelines: `quick`, `docs`, `coverage`, `standard`,
`coe`, `product`, `formal` and `full`.

### Instantiation

`ethos mission pipeline instantiate <name>` takes `--leader` (required),
`--worker` and `--evaluator` defaults, repeatable `--var key=value`, an
optional `--id`, and `--dry-run` to print the contracts without creating them.

1. The command checks that every stage resolves a worker and an evaluator,
   from the stage or the flag, and reports all missing ones in one error.
2. `mission.Instantiate` builds one unsaved contract per stage:
   - the worker and evaluator come from the stage, else from the flag;
   - `{key}` tokens in `write_set`, `context` and `success_criteria` are
     replaced from `--var` (`{{` and `}}` are literal braces; an unknown or
     empty token is an error);
   - the budget comes from the stage, else from the archetype's default;
   - `type` is the stage's archetype, `pipeline` is the pipeline ID
     (`<name>-<YYYY-MM-DD>-<6 hex>` when not given), and `current_round` is 1.
3. The command prints a warning for each stage whose write set grew or shrank
   during expansion, because a `--var` value containing a space becomes two
   paths and widens the write-set claim.
4. Each contract receives its real mission ID and evaluator hash, its
   `depends_on` is set from `inputs_from` to the upstream stage's real ID, and
   it is created.

All stages are created at instantiation. Contracts are created one at a time;
if a later stage fails to create, the earlier stages remain and must be
removed before retrying.

### What `depends_on` enforces

`depends_on` is advisory. The store does not block creating or working a
mission whose dependency is still open. Contract validation checks only that
each entry is a valid mission ID and not the mission itself. `mission list`
uses it to order missions so that a mission appears after the missions it
depends on (`internal/mission/filter.go`). Ordering the work is the leader's
job.

## Archetypes

`mission.Archetype` (`internal/mission/archetype.go`) is loaded from
`archetypes/<name>.yaml`, repository layer first, then global, then the copy
compiled into the binary. The embedded fallback lets a mission with an
archetype load on a machine that never ran `ethos seed`. Fields:

| Field | Effect |
|---|---|
| `budget_default` | budget used when a stage or contract gives none |
| `allow_empty_write_set` | relaxes the non-empty write-set rule (for example for report and review work) |
| `required_fields` | contract fields that must be set |
| `write_set_constraints` | glob patterns every write-set entry must match |
| `extract_into_constraints` | glob patterns every `extract_into` entry must match (DES-052) |
| `require_delegated_worker` | forbids the leader being its own worker; set on code archetypes such as `implement` and `test` |

Ten archetypes ship: `audit`, `design`, `implement`, `inbox`, `investigate`,
`orchestrate`, `report`, `review`, `task` and `test`. A contract's `type`
names its archetype, and `Contract.ValidateWithArchetype` applies these
constraints on top of the 20 numbered base rules and the `round_decisions`
check.

## Related pages

- [Mission contracts and lifecycle](contracts-and-lifecycle.md)
