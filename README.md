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
        implement["Implement<br/>contract + evaluator"] --> review["Review<br/>contract + evaluator"] --> demo["Demo<br/>contract + evaluator"] --> land["Merge<br/>contract + evaluator"]
    end
    prompt ~~~ workflow
```

Each step has a worker, the agent that does the work, and an evaluator, the reviewing agent that its contract names.

Ethos is a command-line program, a Claude Code plugin and an MCP (Model Context Protocol) server. It runs on your machine.

**Platforms:** macOS, Linux (amd64, arm64)

## Quick Start

Install the `ethos` command and, when `claude` and `git` are on your `PATH`, the Claude Code plugin:

```bash
curl -fsSL https://raw.githubusercontent.com/punt-labs/ethos/86370165/install.sh | sh
```

Open a new terminal in your project repository. Create your identity and a starter team of agents; `ethos setup` asks for your name, handle and email:

```bash
ethos setup
```

Turn Ethos on for everyone who clones the repository, then commit the files it writes:

```bash
ethos enable --scope project
```

Preview a pipeline that builds a login feature:

```bash
ethos pipeline start build \
  --var feature=login --var target=internal/login --ticket PL-1 \
  --leader claude \
  --dry-run
```

The command prints the seven steps and creates no missions. Each step names a role for its worker and its evaluator, and the starter team fills them. So another agent reviews the implementer's code. The `foundation-` names are agents from that team, `claude` is your Claude Code session, and `PL-1` stands for your issue number. To give a step to another agent, add `--stage-worker step=name` or `--stage-evaluator step=name`.

To run the pipeline, restart Claude Code twice so that it loads the plugin, then type `/ethos:pipeline start build`. Claude Code asks for the feature and its files, shows you the plan with each step's agents, and starts the run once you confirm. When your team fills the roles, it does not ask for agents. It then offers to start the first step's agent. Each later step gets its mission, and then its agent, after the step before it has passed.

The [User Guide](docs/user-guide.md) covers running each step, [installing without the plugin](docs/user-guide.md#install-without-the-plugin) and [checking the installation](docs/user-guide.md#check-the-installation).

## Commands

| Command | What it does |
|---------|--------------|
| `ethos setup` | Create your identity and a team |
| `ethos enable` / `ethos disable` | Turn Ethos on or off in this repository |
| `ethos pipeline pick` | Show which pipeline fits which situation |
| `ethos pipeline show <name>` | Show a pipeline's steps |
| `ethos pipeline start <name>` | Start a run and create the first step's contract, called a mission; `--dry-run` previews every step; `--parent <run>` makes it part of a run |
| `ethos pipeline next <run>` | Create the next step's mission once the step before it has passed |
| `ethos pipeline status <run>` | Show what a [run](docs/run-record.md), one pipeline start, has reached |
| `ethos pipeline list --runs` | List the runs and their states |
| `ethos mission show <id>` | Show a mission's contract, results and decisions |
| `ethos find missions` | List closed missions |
| `ethos audit show --delegation <id>` | List the tool calls one agent made on a mission |

## How It Works

```mermaid
flowchart LR
    pipeline["Pipeline<br/>the workflow"] -- "one per step" --> mission["Mission<br/>the contract for a step"]
    mission -- "names" --> worker["Worker"]
    worker -- "submits" --> result["Result"]
    result -- "reviewed by" --> evaluator["Evaluator"]
```

- **Who does the work.** An identity is a person or an agent, with a personality, a writing style and talents. A role sets an agent's tools and responsibilities, and a team assigns identities to roles.
- **The workflow.** A pipeline is a template of steps. Starting one creates a **mission** for each step: the contract that names the worker, the files in scope, the test of done and the evaluator.
- **The checks.** The worker submits a result, and your Claude Code session starts the evaluator to review it. Ethos requires the result before it closes the mission; it does not check that the evaluator's review took place. Ethos refuses a mission whose worker is also its evaluator. It also refuses a mission whose files overlap an open mission outside its pipeline run.
- **The review step.** In pipelines such as `build` and `diagnose`, review is a step with its own mission, so it has a contract and a result like any other step. Its worker reviews the work, and its evaluator reviews that review.
- **Between steps.** Ethos refuses to close a mission that has no result. It also refuses a result or a close on a mission while a mission it depends on has not passed. A step that failed is replaced by a new mission, and the steps after it wait for that one.

## Pipelines

Each pipeline states what it ends in, such as a verified merge or a published release. Ethos has thirteen; these are four, and the [User Guide](docs/user-guide.md#start-work-from-a-pipeline) lists them all:

| Pipeline | When to use it | What it ends in |
|----------|----------------|-----------------|
| `conceive` | A new product or feature idea that nobody has decided to pursue | A PR/FAQ (a press release and questions, written before building) ruled on and merged, and issues for what was approved |
| `design` | How it should work inside is undecided | An accepted, merged decision record or specification, and issues to build it |
| `build` | What to change is known | A verified merge and a closed issue |
| `diagnose` | A bug whose cause is unknown | The cause recorded, the fix merged, the issue closed |

## The Record

```mermaid
flowchart LR
    call["Tool call"] -- "logged under" --> delegation["Delegation<br/>one agent at work"]
    commit["Commit"] -- "Delegation: trailer" --> delegation
    commit -- "Mission: trailer" --> mission["Mission"]
    delegation -- "belongs to" --> mission
```

When Claude Code starts an agent on a mission, Ethos opens a delegation and logs the agent's tool calls under it. By default the log stays on the machine that ran the agent.

With `--scope project`, a Git hook adds two lines, called trailers, to each commit made on a mission. They name the mission and the delegation. From a line of code, `git blame` gives the commit, and the commit gives the mission, the agent and its tool calls. A squash merge drops the trailers unless you publish the records. [Trace a line of code](docs/user-guide.md#trace-a-line-of-code-to-its-mission) shows the commands for both.

## Documentation

[User Guide](docs/user-guide.md) | [Pipelines](docs/archetypes-and-pipelines.md) | [Team Setup](docs/team-setup.md) | [Audited Delegation](docs/audited-delegation.md) | [Agent Guide](docs/agent-guide.md) | [OpenCode Setup](docs/opencode-setup.md)

[Traceability Use Cases](docs/traceability-use-cases.md) | [Traceability Data Assets](docs/traceability-data-assets.md) | [Storage Layout](docs/storage-layout.md) | [Design Decisions](DESIGN.md) | [Contributing](CONTRIBUTING.md) | [Changelog](CHANGELOG.md) | [Roadmap](docs/ETHOS-ROADMAP.md)

## License

MIT
