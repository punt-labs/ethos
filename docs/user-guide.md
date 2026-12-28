# Ethos User Guide

This guide covers using Ethos day to day, after installation. For the first
install and setup, follow the [Quick Start](../README.md#quick-start). For
every command and MCP tool, read the [Agent Guide](agent-guide.md).

## Turn Ethos On in a Repository

Ethos does nothing in a repository until you enable it there.

```bash
ethos enable
```

This turns Ethos on for you alone in the current checkout. It writes a guide,
an import line in `CLAUDE.local.md`, and permissions in
`.claude/settings.local.json`, all of which Git ignores.

```bash
ethos enable --scope project
```

This shares the same integration with everyone who clones the repository:
the guide, the import line, the permissions in `.claude/settings.json`, and
the Git hooks that add commit trailers and seal the audit log. Commit the
files it writes.

`ethos disable` and `ethos disable --scope project` reverse each. Add
`--opt-out` to the project disable to record a committed opt-out, which keeps
Ethos off for everyone who clones the repository. Clear it with
`ethos enable --scope project --clear-opt-out`. Identities, missions and
audit data stay on disk when Ethos is off. `ethos status` shows which file
decided the current state.

After upgrading Ethos, refresh the deposited guide and the generated agent
files. Use the scope you enabled with:

```bash
ethos enable --refresh
```

```bash
ethos enable --scope project --refresh
```

Details: [Enable / Disable](enable-disable.md).

## Start Work From a Pipeline

A pipeline is a template of stages, such as implement, review, demo and merge.
Starting it creates one mission per stage. Each mission records the run's
ID and the stage it depends on.

Pick the template whose situation fits yours:

| Template | When to use it | What a run ends in |
|----------|----------------|--------------------|
| `conceive` | A new product or feature idea that nobody has decided to pursue | A PR/FAQ ruled on and merged, and issues for what was approved |
| `groom` | The whole backlog is stale or unranked, at any time | Every open issue checked, ranked and updated in the tracker |
| `shape` | One issue is wanted but lacks acceptance criteria or an estimate, and no open question blocks writing them | An issue with a story, criteria and an estimate |
| `prototype` | How it should look or behave is undecided, and a person must see it to rule | Approved screenshots attached to issues as the specification |
| `design` | How it should work inside is undecided: architecture, a protocol or a state machine | An accepted, merged decision record or specification, and issues to build it |
| `spike` | One factual question blocks an estimate or a decision, and evidence can answer it | The answer recorded on the issue |
| `iterate` | One iteration is ending and the next must be chosen | The last iteration closed and the next one's issues ready |
| `build` | What to change is known: a ready task, or a bug whose cause is known | A verified merge and a closed issue |
| `diagnose` | A bug whose cause is unknown | The cause recorded, the fix merged, the issue closed |
| `document` | Documentation of what already exists; no behaviour changes and nothing is being decided | Merged documentation |
| `accept` | A story split into several tasks, all of them merged | Each acceptance criterion shown met, and the story closed or reopened |
| `release` | Merged work is ready to publish as a version | A published release and its issues closed |

```bash
ethos pipeline pick    # which template fits which situation
ethos pipeline list
```

```bash
ethos pipeline show build
```

Preview the missions before creating them:

```bash
ethos pipeline start build --var feature=login --var target=internal/login --ticket PL-1 --leader claude --worker foundation-implementer --evaluator foundation-reviewer --dry-run
```

The handles come from the starter team that `ethos setup` installs;
`ethos identity list` shows the ones you have. The leader, `claude`, is the
agent identity setup creates for your Claude Code session.

`ethos pipeline show <name>` prints each stage's write set with the
template variables in braces, such as `{feature}`; pass each with `--var`. Run
the same command without `--dry-run` to create the missions. `--stage-worker` and
`--stage-evaluator` (`stage=handle`) set one stage's worker or evaluator.
`--context`, `--ticket` and `--budget-minutes` apply to every stage.

Inside Claude Code, the `pipeline` MCP tool does the same with the methods
`list`, `show` and `start`.

Before spawning a stage's worker, bind the next agent spawn to that stage's
mission:

```bash
ethos mission claim <mission-id>
```

For a single task that needs no pipeline, `ethos mission dispatch` (or the
`mission` MCP tool's `dispatch` method) creates one mission and binds the next
spawn in one step. Details: [Archetypes and Pipelines](archetypes-and-pipelines.md).

## The Mission Contract

A mission contract is a YAML file. It names the worker, the evaluator, the
write set (the files the worker may change), the success criteria and the
number of review rounds.

```yaml
leader: claude
worker: foundation-implementer
evaluator:
  handle: foundation-reviewer
write_set:
  - internal/hook/generate_agents.go
  - internal/hook/generate_agents_test.go
success_criteria:
  - detect project type at generation time
  - tests cover Go, Python, and generic fallback
budget:
  rounds: 2
  reflection_after_each: true
```

The evaluator's identity is pinned with a hash when the mission is created,
so it cannot be swapped during the mission. Each round, the worker submits a
result and the evaluator reviews the work. The leader then records a
reflection that decides whether to run another round or close the mission.

For a worker, the write set is not enforced: it is a promise that the
evaluator checks in the diff. When the evaluator runs, Ethos blocks its
`Write` and `Edit` calls outside the write set, and its MCP calls that write
into the repository. The write set never blocks `Bash`. Separately, a contract's
preconditions can block any agent's tool call until a required step, such as
reading a file, has happened. See [Workflow](workflow.md) for what the write
set does and does not enforce.

## Trace a Line of Code to Its Mission

When Ethos is enabled with `--scope project`, the commit-msg hook adds
`Mission:` and `Delegation:` trailers to commits made under a mission. From a
line of code you can follow the trail back to the prompt and every tool call.
The prompt and the tool-call log are kept under `.punt-labs/local/ethos/` in
the main checkout, so a fresh clone does not have them. Run these commands
from the main checkout. The SHAs and IDs below are illustrative.

```text
$ git blame -L 42,42 internal/hook/generate_agents.go
abc1234 (bwk  2026-05-25  42) func projectFilePatterns(repoRoot string) string {

$ git log --format='%(trailers)' abc1234
Mission: m-2026-05-25-002
Delegation: d-2026-05-25-011

$ ethos mission show m-2026-05-25-002

$ ethos audit show --delegation d-2026-05-25-011 --format text
2026-05-25T12:49:23Z  Read   <repo>/internal/hook/generate_agents.go
2026-05-25T12:49:55Z  Edit   <repo>/internal/hook/generate_agents.go
2026-05-25T12:51:06Z  Bash   go test -run TestGenerateAgentFiles ...
2026-05-25T12:53:25Z  Bash   make check
```

A squash merge replaces the branch's commits with one commit. To keep the
trailers through it, use `ethos mission publish`, `ethos provenance message`
and `ethos provenance verify`; see the [merge example](example/07-pr-and-merge.md).

`ethos ui` opens a local web page for browsing the same missions and
delegations. [Traceability Use Cases](traceability-use-cases.md) walks through
ten questions you can answer this way.

## Choose What Gets Committed

The `record` setting in `.punt-labs/ethos.yaml` decides what Ethos writes into
Git-tracked directories.

- `record: blame` (the default) writes the contract, results and delegation
  records to `.punt-labs/ethos/` for you to commit. Prompts and tool-call logs
  stay in `.punt-labs/local/ethos/`, which Git ignores.
- `record: full` also copies prompts, reflections and sealed tool-call logs
  into `.punt-labs/ethos/`, so they are committed with the code.

The pre-commit hook runs `ethos audit seal`, which moves pending log lines
into fixed archive files. Changing the setting does not publish older private
history or remove history that is already committed. Email addresses,
credentials and home-directory paths are removed from files written to
tracked directories. Details: [Storage Layout](storage-layout.md).

## Identities, Roles and Teams

An identity is a person or an agent: a name, a handle, an email, a GitHub
account, a writing style, a personality and talents. A role sets an agent's
model, tools and responsibilities. A team records which identities fill which
roles and who reports to whom.

Ethos writes one `.claude/agents/<handle>.md` file per agent on the team. The
identity's personality, writing style and talents become the agent's prompt;
the role sets its tools. After changing a team, regenerate the files and
restart Claude Code:

```bash
ethos enable --agents-only
```

`ethos setup` works on the current repository; run it from inside the
project. It creates your identity, an agent identity named `claude` for your
Claude Code session, and the starter team (`--bundle <name>` picks another,
`--solo` skips the team). The installer has already copied the starter roles,
talents and teams into `~/.punt-labs/ethos/`.

Setup without the interactive wizard takes a YAML file:

```yaml
name: Mal Reynolds
handle: mal
email: mal@serenity.ship   # optional; defaults to git config user.email
github: mal                # optional
writing_style: concise-quantified
```

```bash
ethos setup --file config.yaml
```

When `email` is omitted, setup uses `git config user.email`. If that is unset
too, setup stops and says how to fix it. Details: [Team Setup](team-setup.md).

### Keep Every Identity in the Repository

Ethos looks up an identity in the repository, then in the active team
bundle, then in `~/.punt-labs/ethos/`. An identity missing from the
repository is then found in your home directory without warning, and the gap
shows up only on a CI runner or a fresh clone. `ethos vendor` copies every identity, role,
team and attribute the team needs into the repository:

```bash
ethos vendor --team foundation --apply --prune
```

Then set `resolution: repo-only` in `.punt-labs/ethos.yaml`. A missing
reference then fails with an error that names it.

## Use Ethos Outside Claude Code

Inside Claude Code, the plugin's hooks open a session for you. In another
harness or a plain terminal, open one yourself:

```bash
eval "$(ethos session start --persona foundation-implementer)"
```

`ethos whoami` then reports the persona, and `ethos session end` closes the
session. Details: [Harness-Neutral Sessions](harness-sessions.md).

OpenCode has its own setup: [OpenCode Setup](opencode-setup.md). Resolving
identity from OpenCode's session ID in MCP calls is a pilot, off by default:
[OpenCode MCP Identity](opencode-mcp-identity.md).

## Git Worktrees

All worktrees of a repository share one Ethos store in the main checkout.
Removing a linked worktree keeps its prompts, reflections and tool-call logs.
Deleting the main checkout, or its `.punt-labs/local/ethos/` directory,
deletes them. Set `ETHOS_REPO_ROOT` to use a different store location.

## Upgrades

Ethos converts older storage layouts the first time a command, hook or MCP
call runs after an upgrade, and prints one line when it changed something.
`ethos doctor` reports the result in its `Storage` row. A running MCP server
keeps the old binary until you reconnect it.
