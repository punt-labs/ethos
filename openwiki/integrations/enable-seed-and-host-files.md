---
type: workflow
title: Enable, disable, seed and host-file writers
description: How `ethos enable` turns ethos on for one checkout or for the whole project — enablement markers, deposited guide, CLAUDE.md import, git hook chaining, .gitignore protection and .claude/settings.json rules — how disable reverses it, and how `ethos seed` deploys starter content and review agents under a manifest that preserves user edits.
tags: [enable, disable, seed, claude-md, git-hooks, settings, gitignore]
verified:
  - by: openwiki/0.9.0
    at: 2026-12-28T21:55:43.843Z
sources:
  - id: openwiki-source-85cd79ced079d32b13aa024b
    resource: repo://cmd/ethos/enable.go
  - id: openwiki-source-a686cc8285ad2eefb2c6757f
    resource: repo://internal/claudemd/claudemd.go
  - id: openwiki-source-1bb663298b739711767895e2
    resource: repo://internal/enable/enable.go
  - id: openwiki-source-5ee4f796f2c111b14073bc0b
    resource: repo://internal/enable/local.go
  - id: openwiki-source-4a8204d0468b8b07eb6bcc33
    resource: repo://internal/enable/permissions.go
  - id: openwiki-source-20ab14625230674c863e28d6
    resource: repo://internal/enable/pipelinetable.go
  - id: openwiki-source-704dc1dee267f7972eef5aad
    resource: repo://internal/githook/githook.go
  - id: openwiki-source-e9512ee1136b9e0c704770c8
    resource: repo://internal/resolve/enablement.go
  - id: openwiki-source-c6035cc47360b304db489ec3
    resource: repo://internal/seed/seed.go
generated: { by: "claude-code", at: "2026-12-28T21:55:43.843Z" }
---

# Enable, disable, seed and host-file writers

Ethos is off in a checkout until it is enabled. Hooks exit early and the MCP
server stays dormant when it is off (see
[Claude Code lifecycle hooks](../hooks/claude-code-hooks.md)). `ethos enable`
writes the files that turn it on; `ethos seed` installs starter content.

## Enablement state

`resolve.EffectiveEnablement` checks four marker files in the invoking
checkout, in this order. The first file present decides:

| File | Result |
|---|---|
| `.punt-labs/ethos/opt-out` (committed) | off |
| `.punt-labs/local/ethos/disabled` | off |
| `.punt-labs/ethos/enabled` (committed) | on |
| `.punt-labs/local/ethos/enabled` | on |

No marker means off. A committed opt-out also makes `enable` refuse in either
scope until it is cleared with `ethos enable --scope project --clear-opt-out`.

## `ethos enable`

`ethos enable` has two scopes (`cmd/ethos/enable.go`):

- `--scope local` (the default) enables ethos only for the current user in
  this checkout. Every file it writes is gitignored: the guide
  `.punt-labs/local/ethos/CLAUDE.md`, the import line
  `@.punt-labs/local/ethos/CLAUDE.md` in `CLAUDE.local.md`, rules in
  `.claude/settings.local.json`, and the marker
  `.punt-labs/local/ethos/enabled`. It chains no git hooks. When the project
  marker is present, a local enable only removes a local `disabled` file.
- `--scope project` enables ethos for everyone who clones the repository.
  Its files are meant to be committed in a PR.

`--refresh` rewrites the deposited guide and regenerates agent files.
`--agents-only` regenerates only `.claude/agents/` and changes nothing else.

### The guide's pipeline table

The deposited guide carries a generated table, between
`<!-- pipeline-table:begin -->` and `<!-- pipeline-table:end -->`, that pairs
each pipeline's `when` line (the situation it fits) with its name, sorted by
name, and ends with a fixed row for a typo or one-line fix
(`internal/enable/pipelinetable.go`). Enable fills it when it writes the
guide: on first deposit and on `--refresh`. A plain re-enable leaves an
existing guide, and so its table, unchanged.

The rows come from the repository's own templates, the active bundle's, and
the templates built into the binary. A project guide is tracked, so it never
reads the home directory and cannot differ between machines; a bundle the
repository does not carry is left out with a warning. The personal guide
(`--scope local`) also lists the machine's global templates unless the
repository resolves repo-only. In a linked worktree the table is built from
the shared store's templates.

A configuration, layer or template that cannot be read stops a run that
would write the guide, because a table built from what is left would drop
rows. The one exception is an unreadable configuration when no guide exists
yet: the table is left empty with a warning.

### Project-scope steps

`enable.EnableTo` takes the checkout root and the shared store root separately;
they differ only in a linked worktree. Before writing anything it refuses when:

- the checkout has no git hooks directory of its own;
- `.punt-labs/ethos` is a git submodule (gitlink), which cannot be written into;
- the project is opted out and `--clear-opt-out` was not given;
- the existing marker is not a regular file;
- `CLAUDE.md` ends inside an unclosed code fence, which would hide the import;
- `.claude/settings.json` cannot safely accept the rules;
- an old `.gitignore` rule may be the only protection for private files.

It then runs these steps in order inside a file transaction that rolls back
on failure:

1. Deposit the guide `.punt-labs/ethos/CLAUDE.md` with its pipeline table
   filled, the setup guide and a manifest of the deposited files.
2. Chain the ethos sections into the `pre-commit` and `commit-msg` git hooks.
3. Add `.gitignore` rules that protect the local zone
   `.punt-labs/local/ethos/`, in both the checkout and the shared store, and
   warn when runtime files are already tracked by git.
4. Verify the protection in each root.
5. Add `@.punt-labs/ethos/CLAUDE.md` to `CLAUDE.md`.
6. Add the permission rules `Bash(ethos:*)`, `mcp__plugin_ethos_self__*` and
   `Skill(ethos:*)` to `.claude/settings.json`, and remove retired ethos rules.
7. With `--refresh`, regenerate agent files.
8. Delete the opt-out file when clearing it.
9. Write the marker `.punt-labs/ethos/enabled`.

A new marker is written last, so a newly written marker means the deposit
and protection steps succeeded. A marker that already existed proves
nothing: it is not removed when a re-enable fails, and the re-enable still
fails visibly.

## `ethos disable`

`enable.DisableTo` removes the import line, deletes the marker, unchains both
git hooks, and removes the ethos permission rules and legacy ethos
environment entries from `.claude/settings.json` (a malformed `env` block is
left in place with a warning). It leaves the deposited guide, ethos
configuration and audit data on disk, and runs no final seal. Because linked
worktrees share one hooks directory, it refuses while a sibling worktree is
still enabled unless forced. `--opt-out` also commits
`.punt-labs/ethos/opt-out`. A local disable deletes `CLAUDE.local.md` only
when ethos created that file and it holds nothing but the ethos import.

## Host-file writers

Three packages edit files that the user also owns. Each holds an exclusive
lock on a sibling lock file, writes a temp file and renames it, and refuses
instead of guessing when a file is unsafe to edit.

- `internal/claudemd` adds or removes one import line in a `CLAUDE.md`-style
  file. It keeps the file's bytes and line endings, matches the line
  regardless of its terminator, ignores matches inside code blocks, follows
  symlinks only inside the repository, and keeps the file mode. It knows
  nothing about ethos; the caller passes the path and the line.
- `internal/claudesettings` adds and removes fixed permission rules by tier
  (`allow`, `ask`) in `.claude/settings.json` or `settings.local.json`.
- `internal/githook` chains a section delimited by BEGIN and END markers into
  an existing git hook, alongside whatever the hook already runs, and unchains
  it again. Marker scanning skips here-document bodies
  (`internal/textscan`), so text that only looks like a marker is never
  deleted. A section whose line after BEGIN lacks the ethos fingerprint is not
  removed. Hooks that are not shell scripts are skipped with a warning.

## `ethos seed`

`seed.SeedVersionWithBundleDir` copies embedded starter content
(`internal/seed/sidecar/`) to the global store (normally
`~/.punt-labs/ethos/`): roles, talents, personalities, writing styles,
READMEs and bundles. The one bundle the binary ships is `foundation`. When a
repository is in scope it also writes the three review-checklist agents
(`code-reviewer`, `silent-failure-hunter`, `invariant-completeness-reviewer`,
DES-070) to that repository's `.claude/agents/`. Skills carried by the active
bundle's own directory go to `~/.claude/skills/`, except a slug ethos ships
through its plugin or has withdrawn, which is skipped with a note.

Seed writes no pipeline templates and no mission types: both are read from
the binary (see
[Pipelines and mission types](../missions/pipelines-and-archetypes.md)). Seed
instead retires what an earlier release wrote: the files under `pipelines/`
and `archetypes/` whose names match a built-in or a retired template (`coe`,
`coverage`, `docs`, `formal`, `full`, `product`, `quick`, `standard`), and
flat copies of skills that now ship in the plugin or were withdrawn.
Retirement follows the same no-clobber rule as a write: a file is removed
only when the manifest tracks it and its content still matches the recorded
hash, and a symlink is never removed.

A manifest records each file seed wrote and its version:

- A tracked file that is unchanged since seed wrote it is upgraded to the new
  shipped content.
- A tracked file the user edited is kept.
- An existing file the manifest does not track is not overwritten.
- `--force` overwrites every file that differs.
- A zero-byte file, left by an interrupted seed, is replaced.

A manifest that exists but cannot be read stops seed before any write, so
upgrade tracking is not lost.

## Related pages

- [Layered stores, bundles and vendoring](../concepts/layered-stores-bundles-vendor.md)
- [Claude Code lifecycle hooks and agent generation](../hooks/claude-code-hooks.md)
