# Ethos Agent Guide

This is the consumer reference. Development instructions are in
[`AGENTS.md`](../AGENTS.md); native harness setup is in
[`opencode-setup.md`](opencode-setup.md).

How to use ethos from an AI agent session — CLI, MCP tools, hooks, and extending identities with custom attributes.

**Storage:** The DES-079 storage, round-decision, publication and full-export
behavior below is the shipped behavior. Ethos converts any older layout itself
at every entry point; see [Automatic storage upgrade](#automatic-storage-upgrade).
The [storage and publication contract](storage-layout.md) supersedes older path
and tracked-by-default seal descriptions in linked historical references and
names the test that proves each promise.

## Edit check sets

Check sets sit beside identities, roles and teams at
`.punt-labs/ethos/checks/<slug>.yaml`. Lookup is repo, active bundle, then
global `~/.punt-labs/ethos/checks/`; repo-only omits global. Inspect the
strict schema with `ethos checks schema --json`.

```yaml
name: quick-go
description: Formatting and package-local feedback
checks:
  - name: formatting
    stage: edit
    files: ['**/*.go']
    run: [gofmt, -l, '{file}']
    fail_on_output: true
  - name: tests
    stage: edit
    files: ['**/*.go']
    run: [go, test, '{package_dir}']
    timeout: 60s
    on_fail: advisory
```

Set `checks: quick-go` on an identity, its team-bound role, or in
`.punt-labs/ethos.yaml`, in that precedence order. `checks: none` stops
inheritance at any level. An unknown or absent agent uses the repo setting.
Without a selected set the existing marker-based checks remain advisory.

Edit, commit and handoff checks execute through literal argv. The default
adapter is `exec`, which requires `run`; make, go, uv and npm forbid `run`
and require their own fields. There is no shell field or interpolation.
Whole argv placeholders are `{file}` and `{files}` (the absolute edited
file), `{root}` (the edited file's checkout), and `{package_dir}` (a `./`
package path relative to that root). `cwd` defaults to `root`, or may select
`file_dir` or `package_dir`. A package directory is the directory holding
the edited file; cwd does not change placeholder values.

Globs match root-relative paths: `**` spans zero or more whole path segments.
`exclude` augments the mandatory `.tmp/**` and `.punt-labs/local/**` exclusions.
`files: all` is reserved for commit/handoff definitions. Edit checks run in
parallel with a default 10s timeout, individually at most the 60s stage cap.
An empty set deliberately runs nothing; a configured set never falls back
to marker checks merely because no glob matches.

Advisory failures inject context. An explicit `on_fail: block` emits
PostToolUse block feedback, still with exit zero. Policy errors fail open
with context. Repository checks use the edited/committing checkout's `checks:`
reference and registry first; handoff resolves policy per attributed checkout.
Without a local reference, policy falls back to the canonical main checkout,
including changes not committed into the worktree. `checks: none` opts out; a
missing selected set is an error, not a fallback. Identity/role policy stays in
the canonical store. Vendor preview/apply and content validation follow the same
repository selection. See
[DES-085's design](design-agent-checks.md) for stage and adapter details.

The same set may define `stage: commit` and `stage: handoff`.
`~/.punt-hooks-kill` disables input, storage repair, roster leave, sealing,
provenance verification, and checks without changing the index or ignore files.
SubagentStop succeeds silently. Pre-commit still reads the actual committing
index: any private `.punt-labs/local/` path or query failure blocks with exit 2;
a safe index succeeds silently. Remove the named paths with the printed
`git rm --cached -f -r --` command; it keeps working files and their unstaged edits
on disk and also works before the first commit. Otherwise pre-commit runs
after seal/provenance, selects files from the actual committing index, and
blocks with exit 2 by default. Checks read files on disk, so matched staged files
with unstaged changes block before any check runs, even for advisory checks.
Stage or stash the listed files first (`git add` / `git stash --keep-index`).
Unmatched files are unaffected; `files: all` matches every staged file. Without
commit checks this adds no Git query. Index-snapshot execution is a later slice.
SubagentStop leaves the roster before checks,
then selects audited Write/Edit paths for that subagent. When a root has no usable
attributed paths, changed and untracked files are used only if it is a linked
worktree and no other agent (including the main thread's empty agent ID) has a
Write/Edit path there in the session audit. The main checkout never uses this
fallback, and neither does an unchanged session checkout when another worktree
changed. Otherwise glob checks skip that root; `files: all` checks still run.
Vanished audited files are skipped while their roots remain attributed through
the nearest existing physical ancestor directory. An indeterminate root disables
dirty-tree fallback without blocking the stop; an unreadable audit still blocks.
Blocking handoff
feedback is exit-zero decision JSON; `stop_hook_active` sends failures to stderr
instead. Advisory failures use stderr at both stages. Neither stage has marker
defaults, and `files: all` runs even when no paths match. Commit and handoff
defaults are 120s and 10m per check, capped at 15m and 29m per stage. For
compatibility, configured handoff timeouts up to 30m still load but are
capped at 29m. The plugin's 30-minute handoff hook timeout leaves one minute
for wrapper overhead and feedback.
`ethos mission result` integration remains a future slice.

### Which stops are gated

At each stop ethos lists what changed since the agent started:

- files whose uncommitted state differs, in every worktree of the repository;
- files changed by new commits or by a moved worktree HEAD;
- files in new commits on a branch or stash that no worktree holds.

A file another subagent wrote with Write or Edit during the agent's life is
left to that subagent only if it runs the same handoff checks as the agent, and
either it is still running or its last delivered stop saw the same content.
A file the agent also wrote with Write or Edit, a file from commits no worktree
holds, and a call with no readable time are always listed. A call logged in the
second the agent started counts as earlier. Every other change is listed,
including one that another agent or person made with Bash. An agent with nothing
listed, no Write or Edit call of its own and an unchanged handoff policy is not
gated. Each worktree with listed files is named in the command to run.

Limits of this rule:

- A subagent that is killed never stops. While the session still lists it as
  running, its changes are left to it and no agent is gated on them.
- Ethos subtracts another subagent's files only when the audit log records their
  paths. A repository under a home directory other than `HOME` has them
  redacted, so every subagent is gated on those files.

These count as no change:

- a worktree that appears or vanishes clean, at a commit already on a branch;
- a branch that moves to commits a branch or worktree already held, unless a
  worktree moved with it (commits that only a tag held do count);
- ignored files, and files outside the repository;
- a commit made on a detached HEAD that no worktree or branch still holds;
- a change to a sandboxed check's system or runtime inputs.

The main session's Write and Edit calls name no subagent, so a subagent that
runs at the same time is gated on them.

The checks run in worktrees. For new commits that no worktree holds, the stop
names the branches and runs the checks in the session checkout, which does not
read those commits.

Ethos says "handoff could not compare" when it has no usable record of the
start, cannot read a worktree, or cannot record the repository within five
seconds. It still checks what it can: the session checkout, audited edits and
the worktrees it could compare. Other changes may go unchecked. It says so at
every such stop.

### When a handoff gate cannot run

Sometimes ethos cannot run a handoff check at all, for example when the host
refuses to build the sandbox. The stop then reports "handoff checks deferred"
with the command to run by hand. `on_unavailable` says what that report does.
It is separate from `on_fail`, which covers a check that ran and failed.
The same report is given to an agent once for the same content of the named
worktree. A new edit or commit there brings it again, whoever made it. A
return to content already reported does not. A report that was not delivered
is given again. A worktree that cannot be fingerprinted within five seconds
gets the report at every stop.

A blocking deferral blocks once for the same content; a new change there
blocks again. A report first given as a message is given again as a block
when the check's mode becomes `block`.

| `on_unavailable` | A deferred check |
|------------------|------------------|
| `block` | blocks the stop |
| `advise` | adds a message and lets the agent stop |
| `skip` | says nothing |
| absent | follows `on_fail` |

A deferral of a `live-verified` check, or of one with an untrusted Xcode
developer directory, is a message unless `on_unavailable` is `block`, whatever
`on_fail` says. When the harness is already continuing after a blocked stop,
a blocking report is shown as a message and blocks a later stop.

The setting is valid only on handoff checks. Any other value makes the check
set invalid. A rejected snapshot sidecar (the file under
`checks/snapshots/` that describes the sandbox) is a configuration error and
follows `on_fail`.

Ethos 6.0.0 and older refuse a check file that contains `on_unavailable`,
which fails commits and blocks stops. Upgrade ethos in every checkout before
adding the field.

```yaml
- name: full-gate
  stage: handoff
  files: all
  run: [make, check]
  on_fail: block
  on_unavailable: advise
```

### Build-system adapters

Each example is a complete check entry within a set's `checks` list:

```yaml
- name: formatting
  stage: edit
  files: ['**/*.go']
  adapter: exec
  run: [gofmt, -l, '{file}']
  fail_on_output: true
- name: project-lint
  stage: edit
  files: ['**/*.go']
  adapter: make
  target: lint
  vars: {MODE: fast}
- name: vet
  stage: edit
  files: ['**/*.go']
  adapter: go
  go: vet
- name: python-lint
  stage: edit
  files: ['**/*.py']
  adapter: uv
  uv: [ruff, check, '{file}']
- name: javascript-lint
  stage: commit
  files: ['**/*.js']
  adapter: npm
  script: lint
```

Make runs `make lint MODE=fast`; it never injects a `FILE` variable or edited
path. Names in `vars` must match `[A-Za-z_][A-Za-z0-9_]*`; values are strings
without `$` or placeholders. Variables are sorted by name. The Go adapter
uses `{package_dir}` at root cwd, `.` at `package_dir` or `file_dir` cwd,
or `./...` for `files: all`. uv prefixes its argv with
`uv run` and supports the same whole-element placeholders as exec. npm appends
`-- {file}` at edit or `-- {files}` for later glob checks, but passes no file
arguments for `files: all`.
Script names must be literal, without braces or a leading `-`.

Adapters probe their actual cwd before execution: a makefile, `go.mod`,
`pyproject.toml`, or `package.json` containing the named npm script. Missing
markers or scripts produce check failures according to `on_fail`; they do not
skip the check. A directory cwd must contain its own marker. Probes never run
make or inspect its recipe database.

## Prerequisites: Agent Definitions

`ethos enable --agents-only` generates `.claude/agents/<handle>.md` files
from team data resolved in this order: repo-local `.punt-labs/ethos/`,
active bundle, global `~/.punt-labs/ethos/`.

**New repo (preferred) — activate a bundle:**

```bash
ethos seed                     # deploys bundles + starter attributes to global
ethos team activate foundation # writes active_bundle: foundation
```

Run by an agent, `ethos team activate` skips the CEO/COO leadership
rebind with a warning and still activates (exit 0) — an agent is the
COO, not the CEO, and cannot determine the human. The human's earlier
`ethos setup` leadership stays intact (DES-064).

Or add your own bundle:

```bash
ethos team add-bundle git@github.com:myorg/team.git --apply
ethos team activate myorg
```

**Legacy — team submodule at `.punt-labs/ethos/`:**

```bash
git submodule add git@github.com:punt-labs/team.git .punt-labs/ethos
```

For an existing clone, run `git submodule init && git submodule update`.
No conversion is needed: the resolver falls back to two-layer behavior
(repo-local → global) when `active_bundle` is unset in
`.punt-labs/ethos.yaml`, so a legacy submodule keeps working as-is.

Run `ethos enable --refresh`, then restart Claude Code. For a legacy team
submodule, this refreshes only the agent definitions in the checkout; it
does not enable Ethos or rewrite the submodule's guides. Verify with
`ls .claude/agents/` — you should see one `.md` file per agent identity
in the resolved team.

**Troubleshooting**: if `subagent_type` fails with "agent type not found":

1. Run `ls .claude/agents/<handle>.md` — if the file exists, **restart
   Claude Code**. Agent types are discovered at session start; files
   added after launch are not visible until restart.
2. If the file is missing, check the team source: `ethos team active`
   (bundle layout) or `git submodule status` (legacy layout — a
   leading `-` means uninitialized). Run `ethos enable --refresh` to
   generate the definitions, then restart Claude Code.

## Concepts

Ethos provides two things:

1. **Identity registry** — YAML files at `~/.punt-labs/ethos/identities/<handle>.yaml`. One file per human or agent. Same schema for both.
2. **Session roster** — who is present in the current Claude Code session (human, primary agent, subagents), their personas, and parent-child relationships. Managed automatically by hooks.

Tools integrate with ethos at whatever coupling level fits:

- **Filesystem** — read YAML at known paths. Zero dependency on the ethos binary.
- **CLI** — call `ethos whoami`, `ethos identity get`, etc. from hooks and scripts. Requires the binary.
- **MCP server** — connect to `ethos serve` for structured identity operations during a session.

## Repo Enablement

`install.sh` is machine scope only (binary, plugin, seed). It never enables
the invoking checkout.

```bash
ethos enable                                # enable for this checkout only
ethos disable                               # disable for this checkout only
ethos enable --scope project                # add shared guide, grants, and Git hooks
ethos disable --scope project               # remove shared integration
ethos disable --scope project --opt-out     # opt the project out, including personal enablement
ethos enable --scope project --clear-opt-out
ethos status                                # show effective state and deciding marker
```

`enable --scope project` is idempotent and wires up the shared integration:

1. deposits the vendored agent guide `.punt-labs/ethos/CLAUDE.md` and its
   `.vendored-manifest` (the vendored zone — never touches identities, teams,
   sessions, or other repo-owned data);
2. writes the enabled marker `.punt-labs/ethos/enabled` — after the deposit,
   so a marker present always implies a complete guide;
3. adds the `@.punt-labs/ethos/CLAUDE.md` import line to the repo `CLAUDE.md`;
4. chains the `ETHOS DES-058 SEAL` and `ETHOS DES-054 TRAILER` sections into
   the `pre-commit` and `commit-msg` hooks.

`enable` and `setup` stay separate — neither calls the other. `enable` prints
a "run `ethos setup`" hint when the repo has no identity config.

`disable --scope project` removes the import, deletes the marker, and unchains the hooks,
but leaves the vendored guide and all config and audit data dormant on disk.
It runs no final seal; unsealed audit lines stay in the gitignored local zone
and seal on a later re-enable.

### Setup identities

`ethos setup` creates the human identity, the paired `claude` agent, repo
config, and copies the two identities into `.punt-labs/ethos/` with (unless
`--solo`) a bundle's team. Commit that directory: a clone then resolves on its
own. Extension files stay in the home directory. A configured `team:` is
replaced only with `--bundle`. The interactive wizard prompts
for name, handle, email, GitHub handle (optional), and working style. The
same fields drive `--file`:

```yaml
name: Mal Reynolds
handle: mal
email: mal@serenity.ship   # optional; defaults to git config user.email
github: mal                # optional
writing_style: concise-quantified
bundle: foundation         # or set --solo for no team
```

`email` defaults to `git config user.email` when the prompt is left blank or
the key is absent from `--file`. The created identity carries that email so
`ethos whoami` resolves the caller by git email (resolution chain step 3) and
`ethos session start` can seat the roster root on a fresh machine. When no
email is given and `git config user.email` is unset, setup fails with a remedy
and writes nothing — an identity with no resolvable email is never persisted.
`github` is optional and left empty when not supplied.

**The enabled marker is the signal, not directory presence.** The chained
hook scripts gate on it — `[ -f "$REPO_ROOT/.punt-labs/ethos/enabled" ]` —
so a disabled repo's hook does no commit-time work while still preserving a
host hook's failing fall-through. `ethos doctor` keys its seal-hook check on
the marker: a never-enabled or disabled repo passes ("not enabled here"); a
repo with the hook chained but no marker WARNs (gated-but-unenabled); an
enabled repo FAILs if the seal is missing or inactive.

## Self-Standing Repos

By default ethos resolves repo → active bundle → global, and the global
fallback supplies whatever the repo lacks. `ethos vendor` snapshots a
resolvable identity set into `.punt-labs/ethos/` so the repo stands on its
own, and `resolution: repo-only` in `.punt-labs/ethos.yaml` drops the global
fallback so a missing reference is a hard error instead of a silent
home-directory read.

```bash
ethos vendor bwk                       # plan: show the closure and its blast radius
ethos vendor bwk --apply               # write into .punt-labs/ethos/
ethos vendor --team engineering --apply --prune
```

Vendor follows references to a fixed point — attributes, roles, and the teams
an identity belongs to plus *those* teams' other members — so it plans by
default and reports the gap between what you asked for and what it would write.
It refuses to copy a credential-named extension key (`--allow-ext-key <ns>/<key>`
overrides one key). `ethos doctor` is the completeness gate under `repo-only`.
See [README](../README.md#self-standing-repos-vendor-and-resolution-repo-only) for
the full walkthrough and [DESIGN.md](../DESIGN.md) DES-057 for rationale.

## Identity Operations

### CLI

```bash
# Shortcuts — canonical forms in parentheses.
ethos whoami                          # Show active identity   (ethos identity whoami)
ethos identity create                 # Interactive identity creation
ethos identity create -f persona.yaml # Create from YAML file
ethos identity list                   # List all identities
ethos identity show mal               # Full identity
ethos session iam mal                 # Declare active persona
ethos identity get mal --json         # JSON output
ethos identity schema                 # Field reference for an identity YAML
ethos identity schema --json          # Same reference as JSON
```

Each typed entity carries a `schema` subcommand that prints its field
reference — required/optional, type, and description — so you can answer
"what fields go in this YAML?" without reading source: `ethos identity
schema`, `ethos role schema`, `ethos team schema`. Add `--json` for the
machine-readable form.

### MCP Tools

When running as a Claude Code plugin, ethos registers an MCP server (named `ethos`, plugin key `self` -- tool names follow the pattern `mcp__plugin_ethos_self__<tool>`) with 15 tools. Most use method-dispatch; `vendor`, `doctor`, `status` and `enablement` are single-action tools. `enablement` takes `action` (`enable` or `disable`) and `scope` (`project` or `local`, default `local`), like `ethos enable` and `ethos disable`.

**All tools use a consolidated `method` parameter:**

| Tool | Methods | Key Parameters |
|------|---------|----------------|
| `identity` | whoami, list, get, create | `handle`, `reference` |
| `session` | roster, join, leave, iam | `session_id`, `agent_id`, `persona` |
| `talent` | create, list, show, delete, add, remove | `slug`, `content`, `handle` |
| `personality` | create, list, show, delete, set | `slug`, `content`, `handle` |
| `writing_style` | create, list, show, delete, set | `slug`, `content`, `handle` |
| `ext` | get, set, del, list | `handle`, `namespace`, `key`, `value` |
| `team` | list, show, create, delete, add_member, remove_member, add_collab, for_repo | `name`, `identity`, `role`, `from`, `to`, `collab_type`, `repo` |
| `role` | list, show, create, delete | `name`, `responsibilities`, `permissions` |
| `mission` | create, dispatch, show, list, close, abandon, reflect, reflections, advance, result, results, log, correct | `mission_id`, `contract`, `reflection`, `result`, `status`; for dispatch: `worker`, `evaluator`, `write_set`, `criteria`, `extract_into`, `context`, `ticket`, `type`, `budget`, `budget_minutes`, `pipeline`, `depends_on`, `replaces` |
| `pipeline` | list, show, start, next, status | `name`, `leader`, `worker`, `evaluator`, `vars`, `id`, `dry_run`; for start: `stage_workers`, `stage_evaluators`, `context`, `ticket`, `budget_minutes`, `parent`; for next: `id`, `stage`, `write_set`, `criteria`, `context`, `worker`, `evaluator`, `budget_minutes`, `dry_run`; for status: `id` |
| `adr` | create, list, show | `id`, `title`, `status`, `body` |
| `vendor` | *(single action — plans; `apply` writes)* | `handles`, `team`, `all`, `to`, `prune`, `apply`, `allow_ext_key` |
| `doctor` | *(none — standalone)* | *(none)* |

**Example — read identity from MCP:**

```text
Call mcp__plugin_ethos_self__identity with method="get", handle="mal"
```

Returns JSON with all core fields, resolved attribute content (`writing_style_content`, `personality_content`, `talent_contents`), and the `ext` map. Pass `reference: true` for slugs only.

**Example — dispatch one mission without writing YAML:**

```text
Call mcp__plugin_ethos_self__mission with method="dispatch", worker="bwk",
  evaluator="djb", write_set=["internal/widget/"], criteria=["make check passes"]
```

`worker`, `evaluator`, `write_set` and `criteria` are required, except that a replacement may omit `write_set` when its type needs none; `extract_into`, `context`, `ticket`, `type` (default `implement`), `budget` (default 2), `budget_minutes`, `pipeline`, `depends_on` and `replaces` are optional. Each `write_set` and `extract_into` element is split on commas and whitespace, as `--write-set` is, and a split is named in `warnings`. A present argument of the wrong type is an error. The leader is the repo's configured agent, else `claude`.

`budget_minutes` is a positive whole number, recorded as the contract's `budget.minutes` and shown by `show`; nothing enforces it. `pipeline` is a run's pipeline ID and `depends_on` is a list of full mission IDs. Dispatch refuses a `pipeline` that no stored mission carries and a `depends_on` entry that names no stored mission. A mission dispatched with a run's pipeline ID does not conflict on `write_set` with that run's open missions, as the run's own stages do not conflict with each other. That is how a failed stage gets a successor: dispatch it with the run's `pipeline` and `replaces` set to the failed stage, and give it the `depends_on` the failed stage had. The successor's `depends_on` never names the failed stage: dispatch refuses that contract. A mission takes no result and does not close until each mission in its `depends_on` has closed with a pass, or has been replaced by one that did. A contract written by hand and passed to `mission create --file` is not checked this way: a `pipeline:` in it gets the same exemption whether or not the run exists.

**Example — start a pipeline:**

```text
Call mcp__plugin_ethos_self__pipeline with method="start", name="build",
  leader="claude", worker="bwk", evaluator="djb",
  vars={"feature": "widget", "target": "internal/widget"}, ticket="PL-123"
```

`list` returns the available pipelines; `show` returns one pipeline's stages. Both include a template's `when` and `ends_with` when it sets them. `start` creates the mission of each stage that takes no input, usually one, and records a plan for each later one. Before any mission is created, every stage is checked: `id`, `vars`, a worker and an evaluator, contract validation, evaluator resolution, write-set overlap with the missions already open, the redaction of each record, and an ID for every stage from the day's counter (999 a day). A failure creates nothing and names every stage that fails, never a stand-in mission ID, except that a write-set overlap of a later stage is only a warning. An `id` that a stored mission already carries is refused, so a second run cannot take the first run's write-set exemption. `dry_run=true` runs the same checks and returns the plan without creating missions. A stage that `start` does not create has `after`, the stage it waits on, and an empty `id` in a real start. Each entry of `missions` has `stage`, `id`, `type`, `depends_on`, `worker`, `evaluator`, `write_set`, `success_criteria`, `context`, `ticket` and `budget_minutes`, in a dry run and in a real start. After the checks pass, only a mission another process stores in the meantime, or an I/O failure, can leave earlier stages stored; abandon those before retrying. `dry_run` must be a JSON boolean, and `name`, `leader`, `worker`, `evaluator`, `id`, `context`, `ticket` and `parent` must be strings.

To give one stage another worker or evaluator, pass `stage_workers` or `stage_evaluators`, each an object of stage name to handle, for example `stage_evaluators={"review": "djb"}`. A stage's worker or evaluator is, in this order: its `stage_workers` or `stage_evaluators` entry, its own handle in the template, `worker` or `evaluator`, then the team member holding its role. A stage names its roles with `worker_role` and `evaluator_role`. The team named by `team:` in `.punt-labs/ethos.yaml`, else the team with the active bundle's name, fills them; the first member listed wins. A role with no member is refused. A worker and evaluator who share a role are refused. A blank `worker` or `evaluator` is refused. `show` returns `role_members`, which lists under each role the members holding it, the one who fills it first. A name that is not a stage of the pipeline is refused (`show` lists the stages), and a stage's worker and evaluator must differ. `context` is added to every stage's context, after the stage's own and a blank line; `ticket` and `budget_minutes` (a positive whole number, recorded as `budget.minutes`) are set on every stage.

`next` takes the run ID as `id` and creates the mission of each stage whose upstream stage has passed, from the plan in the run record. It returns the same shape as `start`; `existing` marks a mission that was already open, and `message` says that the run has passed. `write_set` and `criteria` replace the plan's, `context` is added after it, and `stage` is required with these when more than one stage is ready. When one mission is returned and its worker is not the leader, the next spawn of that worker is bound to it, so `mission claim` is not needed. When `start` or `next` names more than one mission, no spawn is bound: call `next` with the run ID and each `stage` just before its spawn. `next` refuses a stage whose write set overlaps an open mission, including one of another branch of the same run. A call repeated with the same arguments, after one that stopped before recording its mission, returns that mission.

`start` also writes a [run record](run-record.md). `parent` names the run
this one is part of. `status` takes the run ID as `id` and returns the state of
the run and of each stage. The MCP tool does not list runs; use
`ethos pipeline list --runs`.

## Session Roster

The session roster tracks all participants in a session.

### How It Works

Inside Claude Code, sessions are managed automatically by hooks — no manual
setup required.

1. **SessionStart** hook creates the roster with two participants: the human user (root) and the primary Claude agent.
2. **SubagentStart** hook adds each subagent to the roster.
3. **SubagentStop** hook removes the subagent.
4. **SessionEnd** hook tears down the roster.

### Starting a session from a plain terminal

When no Claude hook fires, open a session explicitly with
`ethos session start` at shell startup:

```bash
# Start (or re-attach to) an ethos session for this shell.
eval "$(ethos session start --persona bwk)"
# ETHOS_SESSION is now exported; iam, session, and mission all resolve it.
ethos whoami          # reports the declared persona
ethos session         # shows the roster
```

On teardown:

```bash
ethos session end     # deletes the roster
```

`session start` prints `export ETHOS_SESSION=<id>` on stdout (prose on
stderr), so `eval` sets the env in the calling shell. It is idempotent: with
a live `ETHOS_SESSION` it reports that session rather than minting a second,
so re-running it in a subshell or re-sourced rc is safe. Session resolution
is `--session` > `ETHOS_SESSION` > the Claude process-tree walk; outside a
session, `iam` and `mission claim` fail with an error naming
`ethos session start`.

`mission claim` works in a repository that holds the mission's contract, and
in its subdirectories and linked worktrees. In any other repository it fails
and names the mission and the repository. A claim made in one repository does
not apply to commits, audit lines or agent spawns in another.

The canonical store root **S** resolves through Git's common directory;
the invoking checkout **C** is separate. Missions share
`S/.punt-labs/ethos/`. DES-079 requires all repository-local live streams,
retained trace, overlays, locks, receipts, scratch and staging under
`S/.punt-labs/local/ethos/` in both modes. Enablement deposits, generated
`.claude/agents/`, verifier file walks and publication/index effects target C.
Publication copies are not a second mutable mission authority. Removing a
linked C distinct from S must retain even unsealed tails without SessionEnd;
deleting S or cleaning its local tree is outside that guarantee.
The mission store warns when no repo is in scope and it falls back to the
global store. Set `ETHOS_REPO_ROOT` to force the store root when
auto-resolution is wrong; a bogus override (missing dir, or no
`.punt-labs/ethos`) is refused loudly rather than silently used.

### CLI

```bash
ethos session start                   # Open a session (prints the export line)
ethos session iam archie              # Declare "I am archie" in this session
ethos session                         # Show current session roster
ethos session end                     # Delete the current session roster
```

### MCP Tools

| Tool | Method | Parameters | Description |
|------|--------|-----------|-------------|
| `session` | iam | `persona` | Declare persona in current session |
| `session` | roster | `session_id` (optional) | Return full roster with tree |
| `session` | join | `agent_id`, optional `persona`, `parent`, `agent_type` | Add participant |
| `session` | leave | `agent_id` | Remove participant |

Default `ethos serve` ignores OpenCode session metadata, preserving existing
identity/session resolution even if the metadata key is malformed. The native
OpenCode pilot requires `ethos serve --opencode-session-metadata` to opt in.
Then `identity whoami`, implicit `session roster`, and `session iam` use the
exact registered session participant from `_meta["ai.opencode/sessionID"]`.
Missing callers fail visibly; join an existing roster rather than recreating
it (`session create` overwrites). Metadata is routing context, not authentication.
See [Native OpenCode MCP identity pilot](opencode-mcp-identity.md).

### Slash Commands

| Command | Description |
|---------|-------------|
| `/ethos:enable` | Enable Ethos in this checkout |
| `/ethos:disable` | Disable Ethos in this checkout |
| `/ethos:pipeline` | Start work from a pipeline template -- list, show, pick, start, status |
| `/ethos:team` | Manage teams -- list, show, create, delete, members, collaborations |

### Roster Structure

```yaml
session: ba3bb20f
started: 2026-03-18T14:30:00Z
repo: punt-labs/ethos               # org/repo from git remote
host: dev-machine                   # short hostname
participants:
  - agent_id: mal                   # $USER — the human
    persona: mal
    parent: ~                       # root of the tree
    joined: 2026-03-18T14:30:00Z
    ext:
      biff: { tty: s001 }

  - agent_id: "19147"              # Claude PID
    persona: archie
    parent: mal
    joined: 2026-03-18T14:30:01Z
    ext:
      biff: { tty: s004 }

  - agent_id: a5734dd              # subagent ID
    persona: code-reviewer
    parent: "19147"
    agent_type: code-reviewer
    joined: 2026-03-18T14:31:15Z
    ext: {}
```

The tree structure encodes authority: root → primary agent → subagents. Any participant can walk the tree to find its initiator, delegates, or siblings.

### Persona Auto-Matching

When a subagent starts, the hook does a case-sensitive `ethos identity show "$AGENT_TYPE"` to check if an ethos identity exists with that exact handle. Identity handles are restricted to lowercase alphanumeric plus hyphens, so auto-matching only works for lowercase `agent_type` values.

```bash
# Create personas for common agent types
ethos identity create -f code-reviewer.yaml   # auto-matches agent_type "code-reviewer"
ethos identity create -f explore.yaml         # auto-matches agent_type "explore"
```

A subagent can override the default via `ethos session iam <different-persona>`.

## Extending Identities

Ethos never adds consumer-specific fields to the identity schema. Instead, it provides a generic extension mechanism — namespaced key-value storage that any tool can use.

### The Problem

Vox needs a `default_mood` on each persona. Beadle needs a `gpg_key_id`. Biff needs a `preferred_tty`. If ethos added these as core fields, every new consumer would require an ethos schema change, a new release, and cross-repo coordination.

### How Extensions Work

Extensions are stored as separate YAML files alongside the identity:

```text
~/.punt-labs/ethos/identities/
  mal.yaml                     # ethos owns — core identity fields
  mal.ext/                     # extension directory
    beadle.yaml                # beadle owns — GPG key, IMAP config
    biff.yaml                  # biff owns — preferred TTY
    vox.yaml                   # vox owns — default mood
```

Each file is a flat YAML map. Ethos never reads or interprets the contents — it only assembles the merged view when you ask for an identity.

### CLI

```bash
# Write an extension key
ethos ext set mal vox default_mood calm

# Read one key
ethos ext get mal vox default_mood
# → calm

# Read all keys in a namespace
ethos ext get mal vox
# → default_mood: calm

# List all namespaces
ethos ext list mal
# → beadle biff vox

# Delete a key
ethos ext delete mal vox default_mood

# Delete an entire namespace
ethos ext delete mal vox

# Write a machine-local overlay (not a vault)
ethos ext set --local mal vox api_token <value>
```

Each namespace has an optional local overlay for machine-specific values.
Repository overlays live at
`S/.punt-labs/local/ethos/identities/<handle>.ext/<namespace>.local.yaml`,
not beside tracked extensions. The base stays in the identity's source layer.
Global identities retain their existing sibling `.local.yaml` layout.
Reads apply per-key local precedence; ordinary writes serialize base only,
never the merged secret-bearing identity. Namespace limits, source-layer
selection and read-only bundle behavior remain unchanged. Vendor never copies
overlays. This is Git exclusion, not a vault: merged values can reach model
context (DES-057).

An old repository sibling `<namespace>.local.yaml` overlay is moved into S's
local destination above automatically, keeping every key. When an overlay
exists in both the old and the new location, keys only the old one holds are
copied into the new one, the new value wins every key both hold, and the old one
is deleted. If the two together exceed the namespace key limit, both stay and
the namespace cannot be read until keys are removed from one. Do not print values or put the merged identity into the
tracked base. Global overlays are unchanged.

### MCP Tools

| Tool | Method | Parameters | Description |
|------|--------|-----------|-------------|
| `ext` | get | `handle`, `namespace`, optional `key` | Read one key or all keys |
| `ext` | set | `handle`, `namespace`, `key`, `value` | Write a key-value pair |
| `ext` | del | `handle`, `namespace`, optional `key` | Delete key or namespace |
| `ext` | list | `handle` | List all namespaces |

### Merged View

When you read an identity (via `ethos identity get`, `identity` method `get`, or `Load()`), extensions appear under the `ext` map:

```yaml
name: Mal Reynolds
handle: mal
kind: human
email: mal@serenity.ship
ext:
  beadle:
    gpg_key_id: 3AA5C34371567BD2
  biff:
    preferred_tty: tty1
  vox:
    default_mood: calm
```

### Direct File Access (Sidecar Contract)

Tools don't need to go through ethos to read their extensions. The file path is the contract:

```text
~/.punt-labs/ethos/identities/<handle>.ext/<namespace>.yaml
```

Any tool can read its own namespace file directly — stable paths, no import dependency. This is the filesystem integration pattern; tools that prefer structured access use the CLI or MCP server instead.

For a repository identity, resolve S and the identity's source layer first.
Direct base-file reads see base only. A filesystem consumer that needs the
merged view must explicitly read the local overlay at the path above and apply
the same precedence and validation; do not infer a sibling repository overlay.

### Validation Constraints

| Field | Pattern | Limit |
|-------|---------|-------|
| Namespace | `^[a-z][a-z0-9-]*$` | 32 chars |
| Key | `^[a-z][a-z0-9_]*$` | 64 chars |
| Value | Any YAML scalar | 4096 bytes |
| Keys per namespace | — | 64 |
| Namespaces per persona | — | 32 |

### Two Scopes

Extensions exist at two independent scopes:

1. **Persona-level** (durable) — files in `<handle>.ext/`. Persist across sessions.
2. **Session-participant-level** (ephemeral) — the `ext` map on each participant in the session roster. Deleted when the session ends.

Use persona-level for defaults (Vox's preferred voice, Beadle's GPG key). Use session-level for runtime state (Biff's current TTY, Vox's active voice).

### Extension Session Context

Any extension can provide a `session_context` field containing markdown
instructions that ethos injects into agent context at session start, before
compaction, and when sub-agents spawn. This is how tools integrate behavioral context without
requiring ethos-side code changes.

```yaml
# claude.ext/quarry.yaml
memory_collection: memory-claude
session_context: |
  ## Memory

  You have persistent memory stored in quarry. Your memories survive
  across sessions and machines.

  To recall prior knowledge: /find <query>
  To persist something you learned: /remember <content>
```

Ethos iterates over all extensions, collects `session_context` values,
and emits them in sorted order after the persona block. No parsing, no
interpretation — the content is yours to define.

To set session context for your tool:

```bash
ethos ext set <handle> <your-tool> session_context "$(cat context.md)"
```

Or via MCP:

```text
Call mcp__plugin_ethos_self__ext with method="set", handle="claude",
  namespace="your-tool", key="session_context", value="..."
```

## Teams and Roles

Teams bind identities to roles for a set of repositories. Roles define
responsibilities and tool permissions. Both are first-class ethos concepts
with CLI, MCP, and layered resolution (repo-local overrides global).

### Querying Teams

```bash
ethos team list                        # List all teams
ethos team show engineering            # Show members, roles, collaborations
ethos team for-repo punt-labs/ethos    # Which team works on this repo?
ethos team schema                      # Field reference for a team YAML
```

Via MCP:

```text
Call mcp__plugin_ethos_self__team with method="show", name="engineering"
Call mcp__plugin_ethos_self__team with method="for_repo", repo="punt-labs/ethos"
```

### Querying Roles

```bash
ethos role list                        # List all roles
ethos role show go-specialist          # Show role responsibilities and tools
ethos role schema                      # Field reference for a role YAML
```

Via MCP:

```text
Call mcp__plugin_ethos_self__role with method="show", name="go-specialist"
```

### Team Schema

```yaml
name: engineering
repositories:
  - punt-labs/ethos
  - punt-labs/biff
members:
  - identity: mal
    role: ceo
  - identity: claude
    role: coo
  - identity: bwk
    role: go-specialist
collaborations:
  - from: coo
    to: ceo
    type: reports_to
  - from: go-specialist
    to: coo
    type: reports_to
```

The default team shape is human = CEO (apex), `claude` = COO, and
every specialist reports to the COO (DES-064).

### Role Schema

```yaml
name: go-specialist
model: sonnet
responsibilities:
  - Go implementation following Kernighan's principles
  - Tests with race detection and full coverage
tools:
  - Read
  - Write
  - Edit
  - Bash
  - Grep
  - Glob
```

The `tools` field is the source of truth for sub-agent tool restrictions.
DES-026 uses it to generate agent definition frontmatter.

Note: the MCP `role create` method accepts `responsibilities` and `permissions` but does not expose `tools`. To set `tools`, edit the role YAML file directly.

### How Agents Use Team Context

You don't need to query teams manually. The SessionStart and PreCompact
hooks automatically inject team context into your session — member names,
roles, responsibilities, and the collaboration graph. This context
survives compaction because PreCompact re-injects it.

Use the team and role MCP tools when you need to look up specific
details: who has a particular role, which repos a team covers, or what
tools a role permits.

## Missions

A mission is a typed delegation contract between a leader, a worker,
and an evaluator. It binds a write-set (which files the worker may
touch), success criteria, a round budget, and an optional ticket
reference into a single artifact that ethos enforces at runtime.

### Creating Missions

Two paths: YAML file for full control, or `dispatch` for quick
one-liners.

**From a YAML file:**

```bash
ethos mission create --file contract.yaml
```

```yaml
# contract.yaml
leader: claude
worker: bwk
evaluator:
  handle: djb
inputs:
  ticket: ethos-7al
write_set:                  # modify existing files (and create within)
  - internal/session/store.go
  - internal/session/store_test.go
extract_into:               # create new files only — never modify (DES-052)
  - internal/session/
success_criteria:
  - purge removes stale entries
  - test covers TTL edge case
budget:
  rounds: 2
  reflection_after_each: true
```

**From CLI flags (dispatch):**

```bash
ethos mission dispatch \
  --worker bwk \
  --evaluator djb \
  --write-set "internal/session/store.go,internal/session/store_test.go" \
  --extract-into "internal/session/" \
  --criteria "purge removes stale entries" \
  --criteria "test covers TTL edge case" \
  --context "Follow-up from PR #280" \
  --ticket ethos-7al \
  --type implement \
  --budget 2
```

Required flags: `--worker`, `--evaluator`, `--write-set`, `--criteria`.
`--criteria` is **repeatable** — pass it once per success criterion (commas
are preserved within a criterion, not treated as separators).
Optional: `--extract-into`, `--context`, `--ticket`, `--type`
(default: implement), `--budget` (default: 2), `--budget-minutes` (a
positive time box, shown by `mission show`, not enforced), `--pipeline`
(join a pipeline run: no write-set conflict with that run's open
missions), `--depends-on` (repeatable, full mission IDs) and `--replaces`
(the full ID of a mission of that run that ended without a pass; missions
that depend on it are satisfied when the new one closes with a pass). A
replacement takes the `--depends-on` IDs the ended mission had, never the
ended mission itself.
Leader is resolved from the repo's configured `agent:` value; if unset or
outside a repo, falls back to `"claude"`.

**Asymmetric semantics (DES-052).** `write_set` authorizes both
modification of existing files and creation of new files at or under
its listed paths; `extract_into` authorizes only the creation of new
files under listed directories. A new file at path P is permitted
when an `extract_into` directory is a prefix of P **or** P is
covered by `write_set`; modifying an existing file always requires a
`write_set` match — `extract_into` never grants modify rights, even
for files it created. Entries in `extract_into` are directory-shaped:
a file-shaped entry (anything with a code-file extension) is rejected
by rule 17 at validate time. See DES-052 in DESIGN.md for the full
design, including the closed six-rule cross-mission admission table.

Via MCP:

```text
Call mcp__plugin_ethos_self__mission with method="create", contract={...}
```

### Showing and Listing

```bash
ethos mission show <id>               # Contract, results, reflections
ethos mission show <id> --json        # JSON payload
ethos mission list                    # All missions
ethos mission list --status open      # Filter by status
ethos mission list --pipeline <id>    # Pipeline missions in stage order
```

`show` prints `Pipeline`, `Depends on` and `Replaces` when the contract
sets them. For a stage that ended without a pass it prints `Replaced by`
with each replacement's status and verdict, or why the search was
incomplete (`replaced_by` and `replaced_by_error` in JSON).

Via MCP:

```text
Call mcp__plugin_ethos_self__mission with method="show", mission_id="m-2026-04-14-001"
Call mcp__plugin_ethos_self__mission with method="list", status="open"
```

### Result Artifacts

Before closing a mission, the worker submits a structured result:

```bash
ethos mission result <id> --file result.yaml
ethos mission results <id>            # List all results for a mission
```

Via MCP:

```text
Call mcp__plugin_ethos_self__mission with method="result", mission_id="...", result={...}
Call mcp__plugin_ethos_self__mission with method="results", mission_id="..."
```

### Reflections and Round Advancement

After each round, the leader records a reflection and optionally
advances to the next round:

```bash
ethos mission reflect <id> --file reflection.yaml
ethos mission advance <id>
ethos mission reflections <id>
```

Via MCP:

```text
Call mcp__plugin_ethos_self__mission with method="reflect", mission_id="...", reflection={...}
Call mcp__plugin_ethos_self__mission with method="advance", mission_id="..."
Call mcp__plugin_ethos_self__mission with method="reflections", mission_id="..."
```

DES-079 keeps the full structured Reflection mandatory on submission, while
shared `contract.yaml` holds a non-null `round_decisions: {version: 1, entries: []}`
block initialized by Create. At most ten compact entries contain only `id`,
`round`, `created_at`, `author` and `recommendation`. The crossed-round prefix
and all five recommendations (`continue`, `advance`, `pivot`, `stop`, `escalate`)
remain authoritative across clones and recording modes; full prose stays local.
Malformed, explicit-null, unknown-version, duplicate-key and multi-document
authority refuses rather than defaulting to empty. Generic Update cannot erase
decisions or stale-overwrite round, lifecycle, budget or evaluator authority.

Acceptance requires durable local intent and the required event **before**
shared decision installation. A prepared event alone is not an accepted
reflection. Exact retry retains its operation ID, timestamp, original stream
and consent; recovery never auto-commits a decision. After installation,
directory-sync uncertainty or pending trace completion must be reported as
applied, not rolled back. Ordinary required-event failure rollback remains for
other mission operations. See [authority and recovery](storage-layout.md#round-authority-and-interrupted-persistence).

The actual retained file is
`S/.punt-labs/local/ethos/trace/missions/<id>/reflection-<round>.yaml`, not an
aggregate `reflections.yaml`. Its single-document envelope contains `version: 1`,
`kind: reflect`, `mission`, `decision`, `reflection`, `event`, `event_session`
(the original stream) and `publish` (captured consent). Pending detail uses the
same envelope at
`S/.punt-labs/local/ethos/missions/<id>/reflection-intents/<round>.yaml` and may
remain after acceptance. Join all five `decision` fields against the shared
round entry; the event's YAML `operationid` must equal the decision ID (JSONL uses
`operation_id`). A prepared receipt/event without a shared decision is not
accepted. Published/exported `missions/<id>/reflections.yaml` is instead a mapping
with `reflections: [...]`. See the
[filesystem shapes and authority join](storage-layout.md#reflection-files-and-the-authority-join)
for exact fields, conflict checks and unavailable-versus-unsubmitted outcomes.

Readers must distinguish no submission, a mission with incomplete round history,
submitted with detail unavailable here, corrupt optional detail and unreadable
authority. Unavailable prose is not an empty reflection list and does not change
advancement permission; malformed authority is an error/unknown. Filesystem-only
consumers have the same obligation. Quarry's indexing and later explicit repair
of incomplete memory are consumer work, which Ethos does not supply
automatically.

### Closing

Closing requires a valid result artifact for the current round:

```bash
ethos mission close <id>
ethos mission close <id> --status failed
ethos mission close <id> --status escalated
```

Closing auto-appends a summary line to `.punt-labs/ethos/missions.jsonl` for
commit-ready traceability. The JSONL file is append-only and intended
to be committed.

Via MCP:

```text
Call mcp__plugin_ethos_self__mission with method="close", mission_id="...", status="closed"
```

In a run with a record, closing the `open`, `pr` or `land` stage with a pass
checks git, on the command line and over MCP:

- `open`: the closing checkout is on a branch other than the default one.
- `pr`: the run's branch has an open or merged pull request.
- `land`: the merge has happened. A repository that publishes provenance also
  needs a verified manifest of the run on the default branch.

Ethos fetches nothing, so run `git fetch origin` before closing `land`. Each
`gh` or `glab` call gets 15 seconds. A failed check leaves the mission open.
`--status failed` and `--status escalated` run no check. A check that cannot
run says so; [run records](run-record.md) says when it then passes.

### Audit Trail

Every mission operation appends to a per-mission JSONL event log:

```bash
ethos mission log <id>                # Full event history
ethos mission log <id> --event create,close   # Filter by event type
ethos mission log <id> --since 2026-04-14T00:00:00Z
ethos mission log <id> --json
```

Via MCP:

```text
Call mcp__plugin_ethos_self__mission with method="log", mission_id="..."
```

Under DES-079, required mission events are local transactional evidence, not
best-effort audit telemetry. Shared corrections use strict versioned
`corrections.yaml` authority with durable intent/event-before-install ordering;
they change no lifecycle field. Readers union local live/archive and published
sources in either mode. Compare canonical overlapping payloads before watermark
filtering: equal identities collapse; unequal copies are loud conflicts. Keep
timestamp-collision rules distinct.

### Publication and Export (DES-079)

| Command | Behavior |
|---|---|
| `ethos mission publish <id>...` | Snapshot selected complete blame records from S into C and its actual index; no implicit trace under blame |
| `ethos pipeline publish <run> [--base <ref>] [--adr <id>]` | Publish every ended mission of a run with its run record; names the missions still open |
| `ethos provenance message <ref>` | Generate the squash body for the final publication commit |
| `ethos provenance verify <ref>` | Verify inventory, references and source associations against the actual commit |
| `ethos mission export <id> [--dir]` | Existing portability operation: redacted contract and final result, without staging |
| `ethos mission export <id> --full` | Explicitly share retained selected-mission trace regardless of original mode, without staging |

Publication includes inline decisions, **all accepted results**, delegation
records, corrections, selected summary rows and applicable ADRs (mission-linked
plus explicitly selected IDs). Per-mission locked snapshot cuts are not a
repository-wide instant. A versioned inventory marks required/optional records;
unknown kinds, missing required records and divergent edits refuse. A private
candidate index must preserve unrelated staged entries and install only if the
starting actual index still matches under Git's index lock. Revalidate against
the actual committing index, including `GIT_INDEX_FILE` and partial commits;
report partial checkout installation separately from index success.

Immutable manifests retain explicit mission/delegation tuples, source-snapshot
paths, blob identities, ranges and branch-derived evidence sufficient after
branch deletion. Historical reads use the manifest-bearing commit; later blame
uses that commit's original filename and line. Ambiguity stays ambiguous, never
a first-delegation or ticket guess. Changed source blobs require regeneration.
The supported [GitHub squash route](example/07-pr-and-merge.md#des-079-squash-route)
supplies the generated body, pins the reviewed head, then fetches and verifies
the actual merge SHA. Local hooks do not run on GitHub's squash server; failed
verification is failed provenance.

Plain export defaults to C's root regardless of cwd; explicit `--dir` remains
cwd-relative. Full export first snapshots/seals the mission's unsealed tail
locally, then exports retained prompts, reflections and mission chunks through
redaction. Missing expected history reports incomplete, not empty success.
It excludes session audits, unrelated missions, live files as files, scratch,
raw quarantine, overlays, agent artifacts and transcripts. Existing immutable
chunks stay unchanged. Exported files use ordinary `git add`, never force-add.

### Linting

Advisory pre-delegation linter with heuristic checks:

```bash
ethos mission lint contract.yaml
ethos mission lint contract.yaml --json
```

## Audited Delegation

Every `Agent` tool call is allocated a `delegation_id` and the spawn's
subsequent audit entries are tagged with it. Two tiers differ in what
they write:

| Tier | When | Persistence | Enforcement |
|------|------|-------------|-------------|
| A | `Agent(...)` with no `MISSION_ID` | `delegation_id` only; tool calls land in the per-session `audit.jsonl` tagged with it | Advisory stderr line; spawn always allowed |
| B | `MISSION_ID` set, OR inherited from a parent contract | Same audit tagging plus shared per-delegation `record.yaml`; DES-079 retains optional prompt detail locally | Preconditions, depth limit, write-set, hash gate |

The forensic answer to "what did this spawn do" comes from
`ethos audit show --delegation <id>` for either tier; the Tier B
`record.yaml` adds the contract, verdict, and prompt-hash binding.

The `PreToolUse` hook routes on `Agent` calls:

1. `MISSION_ID` env set → Tier B by explicit dispatch.
2. `MISSION_ID` unset, `PARENT_DELEGATION_ID` set → try Tier B by
   inheritance; walk the parent contract's `delegations[]` for a
   matching `spawn_pattern`. Falls through to Tier A on any miss or
   error (inheritance is non-blocking).
3. Neither set → Tier A.

On every path the hook emits an `additional_env` block consumed by
the spawned worker: `DELEGATION_ID`, `PARENT_DELEGATION_ID`,
`PARENT_SESSION_ID`. Tier B also emits `MISSION_ID` and
`MISSION_ARTIFACTS_DIR`. DES-079 requires that worker artifact destination to
be local scratch under S's local tree, never the tracked delegation directory.
Desk and other direct readers must discover local versus published prompts and
this local artifact destination explicitly. Agent-owned files are not
automatically exported or redacted.

Refusal reasons (Tier B only — Tier A is always allow):

- `resolving mission store: <err>` — global root unreachable
- `resolving MISSION_ID "<id>": <err>` — malformed or missing contract
- `allocating delegation id: <err>` — counter file unwriteable
- `acquiring mission lock for "<id>": <err>` — per-mission flock failure
- `resolving global root for delegation lock: <err>` — UserHomeDir failed
- `acquiring delegation lock for "<id>": <err>` — per-delegation flock failure
- `writing delegation skeleton for "<id>": <err>` — atomic record write failed
- `resolving max_delegation_depth: <err>` — repo config error
- `walking parent_delegation chain for "<id>": <err>` — corrupt or missing ancestor
- `max_delegation_depth <limit> exceeded by depth <proposed> for "<id>"` — chain too deep

Every refusal closes the skeleton (if already written) with
`verdict=aborted` so depth refusals are queryable via
`ethos audit show --delegation <id>`.

### Contract Fields

DES-054 phase 3 adds three optional fields to the mission Contract:

```yaml
preconditions:                          # admission gates
  - form: implicit                      # target file_path must have been Read
    message: "Read the target file before editing it"
  - form: explicit
    require_read:
      - DESIGN.md
      - ${inputs.references.0}          # ${inputs.X} substitution
    message: "Read DESIGN.md and the first reference before writing"

strict_preconditions: true              # default; *bool — explicit false opts into warn-mode

delegations:                            # per-spawn templates
  - role: implementation
    spawn_pattern: "bwk|rsc"            # anchored regex against agent_type
    inherits_contract: true             # child runs Tier B under this contract
    extract_into:                       # new-file-creation allowlist for the child
      - internal/session/
  - role: review
    spawn_pattern: "djb"
    inherits_contract: true
```

**Preconditions** are evaluated by the `PreToolUse` hook before
every non-Read tool call under a Tier B contract. *Implicit* form
requires the tool input's target paths to have been Read in this
session. *Explicit* form requires every `require_read` entry — after
`${inputs.X}` substitution — to have been Read. Supported keys:
`${inputs.ticket}`, `${inputs.files.N}`, `${inputs.references.N}`.

A *violated* predicate always blocks with the contract's `message`.
An *unevaluable* predicate (malformed substitution, missing input,
unreadable audit log) blocks under `strict_preconditions: true`
(default) and warns + allows under `strict_preconditions: false`.

**Delegations** authorize child `Agent` spawns to inherit this
contract. `spawn_pattern` is admission-time-validated as an anchored
regex (`^(?:<pattern>)$`); a malformed pattern is rejected at
`mission create`, not at runtime match time.

### Commands

```bash
ethos audit show --delegation <id>             # forensic query across sessions
ethos audit show --delegation <id> --format text
ethos audit seal [--dry-run]                   # immutable archive; DES-079 defaults to local, not staged
```

Live lines and immutable archives are kept at S in **both** modes.
Default `record: blame` sealing neither queries nor changes the index and
stages no trace. Full mode adds eligible published copies in C, including
sealed session audits, while retaining the local copy. Consent belongs to
each immutable entry, not the file, session or seal-time mode. Missing/legacy
consent is private. Mode changes alone publish nothing, never promote older
private entries and never delete already published history. Captured eligible
pending copies remain retryable even after returning to blame.

`ethos audit show` unions local live/archive and published sources and prints
matching `delegation_id` entries, refusing divergent copies and exposing
corruption or gaps. A corrupt sealed chunk is salvaged automatically by the
next ethos run (decodable lines are redacted into a replacement chunk, raw
bytes deleted, digests logged). JSON output is one entry per line and is
itself a valid audit-log fragment — pipes cleanly into `jq`.

Audit recording failures remain visible without blocking a tool call. Manual
archive commands report errors. Default-blame commit-context archival failure
reports retained state and permits unrelated source commits; invalid config and
required blame/full publication failure block. Required mission-event failure
is a separate transactional domain, not successful best-effort acceptance.

### Commit-Msg Trailer Hook

`plugin/hooks/commit-msg.sh` appends `Mission: <id>` and `Delegation: <id>`
git trailers when `MISSION_ID` and `DELEGATION_ID` are set in the
environment. Idempotent. `install.sh` installs it as the repo's
`.git/hooks/commit-msg` automatically (no clobber if an unrelated
hook is already present). Queryable with
`git log --grep="Mission: m-2026-05-23-001"`.

### max_delegation_depth

Default ceiling 16. Walks `parent_delegation` on every Tier B
dispatch and refuses when adding the new spawn would exceed the
limit. Override per repo:

```yaml
# .punt-labs/ethos.yaml
max_delegation_depth: 32
```

Value `0` means default; negative surfaces as a refusal (no silent
clamp).

Full feature reference, including audit-log shape, the lock model,
forensic query recipes, and the migration runbook:
[docs/audited-delegation.md](audited-delegation.md).

## Pipelines

Pipeline templates are multi-stage workflows composed from archetypes.
Each stage becomes a mission with dependency ordering.

### Listing and Showing

```bash
ethos pipeline list                   # All 13 templates
ethos pipeline list --json
ethos pipeline pick                   # Situation-to-template table
ethos pipeline show diagnose          # Stages, archetypes, defaults
ethos pipeline show diagnose --json
```

A template file may set two optional one-line fields. `when` is the situation
the template fits, and `ends_with` is the deliverable a run ends in:

```yaml
name: fix
description: Fix a bug with a known cause
when: A bug whose cause is known
ends_with: A merged fix with its test
```

`list` and `show` print both when set, in text and in `--json`.

### Starting

```bash
ethos pipeline start diagnose \
  --var feature=session-leak \
  --var target=internal/session/ \
  --ticket PL-1 \
  --leader foundation-coo \
  --worker foundation-implementer \
  --evaluator foundation-reviewer
```

Creates the mission of each stage that takes no input, usually one, and records
a plan for each later one. `ethos pipeline next <run>` creates a later stage's
mission once the stage it waits on has passed; its `depends_on` names that
mission. When more than one mission is named, no spawn is bound: run
`ethos pipeline next <run> --stage <name>` just before each spawn. Every stage is checked before any mission is created:
contract validation, evaluator resolution, and write-set overlap with
the missions already open, the redaction of each record, and an ID for
every stage from the day's counter (999 a day). A failure creates nothing
and names every stage that fails, never a stand-in mission ID. A later
stage's write-set overlap is only a warning, and `next` checks it again. An `--id`
that a stored mission already carries is refused, so a second run cannot
take the first run's write-set exemption. `--dry-run` runs the same checks
and previews the contracts without creating them: a table with each stage's
worker, evaluator and dependencies, then each stage's ticket, time box,
write set, success criteria and context. The context every stage shares is
printed once, under the table. With `--json`, a dry run and a real
start give each mission `stage`, `id`, `type`, `depends_on`, `worker`,
`evaluator`, `write_set`, `success_criteria`, `context`, `ticket` and
`budget_minutes`, as the stored contract has them: each mission's whole
context, redacted. After the checks pass,
only a mission another process stores in the meantime, or an I/O failure,
can leave earlier stages stored; abandon those before retrying.

Full flag list: `--var key=value` (repeatable), `--leader`, `--worker`,
`--evaluator`, `--id` (the run ID, generated if omitted), `--parent`,
`--dry-run`, `--stage-worker stage=handle` and
`--stage-evaluator stage=handle` (repeatable; the override wins over the
stage's own handle, `--worker` and its role; an unknown stage name is
refused, and a stage's worker and evaluator must differ), `--context` (added after
each stage's own context), `--ticket` and `--budget-minutes` (set on
every stage).

### Runs

```bash
ethos pipeline next <run>             # Create the mission of the ready stage
ethos pipeline next <run> --stage <name> --items <file>  # A child run per item
ethos pipeline status <run>           # State of the run and of each stage
ethos pipeline list --runs            # Every run with a record
ethos pipeline start build ... --parent <run>
```

A run with several stages that start pipelines takes `--items` only with
`--stage`. Each stage has its own list in the result of the mission that chose
the work. For `deliver` of `iterate`, give `[]` only when that result says its
list is empty. Its `accept` list is a forecast: after `deliver` passes, check
the tracker and give the stories as they stand then, adding or removing from the
list; give `[]` only when that check finds none.

`start` prints the run ID. [Run records](run-record.md) describes the record,
the states and what `status` reports when this copy lacks a mission. A stage
with `pipeline:` starts [one child run per item](run-record.md#stages-that-start-pipelines);
the MCP `pipeline` next takes the same list as `items`. Every item needs a
ticket. An empty list passes the
stage with no child run.

### Available Templates

| Template | Stages | When to use | Ends with |
|----------|--------|-------------|-----------|
| `accept` | 3 | A story split into several tasks, all of them merged | Each acceptance criterion shown met, and the story closed or reopened |
| `build` | 7 | What to change is known: a ready task, or a bug whose cause is known | A verified merge and a closed issue |
| `conceive` | 7 | A new product or feature idea that nobody has decided to pursue | A PR/FAQ ruled on and merged, and issues for what was approved |
| `design` | 6 | How it should work inside is undecided: architecture, a protocol or a state machine | An accepted, merged decision record or specification, and issues to build it |
| `diagnose` | 8 | A bug whose cause is unknown | The cause recorded, the fix merged, the issue closed |
| `document` | 6 | Documentation of what already exists; no behaviour changes and nothing is being decided | Merged documentation |
| `groom` | 4 | The whole backlog is stale or unranked, at any time | Every open issue checked, ranked and updated in the tracker |
| `iterate` | 7 | One iteration is ending and the next must be chosen | The last iteration closed, every chosen issue delivered and each finished story accepted or reopened |
| `monitor` | 5 | A release or deployment has just gone out | The release confirmed healthy for the stated period, or an incident issue filed that says what was rolled back or held |
| `prototype` | 4 | How it should look or behave is undecided, and a person must see it to rule | Approved screenshots attached to issues as the specification |
| `release` | 5 | Merged work is ready to publish as a version | A published release and its issues closed |
| `shape` | 3 | One issue is wanted but lacks acceptance criteria or an estimate, and no open question blocks writing them | An issue with a story, criteria and an estimate |
| `spike` | 3 | One factual question blocks an estimate or a decision, and evidence can answer it | The answer recorded on the issue |

## Archetypes

Archetypes are typed subtypes for missions, each named for what its stage
produces. Each defines default constraints: whether an empty write-set is
allowed, the round budget, and required fields.

| Archetype | Empty write-set | Typical use |
|-----------|-----------------|-------------|
| `write` | No | Prose: a story, PR/FAQ, design, specification or documentation |
| `prototype` | No | Something to look at, plus screenshots of it |
| `implement` | No | Code changes; the worker cannot be the leader |
| `investigate` | No | Reproduce, trace, and fix with evidence |
| `review` | No | Critique or code review; the reviewed files are not changed |
| `demo` | Yes | What the real entry point printed, with the tested commit |
| `decide` | Yes | The agent prepares the question and options; only a person rules |
| `tracker` | Yes | Propose issue-tracker changes, get one approval, write them |
| `git` | Yes | Branch, pull request and merge steps |
| `task` | No | Execute a specific instruction |
| `inbox` | Yes | Process unread email, read-only |

Set the archetype via `--type` on dispatch or the `type` field in
contract YAML. Defaults to `implement`.

An archetype may also carry `extract_into_constraints` — a glob
allowlist that bounds the directories a leader may name in
`extract_into` (DES-052). Of the shipped archetypes, only `investigate`
sets one: `docs/**` and `.tmp/**`.

## Foundation Starter Team

Ethos ships with the `foundation` starter team: a CEO/COO leadership pair
plus 6 specialists (product, designer, architect, implementer, reviewer,
security). The COO is
the hub: every specialist reports to it, and it reports to the CEO
(DES-064).

Configure your repo to use it:

```yaml
# .punt-labs/ethos.yaml
agent: claude
active_bundle: foundation
team: foundation
```

See [team setup](team-setup.md) for the full guide.

## Repo Configuration

Ethos reads per-repo configuration from S's `.punt-labs/ethos.yaml`:

```yaml
agent: claude             # handle of the primary agent identity
team: engineering         # team name for session context
active_bundle: foundation # optional: bundle for layer 2 resolution
record: blame             # DES-079: default when omitted; full opts in prospectively
```

| Field | Default | Description |
|-------|---------|-------------|
| `agent` | *(none)* | Handle of the primary agent identity. When set, ethos injects this persona at session start. When omitted, no agent persona is injected. |
| `team` | *(none)* | Team name. When set, ethos injects members, roles, and collaboration graph into session context. |
| `active_bundle` | *(none)* | Bundle name for layer 2 resolution. Omit if not using bundles. |
| `record` | `blame` | DES-079: `blame` retains trace locally; `full` additionally publishes eligible entries. Invalid values fail visibly on CLI, hooks and MCP. |

Resolve and validate roots plus policy once at request entry, including each
call in a long-lived MCP server; subordinate operations use that immutable
snapshot. A concurrent config edit must not change an in-flight operation's
destinations or consent, and concurrent requests must not mutate shared policy.

### Three-layer resolution

Ethos resolves identities, roles, and teams through three layers.
First match wins:

1. **Repo-local** — `.punt-labs/ethos/` in the repo (files checked in
   directly, or a shared team repo mounted as a git submodule)
2. **Active bundle** — `.punt-labs/ethos-bundles/<name>/` (repo-local)
   or `~/.punt-labs/ethos/bundles/<name>/` (global), controlled by the
   `active_bundle` field in `.punt-labs/ethos.yaml`
3. **Global** — `~/.punt-labs/ethos/`

Each layer holds the same subdirectories (`identities/`,
`personalities/`, `writing-styles/`, `talents/`, `roles/`, `teams/`).
When no `active_bundle` is set, layer 2 is skipped.

Attribute content (personalities, writing styles, talents) resolves
through the full repo → bundle → global chain, regardless of which
layer the identity record itself came from (DES-051). A repo-local
attribute file shadows the bundle's, which shadows global. So a
bundle-sourced — or even a global-sourced — identity picks up a
repo-local personality override when one is present.

Three ways to provide team data:

- **Shared team submodule** (layer 1) — `git submodule add` your org's
  team repo at `.punt-labs/ethos/`. All repos share one source of truth.
- **Repo-local files** (layer 1) — check project-specific identities
  directly into `.punt-labs/ethos/`. For teams unique to one project.
- **Bundle** (layer 2) — set `active_bundle` in `.punt-labs/ethos.yaml`.
  Ethos ships the `foundation` starter bundle for new orgs. Custom
  bundles added via `ethos team add-bundle <git-url>`.

These compose: a repo can override bundle identities with repo-local
files, or use a shared submodule with global fallbacks.

Full setup guide: [docs/team-setup.md](team-setup.md).

## Identity Resolution

Human and agent identities are resolved automatically — no manual
"set active" step required.

**Human resolution** (stops at first match):

| Step | Source | Match field |
|------|--------|-------------|
| 1 | `iam` declaration | Explicit persona set via `ethos session iam` |
| 2 | `git config user.name` | Identity `github` field |
| 3 | `git config user.email` | Identity `email` field |
| 4 | `$USER` | Identity `handle` field |

> Step 2 resolves when `git config user.name` is set to the GitHub
> username (a common convention for developers). If `git config
> user.name` contains a display name like "Jane Freeman" rather than
> a GitHub handle, this step will not match.

**Agent resolution** — per-repo `.punt-labs/ethos.yaml`:

```yaml
agent: claude
```

When `agent:` is unset, the primary agent has no persona.

## Hooks

Ethos registers 6 hooks in `plugin/hooks/hooks.json`:

| Hook | Script | Purpose |
|------|--------|---------|
| `SessionStart` | `session-start.sh` | Create roster, inject identity context and persona (personality + writing style + talents) |
| `PreCompact` | `pre-compact.sh` | Re-inject full persona block + team context before context compression -- prevents behavioral drift |
| `SubagentStart` | `subagent-start.sh` | Add subagent to roster, auto-match and inject persona |
| `SubagentStop` | `subagent-stop.sh` | Remove subagent from roster |
| `SessionEnd` | `session-end.sh` | Delete roster and PID-keyed session file |
| `PostToolUse` | `suppress-output.sh` | Suppress raw MCP tool output (matched to `mcp__plugin_ethos(-dev)?_self__.*`) |

### Session Discovery

Hooks receive `session_id` on stdin. Non-hook callers (Biff, Vox) discover the session ID through a PID-keyed file:

```text
~/.punt-labs/ethos/sessions/current/<claude-pid>
```

The `SessionStart` hook writes this file. Any descendant process walks the process tree to the topmost `claude` ancestor PID, reads this file, and gets the session ID.

## Persona Animation

Claude Code agent definitions (`.claude/agents/<handle>.md`) define *what* the agent does — tools, scope, principles. Ethos identities define *who* the agent is — personality, writing style, temperament. They complement each other. Persona animation connects the two: ethos hooks inject behavioral content from the identity into the agent's context at lifecycle events.

### How It Works

Three hooks inject persona content automatically:

1. **SessionStart** — loads the primary agent's identity and injects full personality content, writing style content, and talent slugs into the session context. This replaces the old one-line identity confirmation with a structured persona block.

2. **PreCompact** — re-injects the full persona block + team context before context compression. A condensed version was tried and rejected -- behavioral drift returned within 2-3 compaction cycles.

3. **SubagentStart** — when a subagent spawns, ethos auto-matches its `agent_type` to an identity handle. If a match is found, the subagent's personality and writing style content are injected into its context at spawn time.

Talent slugs are listed but not expanded inline — full talent content is available on demand via `ethos talent show <slug>`.

### Creating an Agent with Persona

1. **Create the ethos identity** with personality and writing style:

   ```yaml
   # .punt-labs/ethos/identities/bwk.yaml
   name: Brian K
   handle: bwk
   kind: agent
   personality: kernighan
   writing_style: kernighan-prose
   talents:
     - engineering
   ```

2. **Create the Claude Code agent definition** at `.claude/agents/bwk.md`. This file defines tools, scope, and working principles — the operational spec.

3. **Match the names.** The agent definition's `name:` in frontmatter must match the ethos identity's `handle:`. This is how SubagentStart finds the persona.

4. **On spawn**, ethos hooks inject the personality and writing style content into the agent's context automatically. The agent .md file does not need to call `ethos identity get` — the identity is already present.

### What Goes Where

| File | Defines | Example content |
|------|---------|----------------|
| `.claude/agents/bwk.md` | What the agent does | Tools, principles, working style, scope |
| `.punt-labs/ethos/identities/bwk.yaml` | Who the agent is | Personality slug, writing style slug, talents |
| `personalities/kernighan.md` | How the agent thinks | Temperament, design principles, debugging approach |
| `writing-styles/kernighan-prose.md` | How the agent writes | Sentence structure, naming conventions, comment style |

See [docs/persona-animation.md](persona-animation.md) for the full design.

## Identity Schema Reference

```yaml
name: Mal Reynolds                    # required
handle: mal                           # required, unique, used as filename
kind: human                           # required: "human" or "agent"
email: mal@serenity.ship              # beadle channel binding
github: mal                           # biff channel binding
agent: .claude/agents/mal.md          # claude code agent binding
writing_style: concise-quantified     # slug → writing-styles/concise-quantified.md
personality: principal-engineer       # slug → personalities/principal-engineer.md
talents:                               # slugs → talents/<slug>.md
  - formal-methods
  - product-strategy
```

The `agent` field is a channel binding — like email or GitHub. Ethos defines *who*. The agent `.md` file defines *what tools and workflow*. Voice configuration lives in the `ext/vox` namespace, not as a core field.

## Automatic storage upgrade

Private diagnostics live in `~/.punt-labs/ethos/logs/ethos.log` (directory `0700`,
file `0600`), rotating at 5 MiB with five backups. Invocation and tool outcomes
contain no arguments, flag values or user content. Repair diagnostics retain
redacted paths and errors. Old `repair.log` files are left untouched. Audit and
session streams remain separate; shell hook wrappers still use `hook-errors.log`.

Private local usage records live in `~/.punt-labs/ethos/telemetry.db` (`0600`),
with 90-day retention. They never leave the machine and contain only validated
command, hook and tool enums, outcomes, exit codes and durations, not content or
identifiers. Command-path enums use hyphens between words. Set
`ETHOS_TELEMETRY=off` or `PUNT_TELEMETRY=off` to disable capture entirely.

Ethos upgrades its own storage; no command exists for it. Every CLI command,
hook and MCP call first checks a stamp, one at
`S/.punt-labs/local/ethos/layout.yaml` and one at
`~/.punt-labs/ethos/layout.yaml`. When a stamp is missing, ethos converts older
layouts into the shared local zone and appends what it did to
`~/.punt-labs/ethos/logs/ethos.log`. The only output is one line, and only when
something changed:

```text
ethos: upgraded storage (N items; see ~/.punt-labs/ethos/logs/ethos.log)
```

A busy lock defers the upgrade to the next run, which resumes it. Losses are
logged, never fatal. `ethos doctor` shows the layout in its `Storage` row: `PASS` when every residual condition is settled, `WARN` with the action to take otherwise; `ethos doctor --verbose` lists every residual.
Shared identities, contracts, results, corrections, provenance and ADRs,
private credentials, configuration, global data and agent-owned files are never
moved or deleted. Ethos makes no commit; the only thing it stages is the removal
of tracked machine-local files from the index. Reconnect
long-lived MCP servers after installing a new binary. The steps and their
order are in [storage-layout.md](storage-layout.md#automatic-storage-upgrade).

## Storage Layout

The following DES-079 paths are the shipped layout. S is the
canonical store root; C is the invoking checkout. A "Yes" means intended for
Git, not automatically staged/committed. The complete authority, reader and
failure contract is [storage-layout.md](storage-layout.md).

| Scope | Path | Git-tracked? |
|-------|------|-------------|
| Repo config | `S/.punt-labs/ethos.yaml` | Yes |
| Repo-local (layer 1) | `S/.punt-labs/ethos/<subdir>/<file>` | Yes |
| Bundle — repo (layer 2) | `.punt-labs/ethos-bundles/<name>/<subdir>/<file>` | Yes |
| Bundle — global (layer 2) | `~/.punt-labs/ethos/bundles/<name>/<subdir>/<file>` | No |
| Global (layer 3) | `~/.punt-labs/ethos/<subdir>/<file>` | No |
| Repo agents | `C/.claude/agents/<handle>.md` | Yes |
| Repo extension overlays | `S/.punt-labs/local/ethos/identities/<handle>.ext/<ns>.local.yaml` | No |
| Global identities | `~/.punt-labs/ethos/identities/<handle>.yaml` | No |
| Extensions | `~/.punt-labs/ethos/identities/<handle>.ext/<ns>.yaml` | No |
| Global talents | `~/.punt-labs/ethos/talents/<slug>.md` | No |
| Global personalities | `~/.punt-labs/ethos/personalities/<slug>.md` | No |
| Global writing styles | `~/.punt-labs/ethos/writing-styles/<slug>.md` | No |
| Global roles | `~/.punt-labs/ethos/roles/<name>.yaml` | No |
| Global teams | `~/.punt-labs/ethos/teams/<name>.yaml` | No |
| Sessions | `~/.punt-labs/ethos/sessions/<id>.yaml` | No |
| Session locks | `~/.punt-labs/ethos/sessions/<id>.lock` | No |
| Current session | `~/.punt-labs/ethos/sessions/current/<pid>` | No |

### DES-079 — shared authority, retained local trace, explicit publication

Mission IDs still encode the date. Local trace mirrors record-relative paths
under `trace/`, including dated session chunk directories. Full-mode publication
adds copies under C's record tree; it never relocates the only archive there.

| Scope | Path | Git-tracked? |
|-------|------|-------------|
| Contract with inline decisions | `S/.punt-labs/ethos/missions/<id>/contract.yaml` | Yes |
| All accepted results | `S/.punt-labs/ethos/missions/<id>/results.yaml` | Yes |
| Shared corrections | `S/.punt-labs/ethos/missions/<id>/corrections.yaml` | Yes |
| Tier B delegation record | `S/.punt-labs/ethos/missions/<id>/delegations/<d>/record.yaml` | Yes |
| Summaries; repo ADRs | `S/.punt-labs/ethos/{missions.jsonl,adrs/<id>.yaml}` | Yes |
| Pipeline run records | `S/.punt-labs/ethos/runs/<run-id>.yaml` ([run records](run-record.md)) | Yes |
| Mission event live file | `S/.punt-labs/local/ethos/missions/<id>/<sid>.log.jsonl` | No |
| Session audit live file | `S/.punt-labs/local/ethos/sessions/<sid>.audit.jsonl` | No |
| Prompts, full reflections, sealed mission/session chunks | `S/.punt-labs/local/ethos/trace/` plus record-relative path | No |
| Publication copies and immutable manifests | `C/.punt-labs/ethos/` selected paths; `provenance/` manifests | Yes |
| Repository locks, receipts, eligibility metadata, scratch and temporaries | `S/.punt-labs/local/ethos/` | No |
| Mission contract, outside a repository | `~/.punt-labs/ethos/missions/<mission-id>.yaml` | No |
| Session audit log, outside a repository | `~/.punt-labs/ethos/sessions/<session-id>.audit.jsonl` | No |
| Mission ID counter | `~/.punt-labs/ethos/counters/missions-YYYY-MM-DD` | No |
| Delegation ID counter | `~/.punt-labs/ethos/counters/delegations-YYYY-MM-DD` | No |

Each Tier B `record.yaml` carries the on-disk
[`Delegation`](audited-delegation.md) shape: `id`, `tier`,
`mission`, `parent_delegation`, `parent_session`, `agent_type`,
`spawn_pattern`, `created_at`, `closed_at`, `verdict`, `prompt_hash`,
`reason`. Repository staging, including rollback, uses S's local zone with
file sync, atomic rename/link and destination-directory sync as applicable.
`EXDEV` refuses with the old target intact; no adjacent temporary or copy-over
fallback. Post-rename sync failure means applied/durability unconfirmed.

Lock acquisition order (LIFO release via `defer`):

```text
per-mission (LOCK_SH) → per-delegation (LOCK_EX)
```

DES-079 places repository locks under S's local tree, shared by linked
checkouts regardless of mode. Preserve distinct lock domains and acquisition
order, including mission-state → event-stream ordering for reflection/correction.
Quiesce old writers before changing paths: a moved pathname does not move an
already-held lock inode. The Tier B per-mission lock is
**shared** so two Tier B spawns under one mission do not serialize.
The per-delegation lock is **exclusive** so the skeleton write is the
sole writer for its ID.

Counters use the sibling per-namespace per-date pattern: each file
is a single integer, flock-guarded, and adding a new namespace adds
a new sibling file without changing any existing one (DES-054
invariant I9-counter). Session rosters and PID pointers stay under
`~/.punt-labs/ethos/sessions/` because they reference live process
state; repository audit history uses canonical S-local retention.

Full audited-delegation reference:
[docs/audited-delegation.md](audited-delegation.md).
