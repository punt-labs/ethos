---
type: workflow
title: Enable, disable, seed and host-file writers
description: How `ethos enable` turns ethos on for one checkout or for the whole project — enablement markers, deposited guide, CLAUDE.md import, git hook chaining, .gitignore protection and .claude/settings.json rules — how disable reverses it, how `ethos seed` deploys starter content and review agents under a manifest that preserves user edits, and how the plugin manifest, hooks.json (including feature-use), plugincommand set and install.sh fit around them.
tags: [enable, disable, seed, claude-md, git-hooks, settings, gitignore, plugin, install, feature-use]
verified:
  - by: openwiki/0.9.0
    at: 2026-12-21T08:05:46.625Z
sources:
  - id: openwiki-source-85cd79ced079d32b13aa024b
    resource: repo://cmd/ethos/enable.go
  - id: openwiki-source-1720fb05f7f3c815eb49fbb8
    resource: repo://cmd/ethos/ensure.go
  - id: openwiki-source-f5f9e0f70b695c3010a39564
    resource: repo://cmd/ethos/hook.go
  - id: openwiki-source-a2daaa066451c101d70478dc
    resource: repo://cmd/ethos/store_refusal.go
  - id: openwiki-source-03ffc32a0ca502ab67c54b25
    resource: repo://install.sh
  - id: openwiki-source-a686cc8285ad2eefb2c6757f
    resource: repo://internal/claudemd/claudemd.go
  - id: openwiki-source-0844976ba77b323b69126cd3
    resource: repo://internal/diagnostic/hook.go
  - id: openwiki-source-1bb663298b739711767895e2
    resource: repo://internal/enable/enable.go
  - id: openwiki-source-5ee4f796f2c111b14073bc0b
    resource: repo://internal/enable/local.go
  - id: openwiki-source-4a8204d0468b8b07eb6bcc33
    resource: repo://internal/enable/permissions.go
  - id: openwiki-source-704dc1dee267f7972eef5aad
    resource: repo://internal/githook/githook.go
  - id: openwiki-source-065912dcd73f187aff4023d0
    resource: repo://internal/plugincommand/plugincommand_test.go
  - id: openwiki-source-1dda7cf6a6d4394768d13ef1
    resource: repo://internal/plugincommand/plugincommand.go
  - id: openwiki-source-e9512ee1136b9e0c704770c8
    resource: repo://internal/resolve/enablement.go
  - id: openwiki-source-c6035cc47360b304db489ec3
    resource: repo://internal/seed/seed.go
  - id: openwiki-source-983ee1e3d7bec6683235a129
    resource: repo://plugin/.claude-plugin/plugin.json
  - id: openwiki-source-7149c565ce819d1596f1957f
    resource: repo://plugin/hooks/feature-use.sh
  - id: openwiki-source-397e0f2a43dbd2bbd39358d0
    resource: repo://plugin/hooks/hooks.json
generated: { by: "openwiki/0.9.0", at: "2026-12-21T08:05:46.625Z" }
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

1. Deposit the guide `.punt-labs/ethos/CLAUDE.md`, the setup guide and a
   manifest of the deposited files.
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
archetypes, pipelines, READMEs and bundles. When a repository is in scope it
also writes the three review-checklist agents (`code-reviewer`,
`silent-failure-hunter`, `invariant-completeness-reviewer`, DES-070) to that
repository's `.claude/agents/`. Skills from the active bundle go to
`~/.claude/skills/`; flat copies of skills that now ship in the plugin are
retired.

A manifest records each file seed wrote and its version:

- A tracked file that is unchanged since seed wrote it is upgraded to the new
  shipped content.
- A tracked file the user edited is kept.
- An existing file the manifest does not track is not overwritten.
- `--force` overwrites every file that differs.
- Archetypes are the only category where missing top-level keys are added to
  an untracked file (GH #525). Other categories are not repaired, because a
  key the user deleted cannot be told apart from one never present.

A manifest that exists but cannot be read stops seed before any write, so
upgrade tracking is not lost.

## Plugin manifest and hook registration

The Claude Code plugin ships two declarative files that enablement depends on
but that `ethos enable` never writes:

- `plugin/.claude-plugin/plugin.json` names the plugin (`ethos-dev` in the
  checked-in manifest) and declares one stdio MCP server, `self`, that runs
  `ethos serve` (see [MCP server](mcp-server.md)). The server key `self` is
  what produces the `mcp__plugin_ethos_self__*` tool prefix that the enable
  permission rule allows.
- `plugin/hooks/hooks.json` registers the hook shims under
  `${CLAUDE_PLUGIN_ROOT}/hooks/`: `SessionStart`, `SubagentStart`,
  `SubagentStop` (with a 1800 second timeout), `SessionEnd`, `PreCompact`,
  `PreToolUse`, `UserPromptExpansion` and `PostToolUse`. `PreToolUse` has two
  entries: `pre-tool-use.sh` for every tool (`.*`) and `feature-use.sh` for
  the `Skill` tool. `UserPromptExpansion` runs `feature-use.sh` with no
  matcher. `PostToolUse` runs `audit-log.sh` for every tool and
  `suppress-output.sh` for ethos MCP tools, matching both the
  `ethos` and `ethos-dev` plugin prefixes.

### Feature-use counting

`feature-use.sh` is a thin gate: it exits quietly when the kill file
`~/.punt-hooks-kill` exists, when `~/.punt-labs/ethos` is missing or when
`ethos` is not on `PATH`; otherwise it reads the payload from stdin with a
10 second deadline and pipes it to `ethos hook feature-use`, appending any
stderr to `hook-errors.log` and always succeeding. The subcommand only counts
a use and writes no output. Unlike the other hooks it is never dormant: it
is exempt from the dormant check (`dormantHook`), from storage repair
(`exemptFromEnsure`) and from the store-refusal policy, because
`/ethos:enable` is typed in checkouts where ethos is still off.

Which name counts is decided in `internal/diagnostic/hook.go`:

- On `PreToolUse`, only a `Skill` tool call counts, by its `skill` input.
  `PostToolUse` sees the same call again and is not counted.
- On `UserPromptExpansion`, only a `slash_command` expansion counts, by its
  `command_name`. A typed command does not reach `PreToolUse`.
- A name must match the `ethos:` or `ethos-dev:` namespace. A slug that is a
  shipped skill counts as `skill:<slug>`; otherwise, after dropping a `-dev`
  suffix in the `ethos-dev` namespace, a slug in the command set counts as
  `command:<slug>`. Anything else is ignored, so free-text typed after a
  command is never recorded.

### `internal/plugincommand`

`plugincommand` is the authoritative set of slash commands the plugin ships
(`disable`, `enable`, `ext`, `identity`, `personality`, `role`, `session`,
`talent`, `team`, `writing-style`), exposed through `Is(name)` and `Names()`
(a fresh slice, unordered). It is a literal map rather than a read of
`plugin/commands/` because an installed binary has no plugin directory beside
it. `TestCommandsMatchPluginDir` fails when the literal and the
`plugin/commands/*.md` files (ignoring the `-dev` copies) differ, so a command
added to the plugin must also be added to the set or it goes uncounted.
`FeatureNames()` builds the closed usage-schema vocabulary from the skill
slugs and these command names.

## Store policy of enable and seed

`cmd/ethos/store_refusal.go` classifies every command as `storeRefuses`
(the zero value; reads or writes the repository store and exits 2 rather than
fall back to the global store when it cannot be located),
`storeGlobalOnly`, or `storeHandlesError`. `enable`, `disable`, `setup`,
`seed`, `serve`, `doctor`, `status` and the hooks are `storeHandlesError`:
they report or repair store problems themselves. `hook feature-use` is
`storeGlobalOnly` because it opens no store. A test walks the command tree and
requires every command to appear in the table, so a new command cannot run
unclassified.

In the root `PersistentPreRunE` (`establishRoots`), `enable` and `disable`
resolve their scope first. For `enable` in a located checkout, a committed
opt-out is refused before any other work unless `--clear-opt-out` is given for
project scope. Storage repair is skipped for scoped enable and disable
(`repair := scope == ""`).

## Installer (`install.sh`)

`install.sh` installs the CLI, the plugin and the starter content, in order:

1. Parse arguments before any work. `--no-plugin` (or `ETHOS_NO_PLUGIN=1`)
   skips the plugin; `-h`/`--help` prints usage; an unknown option exits 2 so
   a misspelled flag cannot silently install the plugin. The plugin is also
   auto-skipped, with a remedy that names the cause, when `claude` or `git` is
   missing.
2. Install the binary into `~/.local/bin`: `ETHOS_LOCAL_BINARY` (must be a
   non-empty regular file) wins over the pre-built download of
   `ethos-<os>-<arch>` for the pinned `VERSION`; if the download fails, it
   builds from the tagged source with Go. Installs are atomic (temp file then
   `mv`), and `~/.local/bin` is added to the shell profile once.
3. Create the `~/.punt-labs/ethos/` subdirectories (`identities`, `talents`,
   `personalities`, `writing-styles`, `roles`) with mode 0700.
4. Unless skipped, register and update the `punt-labs` marketplace, fall back
   to an HTTPS `url.insteadOf` rewrite when SSH to GitHub fails (removed on
   exit), reinstall `ethos@punt-labs` at user scope, and check that the cached
   plugin version matches `VERSION`, warning when it does not.
5. Run a plain `ethos seed` from `/` with `ETHOS_REPO_ROOT` unset, so the
   installer's starting repository is never read. It passes no `--force`,
   so a reinstall upgrades unchanged shipped files and keeps local edits; if
   seed reports a "skipped (local edit)" file the installer suggests
   `ethos seed --force`. A seed failure only warns.
6. Run `ethos doctor` from the same neutral directory and print next steps
   (`ethos setup`, then `ethos enable` or `ethos enable --scope project`).

The installer never runs `ethos enable`: enablement stays an explicit,
per-checkout decision.

## Related pages

- [Layered stores, bundles and vendoring](../concepts/layered-stores-bundles-vendor.md)
- [Claude Code lifecycle hooks and agent generation](../hooks/claude-code-hooks.md)
- [MCP server](mcp-server.md)
