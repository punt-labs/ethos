---
type: concept
title: Layered stores, roles, teams, bundles and vendoring
description: How ethos resolves identities, attributes, roles and teams across repository, bundle and global layers; what repo-only resolution changes; how team bundles are activated; and how vendoring copies a complete, self-standing identity set into a repository.
tags: [layers, roles, teams, bundles, vendor, repo-only, config]
verified:
  - by: openwiki/0.9.0
    at: 2026-12-28T21:55:43.843Z
sources:
  - id: openwiki-source-2ba27d01b04ebafabb7c9dbe
    resource: repo://internal/bundle/resolve.go
  - id: openwiki-source-1f5ca011f6656fd7a46f5b3e
    resource: repo://internal/repomiss/repomiss.go
  - id: openwiki-source-e7978a4e241934a0c40ece60
    resource: repo://internal/resolve/config.go
  - id: openwiki-source-b8e5a9529362d2f7297aeb1e
    resource: repo://internal/resolve/resolve.go
  - id: openwiki-source-cbaf02fe1ba5648ab41eb713
    resource: repo://internal/role/role.go
  - id: openwiki-source-ec019fe84fb26d998b1c06fd
    resource: repo://internal/team/store.go
  - id: openwiki-source-7ad055829770d5d3aeb2d6fa
    resource: repo://internal/team/team.go
  - id: openwiki-source-0675dd45b89fbe3a0bc78473
    resource: repo://internal/vendor/closure.go
  - id: openwiki-source-1c1f3dd4d0340812b705b6ea
    resource: repo://internal/vendor/vendor.go
generated: { by: "claude-code", at: "2026-12-28T21:55:43.843Z" }
---

# Layered stores, roles, teams, bundles and vendoring

Most ethos content lives in stores that read from up to three layers, in this
order:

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
| `tracker` | One line of free text naming where the repository tracks work |

Loading rejects unknown values and wrong types. `tracker` is stored for agents
to read and is never interpreted: the only checks are that it is a string and
holds no line break (`checkTracker`, `validateTrackerNode`).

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
