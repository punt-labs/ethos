# ethos

> Structured workflows for delegating software work to AI agents.

[![License](https://img.shields.io/github/license/punt-labs/ethos)](LICENSE)
[![CI](https://img.shields.io/github/actions/workflow/status/punt-labs/ethos/test.yml?label=CI)](https://github.com/punt-labs/ethos/actions/workflows/test.yml)
[![Go Reference](https://pkg.go.dev/badge/github.com/punt-labs/ethos/v4.svg)](https://pkg.go.dev/github.com/punt-labs/ethos/v4)
[![Working Backwards](https://img.shields.io/badge/Working_Backwards-hypothesis-lightgrey)](./prfaq.pdf)

Ethos is for teams that delegate software product work to AI agents: deciding what to build, designing it, building it, and releasing it. With Ethos you delegate through a structured workflow instead of a prompt. A workflow is a pipeline of steps, and each step is a contract that names the work, the files in scope, the test of done, and the reviewing agent. The work is reliable because Ethos prevents an agent from skipping steps, and observable because Ethos records every tool call and commit against its step and agent.

```mermaid
flowchart TB
    subgraph prompt["A written instruction"]
        direction LR
        ask["Prompt: build the login page,<br/>test it, get it reviewed"] --> agent["One agent does the work<br/>and reports on it"]
    end
    subgraph workflow["An Ethos workflow (build pipeline, shortened)"]
        direction LR
        implement["Implement<br/>contract + reviewer"] --> review["Review<br/>contract + reviewer"] --> demo["Demo<br/>contract + reviewer"] --> land["Merge<br/>contract + reviewer"]
    end
    prompt ~~~ workflow
```

**Platforms:** macOS, Linux (amd64, arm64)

## Quick Start

Install the `ethos` command and, when `claude` and `git` are on your `PATH`, the Claude Code plugin:

```bash
curl -fsSL https://raw.githubusercontent.com/punt-labs/ethos/e2c86db8/install.sh | sh
```

Open a new terminal in your project repository. Create your identity and a starter team of agents:

```bash
ethos setup
```

Turn Ethos on for everyone who clones the repository, then commit the files it writes:

```bash
ethos enable --scope project
```

Preview a pipeline that builds a login feature:

```bash
ethos pipeline start build --var feature=login --var target=internal/login --ticket PL-1 --leader claude --worker foundation-implementer --evaluator foundation-reviewer --dry-run
```

In Claude Code, type `/ethos:pipeline` instead. The [User Guide](docs/user-guide.md) covers running each step, [installing without the plugin](docs/user-guide.md#install-without-the-plugin) and [checking the installation](docs/user-guide.md#check-the-installation).

## Commands

| Command | What it does |
|---------|--------------|
| `ethos setup` | Create your identity and a team |
| `ethos enable` / `ethos disable` | Turn Ethos on or off in this repository |
| `ethos pipeline pick` | Show which pipeline fits which situation |
| `ethos pipeline show <name>` | Show a pipeline's steps |
| `ethos pipeline start <name>` | Create one mission per step; `--dry-run` previews them |
| `ethos mission show <id>` | Show a mission's contract, results and decisions |
| `ethos find missions` | List closed missions |
| `ethos audit show --delegation <id>` | List the tool calls one agent made |

## How It Works

```mermaid
flowchart LR
    identity["Identity<br/>a person or an agent"] -- "fills" --> role["Role<br/>tools, responsibilities"]
    pipeline["Pipeline<br/>the workflow"] -- "one per step" --> mission["Mission<br/>the contract for a step"]
    role -- "works as" --> worker["Worker"]
    role -- "works as" --> evaluator["Reviewing agent"]
    mission -- "names" --> worker
    mission -- "names" --> evaluator
    worker -- "submits" --> result["Result"]
    evaluator -- "reviews" --> result
```

- **Who does the work.** An identity is a person or an agent, with a personality, a writing style and talents. A role sets an agent's tools and responsibilities, and a team assigns identities to roles.
- **The workflow.** A pipeline is a template of steps. Starting one creates a **mission** for each step: the contract that names the worker, the files in scope, the test of done and the reviewing agent (the evaluator).
- **The checks.** The worker submits a result, and the reviewing agent reviews it. Ethos refuses a worker who reviews its own mission, and a mission whose files overlap another open mission.
- **Between steps.** Ethos refuses to close a mission that has no result. Each later mission tells its worker to stop unless the mission before it passed.

## Pipelines

Each pipeline ends in a stated deliverable: a merge, a release, or a ruling by a person. These are six of the twelve built in:

| Pipeline | When to use it | What it ends in |
|----------|----------------|-----------------|
| `conceive` | A new product or feature idea that nobody has decided to pursue | A PR/FAQ ruled on and merged, and issues for what was approved |
| `prototype` | How it should look or behave is undecided, and a person must see it to rule | Approved screenshots attached to issues as the specification |
| `design` | How it should work inside is undecided | An accepted, merged decision record or specification, and issues to build it |
| `build` | What to change is known | A verified merge and a closed issue |
| `diagnose` | A bug whose cause is unknown | The cause recorded, the fix merged, the issue closed |
| `release` | Merged work is ready to publish as a version | A published release and its issues closed |

## The Record

```mermaid
flowchart LR
    call["Tool call"] -- "logged under" --> delegation["Delegation<br/>one agent at work"]
    commit["Commit"] -- "Delegation: trailer" --> delegation
    commit -- "Mission: trailer" --> mission["Mission"]
    delegation -- "belongs to" --> mission
```

When Claude Code starts an agent on a mission, Ethos opens a delegation and logs the agent's tool calls under it. The log stays on the machine that ran the agent. With `--scope project`, a Git hook adds the mission and delegation to each commit message. From a line of code, `git blame` gives the commit, and the commit gives the mission, the agent and its tool calls. [Trace a line of code](docs/user-guide.md#trace-a-line-of-code-to-its-mission) shows the commands.

## Documentation

[User Guide](docs/user-guide.md) | [Pipelines](docs/archetypes-and-pipelines.md) | [Team Setup](docs/team-setup.md) | [Audited Delegation](docs/audited-delegation.md) | [Agent Guide](docs/agent-guide.md) | [OpenCode Setup](docs/opencode-setup.md)

[Traceability Use Cases](docs/traceability-use-cases.md) | [Traceability Data Assets](docs/traceability-data-assets.md) | [Storage Layout](docs/storage-layout.md) | [Design Decisions](DESIGN.md) | [Contributing](CONTRIBUTING.md) | [Changelog](CHANGELOG.md) | [Roadmap](docs/ETHOS-ROADMAP.md)

## License

MIT
