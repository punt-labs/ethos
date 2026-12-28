---
type: workflow
title: Enable, seed and host files
description: How `ethos enable` turns ethos on for one checkout or for the whole project — enablement markers, deposited guide with its generated pipeline-situation table, CLAUDE.md import, git hook chaining, .gitignore protection and .claude/settings.json rules — how disable reverses it, and how `ethos seed` deploys starter content and review agents under a manifest that preserves user edits while mission types and pipelines come from the binary.
tags: [enable, disable, seed, claude-md, git-hooks, settings, gitignore, pipelines]
verified:
  - by: openwiki/0.9.0
    at: 2026-12-28T08:05:38.863Z
sources:
  - id: openwiki-source-85cd79ced079d32b13aa024b
    resource: repo://cmd/ethos/enable.go
  - id: openwiki-source-a686cc8285ad2eefb2c6757f
    resource: repo://internal/claudemd/claudemd.go
  - id: openwiki-source-1bb663298b739711767895e2
    resource: repo://internal/enable/enable.go
  - id: openwiki-source-3a83af9fbdd9103765d78450
    resource: repo://internal/enable/guide/CLAUDE.md
  - id: openwiki-source-5ee4f796f2c111b14073bc0b
    resource: repo://internal/enable/local.go
  - id: openwiki-source-4a8204d0468b8b07eb6bcc33
    resource: repo://internal/enable/permissions.go
  - id: openwiki-source-20ab14625230674c863e28d6
    resource: repo://internal/enable/pipelinetable.go
  - id: openwiki-source-704dc1dee267f7972eef5aad
    resource: repo://internal/githook/githook.go
  - id: openwiki-source-0c272e1e03574f7a9214ac16
    resource: repo://internal/mission/archetype.go
  - id: openwiki-source-e9512ee1136b9e0c704770c8
    resource: repo://internal/resolve/enablement.go
  - id: openwiki-source-4d2bced3e112904ab4c0b83f
    resource: repo://internal/seed/embed.go
  - id: openwiki-source-c6035cc47360b304db489ec3
    resource: repo://internal/seed/seed.go
  - id: openwiki-source-c148d43a0cfb13bfa7b5b076
    resource: repo://internal/seed/sidecar/pipelines.go
  - id: openwiki-source-f7babc80fa8dbfe640cdba9e
    resource: repo://internal/seed/unseeded_test.go
generated: { by: "openwiki/0.9.0", at: "2026-12-28T08:05:38.863Z" }
---

# Enable, seed and host files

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

1. Deposit the guide `.punt-labs/ethos/CLAUDE.md` (with its pipeline table
   filled in, see below), the setup guide `ETHOS-SETUP.md` and a manifest of
   the deposited files.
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

### The pipeline-situation table in the guide

The embedded guide (`internal/enable/guide/CLAUDE.md`) tells agents to pick a
pipeline by the situation they are in. Between the markers
`<!-- pipeline-table:begin -->` and `<!-- pipeline-table:end -->` it holds a
`| Situation | Pipeline |` table. The embedded copy carries only the fixed last
row, "A typo or a one-line fix", mapped to "none: commit it without a
pipeline". Enable fills the rest from the `when` line of each pipeline template
(`internal/enable/pipelinetable.go`) before depositing:

- Sources are, in precedence order, the repository's own
  `.punt-labs/ethos/pipelines/`, its active bundle's pipelines, then the
  templates built into the binary. The binary carries twelve: `accept`,
  `build`, `conceive`, `design`, `diagnose`, `document`, `groom`, `iterate`,
  `prototype`, `release`, `shape` and `spike`
  (`internal/seed/sidecar/pipelines/`). A repository template replaces a
  built-in one of the same name.
- Rows are sorted by pipeline name. A template without a `when` line gets no
  row, and a template whose `name:` differs from its file name is an error.
  Cell text is whitespace-collapsed and escaped so a `when` line cannot break
  the table or open an HTML comment.
- A project guide is tracked, so it never reads the home directory: it is
  identical on every machine. The personal guide of a local enable also adds
  the global layer of this machine, unless the repository resolves
  repo-only.
- A linked worktree builds the table from the main checkout's store.
- An unreadable configuration, layer or template is an error naming it,
  because a table built from what is left would silently drop rows. The one
  exception is a first deposit with an unreadable `ethos.yaml`: the table is
  left empty with a warning. A bundle the repository does not carry is left
  out with a warning when no global root is consulted.

A plain `ethos enable` keeps an existing guide, and therefore its table, as it
is, so a template source that cannot be read stops only a run that would write
the guide. `ethos enable --refresh` (with the scope the checkout was enabled
with) rebuilds it.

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
`~/.punt-labs/ethos/`): roles, talents, personalities, writing styles, the
per-directory READMEs and the embedded team bundles (to `bundles/<name>/`).
Every file is written with mode `0644`, since it is starter content readable
by all users.

- **Mission types and pipelines are not seeded.** The archetype files
  (`internal/seed/sidecar/archetypes/`) and the twelve pipeline templates
  (`internal/seed/sidecar/pipelines/`) are embedded and read directly from the
  binary (see [Pipelines and archetypes](../missions/pipelines-and-archetypes.md)),
  so a machine that never ran seed still has them. A fresh seed writes none of
  them. Five types (`audit`, `design`, `orchestrate`, `report`, `test`,
  `sidecar.RetiredArchetypes`) are no longer offered to new missions, but
  their embedded files stay so stored missions of those types still load.
- **Review agents.** When a repository is in scope (a non-empty agents root)
  seed also writes the three review-checklist agents (`code-reviewer`,
  `silent-failure-hunter`, `invariant-completeness-reviewer`, DES-070) to that
  repository's `.claude/agents/`. A bare global seed leaves them unseeded.
- **Skills.** No skill ships flat any more; they all ship through the plugin
  as `ethos:<skill>`. A skill in the active bundle's `skills/` tree is
  deployed to `~/.claude/skills/`, except slugs the plugin owns or has
  withdrawn, which are skipped with a stderr note.

A manifest records each file seed wrote, with its content hash and version.
For each embedded file:

- A missing file is created atomically without clobbering one that appears
  in the meantime; a zero-byte file (a partial write from an interrupted
  seed) is repaired.
- A tracked file that is unchanged since seed wrote it is upgraded to the new
  shipped content.
- A tracked file the user edited is kept and reported as edited.
- An existing file the manifest does not track is skipped, not overwritten;
  it enters the manifest only when seed writes it.
- A file already at the shipped content is reported unchanged and adopted into
  the manifest, which self-corrects an entry left by a crash before the
  manifest was saved.
- `--force` overwrites every file that differs.

There is no key-level repair of untracked files: the additive repair that
once filled missing archetype keys left with archetype seeding, and a key the
user deleted cannot be told apart from one never present.

### Retirement

Seed also removes content an earlier release deposited and this binary no
longer wants as files: flat copies of plugin and withdrawn skills (and the
skill directory when it ends up empty), the pipeline files of older
releases (`coe`, `coverage`, `docs`, `formal`, `full`, `product`, `quick`,
`standard`) and any archetype or pipeline file named like a built-in one. A
file is removed only when the manifest tracks it, it is a regular file rather
than a symlink, and its hash still matches the recorded one; edited or
untracked files, and the user's own `archetypes/mine.yaml`-style files, stay.
Removed paths are reported in `Result.Retired`
(`internal/seed/unseeded_test.go`).

### Failure behaviour

A manifest that exists but cannot be read stops seed before any write
(`Result.Errors` carries the cause), so upgrade tracking is not lost and a
corrupt manifest is never overwritten as if the machine were fresh. Other
failures are collected per file and seed returns an error counting them after
saving the manifest. For repository agents, an install that lands but whose
directory durability cannot be confirmed stays in its deployed or updated
bucket and also reports an error; a matching file is reconfirmed without
being counted as a new write.

## Related pages

- [Layered stores, bundles and vendoring](../concepts/layered-stores-bundles-vendor.md)
- [Claude Code lifecycle hooks and agent generation](../hooks/claude-code-hooks.md)
