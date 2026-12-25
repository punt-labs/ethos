# ethos

> Named identities, mission contracts and an audit trail for AI coding agents.

[![License](https://img.shields.io/github/license/punt-labs/ethos)](LICENSE)
[![CI](https://img.shields.io/github/actions/workflow/status/punt-labs/ethos/test.yml?label=CI)](https://github.com/punt-labs/ethos/actions/workflows/test.yml)
[![Go Reference](https://pkg.go.dev/badge/github.com/punt-labs/ethos/v4.svg)](https://pkg.go.dev/github.com/punt-labs/ethos/v4)
[![Working Backwards](https://img.shields.io/badge/Working_Backwards-hypothesis-lightgrey)](./prfaq.pdf)

Ethos is for developers who hand work to AI coding agents in a Git
repository. Each agent gets a named identity and role, each piece of
delegated work runs under a written contract that a second agent reviews, and
every tool call is logged and linked to the commits it produced. It is one Go
binary with a command line, an MCP server and a Claude Code plugin, and it
runs entirely on your machine.

**Platforms:** macOS, Linux (amd64, arm64)

## Quick Start

Install the binary and the Claude Code plugin:

```bash
curl -fsSL https://raw.githubusercontent.com/punt-labs/ethos/e2c86db8/install.sh | sh
```

The installer adds `~/.local/bin` to `PATH` in your shell profile; open a new
terminal so `ethos` is found. Create your identity and a team of agents:

```bash
ethos setup
```

Turn Ethos on in a repository, from inside it:

```bash
ethos enable --scope project
```

Then, in Claude Code, ask for the work to be run as a pipeline. Full
walkthrough: [Onboarding](docs/onboarding.md).

<details>
<summary>Install without the Claude Code plugin</summary>

For another harness, or where policy blocks plugins:

```bash
curl -fsSL https://raw.githubusercontent.com/punt-labs/ethos/e2c86db8/install.sh | sh -s -- --no-plugin
```

Run the installer again without `--no-plugin` to add the plugin later.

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

## How It Fits Together

```mermaid
flowchart LR
    subgraph people["1. Who does the work"]
        direction TB
        identity["Identity<br/>name, personality,<br/>writing style, talents"]
        role["Role<br/>tools allowed"]
        team["Team<br/>who fills which role"]
        agents["Agent definitions<br/>.claude/agents/"]
        identity --> team
        role --> team
        team -- "generates" --> agents
    end

    subgraph work["2. How work is planned and run"]
        direction TB
        pipeline["Pipeline<br/>template of stages"]
        mission["Mission contract<br/>write set, success criteria,<br/>review rounds"]
        worker["Worker agent"]
        evaluator["Evaluator agent"]
        pipeline -- "one per stage" --> mission
        mission -- "names" --> worker
        mission -- "names" --> evaluator
        evaluator -- "reviews each round" --> worker
    end

    subgraph record["3. What is recorded"]
        direction TB
        audit["Audit trail<br/>every tool call"]
        commits["Commits with<br/>Mission: and Delegation:<br/>trailers"]
    end

    people -- "agents fill<br/>the roles" --> work
    work -- "each spawn is<br/>a delegation" --> record
```

- An **identity** is a person or an agent. A **role** lists the tools an agent
  may use, and a **team** puts identities in roles. Ethos turns the team into
  Claude Code agent definitions.
- A **pipeline** is a template of stages, such as implement and review.
  Instantiating it creates one **mission** per stage.
- A mission's **contract** names a **worker** and an **evaluator**, the files
  the worker may change, the success criteria and the number of review rounds.
- Each agent spawn under a mission is a **delegation**. Its tool calls go to
  the **audit trail**, and its commits carry trailers naming the mission.

## Features

- **Pipelines** --- built-in templates from `quick` (implement, review) to
  `full` (prfaq, spec, design, implement, test, coverage, review, document, retro)
- **Mission contracts** --- worker, evaluator, write set, success criteria and
  round limit in one YAML file, with the evaluator pinned when the mission starts
- **Agent identities** --- personality, writing style and talents written into
  each generated agent definition
- **Audit trail** --- every tool call logged with its mission and delegation
- **Commit trailers** --- `Mission:` and `Delegation:` on each commit, kept
  through squash merges with `ethos provenance`
- **Local dashboard** --- `ethos ui` browses missions and delegations in a browser
- **Three ways in** --- command line, MCP server, and plain files other tools
  read; biff, vox, beadle and quarry use Ethos identities when it is installed

## What It Looks Like

The pipeline templates:

```text
$ ethos mission pipeline list
NAME      STAGES  DESCRIPTION
coe       5       Cause of Error investigation — recurring bugs, data corruption, incidents
coverage  3       Targeted test coverage improvement — measure, write tests, verify
docs      2       Documentation-only change — design and review
formal    7       Complex stateful system — formal specification before implementation
full      9       Complete lifecycle with product validation, formal spec, and retrospective
product   6       New feature with product validation — Working Backwards before engineering
quick     2       Implement and review — fast path for well-understood changes
standard  5       Design, implement, test, review, and document — default feature lifecycle
```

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
  - internal/seed/sidecar/pipelines/coe.yaml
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

| Command | What it does |
|---------|--------------|
| `ethos setup` | Create your identity and a team (interactive) |
| `ethos enable` / `disable` | Turn Ethos on or off in this repository |
| `ethos whoami` | Show who Ethos thinks you are |
| `ethos doctor` | Check the installation |
| `ethos mission pipeline list` / `show` | List pipeline templates, or show one's stages |
| `ethos mission pipeline instantiate <name>` | Create one mission per stage (`--dry-run` to preview) |
| `ethos mission dispatch` | Create a single mission from flags |
| `ethos mission claim <id>` | Run the next agent spawn under this mission |
| `ethos mission show <id>` | Show a contract, its results and reflections |
| `ethos mission close <id>` | Close a mission whose result passed |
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

[Onboarding](docs/onboarding.md) |
[User Guide](docs/user-guide.md) |
[Pipelines](docs/archetypes-and-pipelines.md) |
[Team Setup](docs/team-setup.md) |
[Agent Guide](docs/agent-guide.md) |
[Traceability Use Cases](docs/traceability-use-cases.md) |
[Storage Layout](docs/storage-layout.md) |
[OpenCode Setup](docs/opencode-setup.md) |
[Design Decisions](DESIGN.md) |
[Contributing](CONTRIBUTING.md) |
[Changelog](CHANGELOG.md)

## License

MIT
