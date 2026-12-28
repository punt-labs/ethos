# ethos

> Named identities, mission contracts and an audit trail for AI coding agents.

[![License](https://img.shields.io/github/license/punt-labs/ethos)](LICENSE)
[![CI](https://img.shields.io/github/actions/workflow/status/punt-labs/ethos/test.yml?label=CI)](https://github.com/punt-labs/ethos/actions/workflows/test.yml)
[![Go Reference](https://pkg.go.dev/badge/github.com/punt-labs/ethos/v4.svg)](https://pkg.go.dev/github.com/punt-labs/ethos/v4)
[![Working Backwards](https://img.shields.io/badge/Working_Backwards-hypothesis-lightgrey)](./prfaq.pdf)

Ethos is for developers who hand work to AI coding agents in a Git
repository. Each agent gets a named identity and role, and each piece of
delegated work runs under a written contract that a second agent reviews. Every
tool call is logged and linked to the commits it produced. Ethos is one Go
binary with a command line, an MCP (Model Context Protocol) server and a
Claude Code plugin, and it runs entirely on your machine.

**Platforms:** macOS, Linux (amd64, arm64)

## Quick Start

Install the binary, and the Claude Code plugin when `claude` and `git` are on
your `PATH` (otherwise the installer warns and skips the plugin):

```bash
curl -fsSL https://raw.githubusercontent.com/punt-labs/ethos/e2c86db8/install.sh | sh
```

The installer adds `~/.local/bin` to `PATH` in your shell profile; open a new
terminal so `ethos` is found. From inside your project repository, create your
identity, an agent identity named `claude`, and a starter team of agents:

```bash
ethos setup
```

Turn Ethos on in the repository for everyone who clones it. This writes files
to commit and Git hooks that add commit trailers; plain `ethos enable` turns
it on for you alone:

```bash
ethos enable --scope project
```

Preview the `build` pipeline (implement, review, demo and merge) using the
starter team's agents. Nothing is created:

```bash
ethos mission pipeline instantiate build --var feature=login --var target=internal/login --ticket PL-1 --leader claude --worker foundation-implementer --evaluator foundation-reviewer --dry-run
```

In Claude Code you need not type this: ask for the work to be run as a
`build` pipeline, and Claude uses the plugin's `pipeline` tool. The
[User Guide](docs/user-guide.md) covers each step.

<details>
<summary>Install without the Claude Code plugin</summary>

For another harness, or where policy blocks plugins:

```bash
curl -fsSL https://raw.githubusercontent.com/punt-labs/ethos/e2c86db8/install.sh | sh -s -- --no-plugin
```

Where arguments cannot pass through the pipe, set `ETHOS_NO_PLUGIN=1` instead:

```bash
curl -fsSL https://raw.githubusercontent.com/punt-labs/ethos/e2c86db8/install.sh | ETHOS_NO_PLUGIN=1 sh
```

To add the plugin later, run the installer again with neither the flag nor
the variable.

</details>

<details>
<summary>Check the installation</summary>

```bash
ethos version
```

```bash
ethos doctor
```

`ethos doctor` prints one row per check and names the fix for any that fail.

</details>

## Features

- **Pipelines** --- twelve built-in templates, from `conceive` (a new idea,
  to a ruled PR/FAQ and issues) to `release` (publish a version)
- **Mission contracts** --- worker, evaluator, write set, success criteria and
  round limit in one YAML file, with the evaluator pinned when the mission is created
- **Agent identities** --- personality, writing style and talents written into
  each generated agent definition
- **Audit trail** --- every tool call logged with its mission and delegation
- **Commit trailers** --- `Mission:` and `Delegation:` on each commit, kept
  through squash merges with `ethos provenance`
- **Local dashboard** --- `ethos ui` browses missions and delegations in a browser
- **Preconditions** --- block a tool call until a required earlier step has
  happened, such as reading DESIGN.md before an edit
- **Three ways in** --- command line, MCP server, and plain files other tools
  read; biff, vox, beadle and quarry use Ethos identities when it is installed

## What It Looks Like

A preview of the `build` pipeline. Nothing is created:

```text
$ ethos mission pipeline instantiate build --var feature=login --var target=internal/login --ticket PL-1 --leader claude --worker foundation-implementer --evaluator foundation-reviewer --dry-run
Dry run pipeline build-2026-12-28-f02715 (mission IDs are placeholders, not allocated):
STAGE      MISSION_ID         TYPE       DEPENDS_ON
open       m-placeholder-001  git        (none)
implement  m-placeholder-002  implement  m-placeholder-001
review     m-placeholder-003  review     m-placeholder-002
fix        m-placeholder-004  implement  m-placeholder-003
demo       m-placeholder-005  demo       m-placeholder-004
pr         m-placeholder-006  git        m-placeholder-005
land       m-placeholder-007  git        m-placeholder-006
```

`ethos mission pipeline list` prints every template with when to use it;
[Pipelines](docs/archetypes-and-pipelines.md) describes each one.

A finished mission from this repository (excerpt):

```text
$ ethos mission show m-2026-12-25-009
Mission:    m-2026-12-25-009
Status:     closed
Leader:     claude
Worker:     mdm
Evaluator:  rop (pinned 2026-12-25 01:11 PST)
Budget:     2 round(s), reflection_after_each=true
Round:      2 of 2

Write set:
  - internal/seed/seed_test.go
  ...

Reflections:
  round 1: decision=present detail=present pending=false
    recommendation: continue by claude
    reason: Round 2 fixes the state-change notice and the tool-name test, which the three local reviews showed are narrower than their claims

Results:
  - round 1 (pass) by mdm — confidence=0.80
  - round 2 (pass) by mdm — confidence=0.85
```

## Commands

In Claude Code, the plugin's MCP tools do the same work: `pipeline` (list,
show, instantiate) and `mission` (dispatch, show, list, result, reflect,
advance, close). Every command accepts `--json`. Full reference:
[Agent Guide](docs/agent-guide.md).

To start work from a template without naming a tool, type `/ethos:pipeline`.
`pick` recommends a template for what you describe, and `start <name>` creates
its missions after showing you the plan.

| Command | What it does |
|---------|--------------|
| `ethos setup` | Create your identity and a team (interactive) |
| `ethos enable` / `disable` | Turn Ethos on or off in this repository |
| `ethos whoami` | Show the identity Ethos resolves for you, from the session, Git config or OS user |
| `ethos doctor` | Check the installation |
| `ethos mission pipeline list` / `show` | List pipeline templates, or show one's stages |
| `ethos mission pipeline instantiate <name>` | Create one mission per stage (`--dry-run` to preview) |
| `ethos mission dispatch` | Create a single mission from flags |
| `ethos mission claim <id>` | Run the next agent spawn under this mission |
| `ethos mission show <id>` | Show a contract, its results and reflections |
| `ethos mission close <id>` | Close a mission once its current round has a result |
| `ethos find missions` | Search closed missions by date, worker and status |
| `ethos audit show --delegation <id>` | Show every tool call made under a delegation |
| `ethos ui` | Open the local dashboard |

## Setup

`ethos enable` turns Ethos on for you alone; `--scope project` shares it with
everyone who clones the repository and adds the Git hooks that write commit
trailers. In a harness other than Claude Code, start a session with
`eval "$(ethos session start --persona <handle>)"`. The
[User Guide](docs/user-guide.md) covers these, what gets committed, keeping
identities in the repository, and worktrees.

Ethos keeps private usage records in `~/.punt-labs/ethos/telemetry.db` and
sends nothing over the network. Set `ETHOS_TELEMETRY=off` or
`PUNT_TELEMETRY=off` to stop them.

## How It Fits Together

```mermaid
flowchart LR
    subgraph people["1. Who does the work"]
        direction TB
        identity["Identity<br/>name, personality,<br/>writing style, talents"]
        role["Role<br/>model, tools,<br/>responsibilities"]
        team["Team<br/>who fills which role"]
        agents["Agent definitions<br/>.claude/agents/"]
        identity --> team
        role --> team
        team -- "generates" --> agents
    end

    subgraph work["2. How work is planned and run"]
        direction TB
        leader["Leader<br/>your Claude Code session"]
        pipeline["Pipeline<br/>template of stages"]
        mission["Mission contract<br/>write set, success criteria,<br/>review rounds"]
        worker["Worker agent"]
        result["Result<br/>one per round"]
        evaluator["Evaluator agent"]
        leader -- "instantiates" --> pipeline
        pipeline -- "one mission per stage" --> mission
        mission -- "names" --> worker
        mission -- "names" --> evaluator
        leader -- "spawns" --> worker
        worker -- "submits" --> result
        evaluator -- "reviews" --> result
        leader -- "continues or closes" --> mission
    end

    subgraph record["3. What is recorded"]
        direction TB
        delegation["Delegation<br/>one agent spawn"]
        audit["Audit trail<br/>every tool call"]
        commits["Commits with<br/>Mission: and Delegation:<br/>trailers"]
        delegation --> audit
        delegation --> commits
    end

    people -- "agents serve as<br/>worker and evaluator" --> work
    work -- "each spawn is<br/>recorded" --> record
```

- An **identity** is a person or an agent. A **role** sets an agent's model,
  tools and responsibilities, and a **team** puts identities in roles. Ethos
  turns the team into Claude Code agent definitions.
- The **leader** is your Claude Code session, which acts as the identity
  `claude`. It starts missions, spawns the worker, and decides after each
  round whether to continue or close.
- A **pipeline** is a template of stages, such as implement, review and demo.
  Instantiating it creates one **mission** per stage.
- A mission's **contract** names a **worker** and an **evaluator**, the files
  the worker may change, the success criteria and the number of review rounds.
  The worker submits a **result** each round, and the evaluator reviews it.
- A pipeline's `review` stage is a mission of its own, with its own worker.
  It is separate from the evaluator that every mission has.
- Each agent spawn under a mission is a **delegation**. Its tool calls go to
  the **audit trail**. With `ethos enable --scope project`, its commits also
  carry trailers naming the mission.

## How This Is Different

| Tool | What it does | Where Ethos differs |
|------|--------------|---------------------|
| [SoulSpec](https://soulmd.dev) | Structured agent personas | Ethos adds mission contracts, an audit trail and teams to personas |
| [Mastra](https://mastra.ai) | Typed Zod schemas and pre-delegation hooks | Ethos adds persistent identities, per-file write sets and a pinned evaluator |
| [CrewAI](https://www.crewai.com) | Role-based agent orchestration | Ethos uses YAML contracts reviewed by a second agent, and links commits to missions |
| [Claude Managed Agents](https://platform.claude.com/docs/en/managed-agents/overview) | Hosted harness for long-running and asynchronous agent work | Ethos runs locally with any harness and keeps contracts and audit logs in the repository |

Ethos imports SoulSpec personas (`ethos import --from soulspec`) and exports
to SoulSpec (`ethos export --to soulspec`). Export drops the contract and
audit data, which SoulSpec has no field for.

## Documentation

[User Guide](docs/user-guide.md) |
[Pipelines](docs/archetypes-and-pipelines.md) |
[Team Setup](docs/team-setup.md) |
[Audited Delegation](docs/audited-delegation.md) |
[Agent Guide](docs/agent-guide.md) |
[Traceability Use Cases](docs/traceability-use-cases.md) |
[Traceability Data Assets](docs/traceability-data-assets.md) |
[Storage Layout](docs/storage-layout.md) |
[OpenCode Setup](docs/opencode-setup.md) |
[Design Decisions](DESIGN.md) |
[Contributing](CONTRIBUTING.md) |
[Changelog](CHANGELOG.md) |
[Roadmap](docs/ETHOS-ROADMAP.md)

## License

MIT
