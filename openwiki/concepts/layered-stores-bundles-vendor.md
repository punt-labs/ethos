---
type: concept
title: Layered stores, roles, teams, bundles and vendoring
description: How ethos resolves identities, attributes, roles and teams across repository, bundle and global layers; what repo-only resolution changes; how team bundles are activated; and how vendoring copies a complete, self-standing identity set into a repository.
tags: [layers, roles, teams, bundles, vendor, repo-only, config]
verified:
  - by: openwiki/0.9.0
    at: 2026-12-28T08:05:38.863Z
sources:
  - id: openwiki-source-6c30c7a99bfb31df50b2887e
    resource: repo://cmd/ethos/seed_test.go
  - id: openwiki-source-f2e16e824aa1f6d11ac21be5
    resource: repo://cmd/ethos/subprocess_test.go
  - id: openwiki-source-d85581bfddd5c0248d059463
    resource: repo://internal/bundle/resolve_test.go
  - id: openwiki-source-2ba27d01b04ebafabb7c9dbe
    resource: repo://internal/bundle/resolve.go
  - id: openwiki-source-0c272e1e03574f7a9214ac16
    resource: repo://internal/mission/archetype.go
  - id: openwiki-source-ce46fb4157b761f153716229
    resource: repo://internal/mission/builtin_test.go
  - id: openwiki-source-06d5ec73509bdfd121f4c955
    resource: repo://internal/mission/layers_test.go
  - id: openwiki-source-1835a54002aedc0b24a3bb1a
    resource: repo://internal/mission/layers.go
  - id: openwiki-source-6132a354bca22dcd35369f48
    resource: repo://internal/mission/machine.go
  - id: openwiki-source-197780d7a1abbef34978c5cd
    resource: repo://internal/mission/pipeline.go
  - id: openwiki-source-1f5ca011f6656fd7a46f5b3e
    resource: repo://internal/repomiss/repomiss.go
  - id: openwiki-source-b8e5a9529362d2f7297aeb1e
    resource: repo://internal/resolve/resolve.go
  - id: openwiki-source-cbaf02fe1ba5648ab41eb713
    resource: repo://internal/role/role.go
  - id: openwiki-source-ee62f2ee28f85556361742d0
    resource: repo://internal/seed/seed_test.go
  - id: openwiki-source-84ae629cc159f5487985821f
    resource: repo://internal/seed/sidecar/bundles/foundation/teams/foundation.yaml
  - id: openwiki-source-c148d43a0cfb13bfa7b5b076
    resource: repo://internal/seed/sidecar/pipelines.go
  - id: openwiki-source-ec019fe84fb26d998b1c06fd
    resource: repo://internal/team/store.go
  - id: openwiki-source-7ad055829770d5d3aeb2d6fa
    resource: repo://internal/team/team.go
  - id: openwiki-source-0675dd45b89fbe3a0bc78473
    resource: repo://internal/vendor/closure.go
  - id: openwiki-source-1c1f3dd4d0340812b705b6ea
    resource: repo://internal/vendor/vendor.go
generated: { by: "openwiki/0.9.0", at: "2026-12-28T08:05:38.863Z" }
---

# Layered stores, roles, teams, bundles and vendoring

Identity-side content (identities, attributes, roles, teams) lives in stores
that read from up to three layers, in this order; mission types and pipeline
templates add a built-in layer, described below:

1. **Repository** — `.punt-labs/ethos/` in the store root, git-tracked.
2. **Active bundle** — a read-only tree of content selected by `active_bundle`.
3. **Global** — `~/.punt-labs/ethos/`, the user's machine-wide store.

Identities, the three attribute kinds, roles and teams each have a layered store
(`identity.LayeredStore`, `role.LayeredStore`, `team.LayeredStore`). The bundle
layer is read-only; writes go to the repository layer when one exists. The
first layer that holds a record supplies it; a parse error in a layer is
reported, not skipped.

## Repository configuration

`.punt-labs/ethos.yaml` holds `resolve.RepoConfig`:

| Field | Meaning |
|---|---|
| `agent` | Default agent identity handle for the repository |
| `team` | Team that owns the repository |
| `active_bundle` | Name of the active team bundle |
| `checks` | Check-set slug, or `none` |
| `resolution` | `layered` (default) or `repo-only` |
| `record` | Trace placement: `blame` (default) or `full` |
| `max_delegation_depth` | Ceiling on the delegation chain admitted by the PreToolUse hook; 0 means the package default |
| `tracker` | Free text naming the issue tracker; a single line, never interpreted by ethos |

Loading rejects unknown values and wrong types.

## Layered versus repo-only resolution

`resolution: layered` keeps the global tail, so anything the repository lacks
resolves from the user's home store. `resolution: repo-only` (DES-057) drops the
global tail: the repository layer is authoritative, and a missing handle or
attribute fails loudly instead of resolving from someone's home directory. The
ethos repository itself runs repo-only, with the `engineering` team closure
vendored under `.punt-labs/ethos/`.

One exception keeps repo-only usable: the person running ethos is not
repository data, so caller lookups (`whoami`) still fall back to the global
store. See [Identities, attributes and resolution](identity-and-resolution.md).

`bundle.VerifyRepoOnly` enforces two preconditions at startup, both fatal
rather than a silent degrade to the global tail: the repository must have some
layer of its own (a `.punt-labs/ethos/` store or a bundle), and the active
bundle must not be a global one, because a bundle in the user's home does not
travel with the checkout. A global bundle must be vendored under
`.punt-labs/ethos-bundles/` instead. Policy is captured once per operation:
`bundle.ResolveRootFromConfig` takes an already-read `RepoConfig`, so an
in-flight operation keeps the configuration it validated even if the file
changes before its stores are built.

Missing references are reported with one shared type. `internal/repomiss`
defines `MissingRef` (kind, slug, path) and `ErrIncompleteRepoSet` (a handle and
its missing references). It is a dependency-free leaf so that the stores that
produce misses during live resolution and `vendor` and `doctor`, which verify
completeness, share one type without an import cycle.

## Roles and teams

A role (`internal/role`, `roles/<name>.yaml`) has a name, an optional model
(`opus`, `sonnet`, `haiku`, `fable`, `inherit`, or a full `claude-*` id), a
check-set reference, responsibilities, permissions, tools, safety constraints
and an output format.

A team (`internal/team`, `teams/<name>.yaml`) has a name, the repositories it
covers, members (each an identity bound to a role), and directed
collaborations between roles of type `reports_to`, `collaborates_with` or
`delegates_to`. `team.Store.Save` validates referential integrity before
writing: every member's identity and role must exist, and a duplicate member is
rejected. It creates the file exclusively, so saving over an existing team
fails.

## Team bundles

A team bundle (`internal/bundle`, DES-051) is a self-contained tree of ethos
content: identities, attributes, roles, teams, pipelines and archetypes.
`bundle.ResolveActive` picks the active bundle:

1. If `active_bundle` is set, the repository copy at
   `.punt-labs/ethos-bundles/<name>/` wins over the global copy at
   `~/.punt-labs/ethos/bundles/<name>/`. If neither exists, it is an error
   wrapping `ErrActiveNotFound`; ethos does not silently fall back.
2. If `active_bundle` is unset and `.punt-labs/ethos/` is a directory, a
   synthetic legacy bundle preserves the older two-layer behavior.
3. Otherwise there is no bundle.

`bundle.List` shows repository bundles, then global ones, then the legacy
directory, sorted by name within each source; a repository and a global bundle
with the same name both appear. A broken bundle directory is skipped with a
warning on stderr rather than failing the listing. When the active bundle is
the synthetic legacy one, `ResolveRootFromConfig` returns no bundle root,
because `.punt-labs/ethos/` already serves as the repository layer.

### The foundation bundle

`ethos seed` ships one bundle, `foundation`, a general-purpose CEO/COO starter
team, and deposits it under `~/.punt-labs/ethos/bundles/foundation/`. Its team
now has eight seats: `ceo`, `coo`, `product`, `designer`, `architect`,
`implementer`, `reviewer` and `security-reviewer`, each bound to a
`foundation-*` identity. The `product` and `designer` seats are the newer
additions; both report to `coo`, and `designer` also `collaborates_with`
`product`. The `gstack` bundle and its pipelines are gone: seed no longer
deposits anything named for it, retires skill copies it once wrote (reporting
them as "removed (no longer seeded)"), and a repository whose `active_bundle`
still names an unshipped bundle gets a warning that points at
`ethos team activate foundation`. `seed.ShipsBundle` is true only for
`foundation`.

## Mission types and pipeline templates

Mission archetypes (the "types") and pipeline templates are layered too, but
with a fourth layer: the content compiled into the binary
(`internal/seed/sidecar`, embedded `archetypes/*.yaml` and `pipelines/*.yaml`).
`ArchetypeStore` and `PipelineStore` in `internal/mission` resolve a name in
this order:

1. **Repository** — `<repo>/.punt-labs/ethos/{archetypes,pipelines}/`.
2. **Active bundle** — the bundle's `archetypes/` or `pipelines/` directory.
3. **Built-in** — the set embedded in the binary. `LoadLayer` reports this
   layer as `embedded`.
4. **Machine** — `~/.punt-labs/ethos/…`, which supplies only names the binary
   does *not* ship.

Because of the built-in layer, a host that never ran `ethos seed` still creates
missions of the shipped types and runs the shipped templates. A repository or
bundle file can override a shipped name; a machine file cannot, and the refusal
is case-insensitive so a case-folding filesystem cannot smuggle in a copy
(any earlier-seeded machine copy is ignored). `List` returns each name once in
that layer order, and `Exists` agrees with `Load` for the built-ins. The layer
a type came from (`repo-local`, `bundle`, `embedded`, `global`) is available to
callers such as `ethos doctor`.

Retired types (`audit`, `design`, `orchestrate`, `report`, `test`) stay
embedded so already-stored missions still load under the rules they were
created with, but `Exists` and `List` do not offer them to new missions unless
the repository or bundle holds a file of that name. Seed does not write them.

The machine layer is decided on every call, not at construction.
`machineLayer` re-reads `.punt-labs/ethos.yaml` (then `ethos/config.yaml`) and
drops the machine store when `resolution` is `repo-only`, so a long-lived
process such as the MCP server follows a config that changes after it started.
If the config cannot be read, is a dangling symlink, does not parse, or names an
unknown resolution, lookups that would need the machine layer return an error
instead of a shorter list. `internal/mission` cannot import `resolve` (an import
cycle through `session`), so it carries its own parser, kept in step by a
parity test. See [Pipelines and archetypes](../missions/pipelines-and-archetypes.md).

## Schema registry

`internal/schema` publishes the field shape of identities, roles and teams from
one registry. Field names and required-ness are read from the Go structs by
reflection; the registry adds descriptions, enums, type labels and patterns.
The CLI `schema` subcommands, the MCP tool input schemas, `validate-content`
and the seeded READMEs all read it, so the field set cannot diverge between
surfaces. Enums such as role model aliases and team collaboration types are
read from slices in their own packages.

## Vendoring

`ethos vendor` (`internal/vendor`, DES-057 Part B) copies a complete identity
set into a repository's `.punt-labs/ethos/` so it resolves on a machine with no
global store. Unlike `ethos export`, which converts one identity into a foreign
format and drops roles, teams and extensions, vendor copies native files and
follows references to a fixed point.

The closure walk follows these edges from the seed handles:

- identity → personality, writing style, talents, check set
- identity → its extension base files (never `.local.yaml` overlays)
- identity → every team that contains it (the reverse edge)
- team → member identities and member roles
- role → check set

Check sets are leaves and there is no team-to-team edge, so the walk
terminates. The reverse edge is required: without it, vendoring one identity
would copy a team file that names members the vendored layer does not hold,
and the team would fail to validate. Because the closure pulls the whole
connected component of the team graph, vendoring one identity can copy most of
a roster. The command therefore plans by default and writes only with
`--apply`. `--prune` removes managed files the closure no longer contains.

Seeds come from explicit handles, `--team`, or `--all`. A credential guard
inspects extension values before copying; `AllowExtKeys` overrides it per
`<namespace>/<key>`. The manifest `.vendor.yaml` records what was vendored and
from where; it is the authority later used to report `MissingExt` and
incomplete sets. To refresh the ethos repository's own set:
`ethos vendor --team engineering --apply --prune`.

## Related pages

- [Identities, attributes and resolution](identity-and-resolution.md)
- [Enable, disable, seed and host-file writers](../integrations/enable-seed-and-host-files.md)
- [Pipelines and archetypes](../missions/pipelines-and-archetypes.md)
