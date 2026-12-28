---
type: concept
title: Identities, attributes and resolution
description: The identity record shared by humans and agents, the markdown attribute files it references, tool-scoped extensions with local overlays, layered loading, and the four-step chain that decides which identity the caller is.
tags: [identity, attributes, extensions, resolution, whoami]
verified:
  - by: openwiki/0.9.0
    at: 2026-12-28T08:05:38.863Z
sources:
  - id: openwiki-source-b68fdc444c814a9b82482906
    resource: repo://.punt-labs/ethos/CLAUDE.md
  - id: openwiki-source-e581f4b5ac9c6b57e6ec5f50
    resource: repo://internal/autorepair/step_overlays.go
  - id: openwiki-source-3c9f139c14cd0c6e7860a2ad
    resource: repo://internal/identity/caller.go
  - id: openwiki-source-556688988a567d79837819d6
    resource: repo://internal/identity/ext.go
  - id: openwiki-source-f28380cb33e633dc4a57c0a2
    resource: repo://internal/identity/identity.go
  - id: openwiki-source-35aa1f122c9704fabb8935fa
    resource: repo://internal/identity/layered.go
  - id: openwiki-source-a08014527a1db807bd36fb6a
    resource: repo://internal/identity/overlay_relocate.go
  - id: openwiki-source-e7978a4e241934a0c40ece60
    resource: repo://internal/resolve/config.go
  - id: openwiki-source-b8e5a9529362d2f7297aeb1e
    resource: repo://internal/resolve/resolve.go
generated: { by: "openwiki/0.9.0", at: "2026-12-28T08:05:38.863Z" }
---

# Identities, attributes and resolution

An identity binds a name and handle to the channels other tools read: email
(Beadle), GitHub handle (Biff), a Claude Code agent file, a writing style, a
personality and talents. Humans and agents use the same schema; `kind` is the
only structural difference.

## The identity record

`identity.Identity` (`internal/identity/identity.go`) is stored as
`identities/<handle>.yaml`. Persisted fields:

| Field | Meaning |
|---|---|
| `name`, `handle`, `kind` | Display name, unique handle, `human` or `agent` |
| `email`, `github` | Beadle and Biff bindings |
| `agent` | Path to the Claude Code agent definition |
| `checks` | Project-defined check policy reference |
| `writing_style`, `personality` | Slugs of attribute files |
| `talents` | List of talent slugs |
| `skills` | Extra Claude Code skills preloaded into the generated agent, on top of `baseline-ops` |

`Store.Load` also fills fields that are never persisted: the resolved content of
the writing style, personality and each talent (positionally indexed),
`Warnings` for missing attribute files, `MissingExt` for vendored extension
files the repository lacks, and `Ext`, the merged extension data. Loading with
`Reference(true)` skips attribute content.

The design rule "no consumer-specific fields" means ethos never adds a field for
Vox, Beadle or Biff. Tools store their own data through extensions.

## Attribute files

`internal/attribute` provides CRUD for three kinds of named markdown files:

| Kind | Directory | CLI noun |
|---|---|---|
| Talents | `talents/` | `talent` |
| Personalities | `personalities/` | `personality` |
| Writing styles | `writing-styles/` | `writing-style` |

The markdown files are the authority on their content. Hooks may restructure
them for a persona block (strip a leading heading, fold the first paragraph,
list talents as slugs) but must not summarize away their meaning.

## Extensions

An extension is a tool-scoped key/value namespace stored at
`identities/<handle>.ext/<namespace>.yaml`. Limits are enforced on write:
namespace names match `^[a-z][a-z0-9-]*$` (32 characters max), keys match
`^[a-z][a-z0-9_]*$` (64 max), values are at most 4096 bytes, with at most 64
keys per namespace and 32 namespaces per identity. Ethos validates these
constraints but does not interpret the keys.

### Local overlays

A namespace may have a `<namespace>.local.yaml` overlay for secret or
machine-specific values. Reads merge the base file and then the overlay, so
overlay keys win. Writes go to exactly one file and never serialize the merged
view, so a base write cannot copy an overlay value into the committable file.
`ethos ext set --local` (the `Local(true)` option) targets the overlay.

For a repository store, overlays live outside the record tree at
`.punt-labs/local/ethos/identities/<handle>.ext/<namespace>.local.yaml`. Global
and bundle stores keep the sibling layout. An overlay left beside the base file
by an older ethos is moved to the local location by the storage upgrade
(`Store.RelocateLegacyOverlays`, run from the auto-repair overlay step), not by
ordinary reads or writes. Overlays are not a vault: their values can reach
model context.

#### Overlay relocation and the merge

Relocation works per handle under the identity lock; a handle whose lock is
busy is skipped and retried on a later run. For each legacy overlay:

- **No local copy yet:** the legacy file is renamed over the destination,
  keeping its bytes, and restricted to mode `0600`.
- **Local copy exists with no keys:** the legacy file replaces it (reported as
  replaced).
- **Local copy exists with keys:** the keys only the legacy copy holds are
  merged into the local copy; the local copy's value wins every key both hold.
  The merged copy is re-encoded (comments and key order are not kept), its
  durability is confirmed, and only then is the legacy copy deleted, so no value
  is lost.
- **Left in place as residuals** (both files stay, reported without any key or
  value): either copy does not parse, a key or value the extension rules would
  refuse, a symlinked or otherwise refused path, or a union that exceeds the
  64-key namespace limit. In that last case the namespace cannot be read until
  keys are removed from one copy.

Until the upgrade has run, reads see both locations: when both exist with
different content the read fails with `OverlayConflictError`, which names paths
only, never keys or values, and `--local` writes are refused while a legacy copy
remains, so an edit cannot diverge from it or resurrect a deleted key. The
merged identity is never serialized into the base file.

## Layered loading

`LayeredStore.Load` reads the identity record from the first layer that has it:
repository, then the active bundle, then global. A parse error in any layer is
reported rather than skipped. Attribute content always resolves through the full
repository → bundle → global chain, whichever layer supplied the record.
Extensions come from the global store in layered mode and from the identity's
own source layer in repo-only mode.

Live loading is additive for extensions: a missing namespace records
`MissingExt` but never fails a running session. Doctor and agent generation
treat it as a failure; session start degrades. In repo-only mode a referenced
attribute the repository does not hold is a hard error, because there is no
global layer to supply it. See
[Layered stores, roles, teams, bundles and vendoring](layered-stores-bundles-vendor.md).

## Who is the caller

`resolve.Resolve` returns the caller's handle by the first step that matches:

1. **Session persona** — the participant record for this process in the
   session roster (set by `ethos session iam <persona>` or by the hooks).
2. **`git config user.name`** matched against identities' `github` field.
3. **`git config user.email`** matched against `email`.
4. **`$USER`** matched against `handle`.

Step 1 does not fall through. If a session is expected (running under Claude
Code, or `ETHOS_SESSION` names one) but cannot be read, or the participant has
no persona, `Resolve` returns an error instead of guessing from git or the OS
user. When every step runs and none matches, the error wraps
`ErrNoIdentityMatch`; any other error is a failure to look, not an absence. In
repo-only mode the error explains that the global store was not consulted.

Repo-only mode would otherwise hide the caller: the repository holds the team's
identities, not the person running ethos. `identity.ForCaller` wraps a repo-only
store in a `CallerStore` that searches the repository and bundle layers first
and then the global store, and only for caller lookups (`whoami`). A repository
identity file that fails to load stops the search instead of falling through to
a global match.

## Repository config: the tracker line

`.punt-labs/ethos.yaml` (`resolve.RepoConfig`) carries a free-text `tracker`
line naming where the repository tracks work, next to the `record` mode
(`blame`, the default, or `full`). Ethos stores the tracker and never interprets
it; agents read it before picking up or recording work. The value must be a
string on one line (no Unicode line breaks): numbers, booleans, null and
multi-line text are rejected on both load and marshal. The agent guide advises
recording it as a double-quoted line, `tracker: "<system, project or label>"`,
because an unquoted colon breaks the file and a `#` cuts the line short, and
committing it, since the file is tracked.

## Commands

- `ethos whoami [--reference]` — resolve and print the caller.
- `ethos identity list|get|create` — manage identity records.
- `ethos ext get|set|del|list` — manage extension namespaces.
- `ethos session iam <persona>` — declare the session persona used by step 1.

## Related pages

- [Layered stores, roles, teams, bundles and vendoring](layered-stores-bundles-vendor.md)
- [Session rosters and persona declaration](sessions.md)
