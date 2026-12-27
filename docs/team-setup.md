# Team Setup Guide

How to create and structure an ethos team from scratch. This guide is
for any organization using ethos, not specific to Punt Labs.

**Prerequisite:** Install ethos first -- see [Quick Start](../README.md#quick-start).

## Overview

Ethos resolves identities, roles, and teams through three layers.
First match wins:

1. **Repo-local** — `.punt-labs/ethos/` in the repo
2. **Active bundle** — `.punt-labs/ethos-bundles/<name>/` (repo-local)
   or `~/.punt-labs/ethos/bundles/<name>/` (global)
3. **Global** — `~/.punt-labs/ethos/`

Each layer holds the same subdirectories: `identities/`,
`personalities/`, `writing-styles/`, `talents/`, `roles/`, `teams/`.

Attribute content (personalities, writing styles, talents) resolves
through the full repo → bundle → global chain, regardless of which
layer the identity record itself came from (DES-051). A repo-local
attribute file shadows the bundle's, which shadows global. To override
a bundle identity's personality, drop a personality file of the same
slug into the repo-local layer — no need to re-declare the identity.

Three ways to provide team data:

1. **Shared team submodule** (layer 1) — mount your org's team repo at
   `.punt-labs/ethos/` via `git submodule add`. All repos in the org
   share the same identities, roles, and teams. Changes go through the
   team repo; each consuming project updates its submodule ref.
2. **Repo-local files** (layer 1) — check project-specific identities
   directly into `.punt-labs/ethos/`. Use when the team is unique to the
   project (e.g., game-specific personas that don't belong in the org
   registry).
3. **Bundle** (layer 2) — a self-contained team directory activated per
   repo via `ethos team activate <name>`. Ethos ships the `foundation`
   starter bundle for new orgs and users who don't have a shared team
   repo yet. Add custom bundles with
   `ethos team add-bundle <git-url>`.

These compose. A repo can use a bundle as the base layer and override
specific identities with repo-local files. Or use a shared submodule
with global fallbacks for personal identities. The three-layer
resolution makes them all work the same way.

## Directory Structure

```text
.punt-labs/ethos/
  identities/
    alice.yaml
    bob.yaml
    code-reviewer.yaml      # agent identity
  personalities/
    principal-engineer.md
    friendly-direct.md
  writing-styles/
    concise-quantified.md
    direct-with-quips.md
  talents/
    engineering.md
    security.md
    product-management.md
  roles/
    tech-lead.yaml
    backend-engineer.yaml
    security-reviewer.yaml
  teams/
    engineering.yaml
  agents/
    code-reviewer.md         # optional: static agent definitions
```

All files are git-tracked. The directory can live directly in each repo
or be shared as a submodule (see [Sharing Across Repos](#sharing-across-repos)).

## Step 1: Create Identities

Each identity is a YAML file in `identities/`. One file per person or
agent.

**Human identity:**

```yaml
# identities/alice.yaml
name: Alice Chen
handle: alice
kind: human
email: alice@example.com
github: alicechen
personality: principal-engineer
writing_style: concise-quantified
talents:
  - engineering
  - security
```

**Agent identity:**

```yaml
# identities/code-reviewer.yaml
name: Code Reviewer
handle: code-reviewer
kind: agent
personality: principal-engineer
writing_style: concise-quantified
talents:
  - engineering
  - security
```

The handle must start and end with a lowercase letter or digit, and may
contain lowercase letters, digits, and hyphens in the middle
(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`).
Agent handles must exactly match the `subagent_type` string in Claude
Code for auto-matching to work (case-sensitive).

Fields reference attributes by slug — the filename without extension.
`personality: principal-engineer` resolves to
`personalities/principal-engineer.md`.

## Step 2: Create Attributes

Attributes are plain markdown files. No required frontmatter.

**Personality** — how the agent thinks and decides:

```markdown
# Principal Engineer

Direct, accountable, evidence-driven. Root causes are provable —
present facts, data, and tests, not "likely" theories.

## Decision-making

- Replace adjectives with data: "much faster" → "3x faster"
- Every statement must pass the "so what" test
- Say "I don't know" when uncertain
```

**Writing style** — how the agent communicates:

```markdown
# Concise and Quantified

Short sentences, under 30 words. Lead with the answer, not the
reasoning. No performative validation, no weasel words.
```

**Talent** — what the agent knows or can do:

```markdown
# Security

Code review for OWASP top 10, dependency auditing, threat modeling.
Emphasis on input validation at system boundaries.
```

Multiple identities can share the same attribute files.

## Step 3: Create Roles

Roles define responsibilities and tool permissions. Used by teams
and agent file generation.

```yaml
# roles/backend-engineer.yaml
name: backend-engineer
model: sonnet
responsibilities:
  - Implement backend services and APIs
  - Write tests with full coverage
tools:
  - Read
  - Write
  - Edit
  - Bash
  - Grep
  - Glob
```

The `tools` field determines which Claude Code tools the agent can
use when ethos generates agent definition files (DES-026).

To create a role with all fields including `tools`, write the YAML file
and use `ethos role create -f roles/backend-engineer.yaml`. The
interactive `ethos role create` prompts for `responsibilities` and
`permissions` only.

## Step 4: Create Teams

Teams bind identities to roles for specific repositories.

```yaml
# teams/engineering.yaml
name: engineering
repositories:
  - myorg/backend
  - myorg/frontend
members:
  - identity: alice
    role: tech-lead
  - identity: bob
    role: backend-engineer
  - identity: code-reviewer
    role: security-reviewer
collaborations:
  - from: backend-engineer
    to: tech-lead
    type: reports_to
  - from: security-reviewer
    to: tech-lead
    type: reports_to
```

Referential integrity is enforced: every member must reference a valid
identity handle and role name. Every team must have at least one member.
Collaboration roles must be filled by team members.

The example above is a flat custom shape (a `tech-lead` hub). The
seeded bundles and `ethos setup` default to a leadership shape instead:
**human = CEO (apex), `claude` = COO, and every specialist reports to
the COO** (DES-064). To model that in your own team, add `ceo` and
`coo` members, point each specialist's `reports_to` at `coo`, and add a
`coo → ceo` edge. `ethos setup` (and a human-driven `ethos team
activate`) bind those two seats to the real human and `claude`
automatically.

## Step 5: Configure the Repo

Create `.punt-labs/ethos.yaml` at the repo root:

```yaml
agent: code-reviewer     # handle of the primary agent identity
team: engineering        # team name for hook context
active_bundle: foundation # optional: which bundle to activate (layer 2)
tracker: "Linear team PL, label repo:ethos" # optional: where work is tracked
```

| Field | Default | Description |
|-------|---------|-------------|
| `agent` | *(none)* | Handle of the primary agent identity. When set, ethos injects this persona at session start. When omitted, no agent persona is injected. |
| `team` | *(none)* | Team name. When set, ethos injects members, roles, and collaboration graph into session context. |
| `active_bundle` | *(none)* | Bundle name for layer 2 resolution. Omit if using a shared submodule or repo-local files only. |
| `tracker` | *(none)* | One line of free text naming the issue tracker, for agents to read. Ethos never interprets it; a value that is not a single line of text is refused. |

The `agent` and `team` values name a handle and team defined in the
identity/team stores. Ethos looks up those definitions through the
three-layer search described in [Overview](#overview). The
`active_bundle` field controls which bundle is checked at layer 2.

## Sharing Across Repos

For teams that work across multiple repositories, two options exist.

### Option A: Bundle (recommended)

Package the team as a bundle — a directory with a `bundle.yaml`
manifest and the standard subdirectories (`identities/`, `teams/`,
etc.). Publish it as a git repo and add it to consumers:

```bash
ethos team add-bundle git@github.com:myorg/team.git --name myorg --apply
ethos team activate myorg
```

`add-bundle` submodules the bundle under
`.punt-labs/ethos-bundles/<name>/` by default; `--global` clones it
to `~/.punt-labs/ethos/bundles/<name>/` instead. Activation is
per-repo via `active_bundle` in `.punt-labs/ethos.yaml`.

### Option B: Shared submodule at `.punt-labs/ethos/`

Extract the
`.punt-labs/ethos/` directory into its own git repo and add it as a
submodule in each project:

```bash
# Create the team repo
mkdir my-team
cd my-team
git init
# ... add identities, personalities, writing-styles, talents, roles, teams
git add .
git commit -m "Initial team setup"
git remote add origin git@github.com:myorg/team.git
git push -u origin main

# Add to each project
cd /path/to/project
git submodule add git@github.com:myorg/team.git .punt-labs/ethos
git add .punt-labs/ethos .gitmodules
git commit -m "chore: add team submodule"
```

When cloning a repo with the submodule:

```bash
git clone --recurse-submodules git@github.com:myorg/project.git
```

If already cloned without submodules:

```bash
git submodule init
git submodule update
```

To pull latest team data:

```bash
git -C .punt-labs/ethos fetch origin
git -C .punt-labs/ethos checkout origin/main
git add .punt-labs/ethos
git commit -m "chore: update team submodule"
```

The `.punt-labs/ethos.yaml` config file lives in each project (not in
the submodule) because `agent` and `team` bindings are repo-specific.

There is no command to move a legacy submodule to the bundles layout.
The legacy pattern above keeps working unchanged -- the resolver
falls back to two-layer behavior (repo + global) whenever
`active_bundle` is unset (DES-051). No action is required.

## What Happens Automatically

Once configured, ethos hooks handle the rest:

1. **SessionStart** — resolves the human (from git config) and agent
   (from ethos.yaml), creates a session roster, injects the full
   persona block (personality, writing style, talents, team context)
   into the session, and generates `.claude/agents/<handle>.md` files
   from identity data.

2. **PreCompact** — re-injects the persona block before context
   compression so behavioral instructions survive long sessions.

3. **SubagentStart** — auto-matches subagent types to identity handles,
   injects the matched persona and any extension session contexts for
   that identity.

## Extension Session Context

Any tool can provide session-scoped instructions by setting a
`session_context` key in its extension YAML. Ethos emits all
session contexts at session start and before compaction.

```bash
ethos ext set my-agent my-tool session_context "Your session context instructions here"
```

This is how tools like quarry (memory), beadle (email), and biff
(messaging) inject their own behavioral context without requiring
ethos-side code changes. See DES-022 in
[DESIGN.md](../DESIGN.md#des-022-extension-provided-session-context-settled).

## Verification

After setup, verify everything works:

```bash
ethos doctor                       # Check installation health
ethos whoami                       # Should resolve your identity
ethos identity list                # Should show all team identities
ethos team show engineering        # Should show members and roles
ethos role show backend-engineer   # Should show responsibilities and permissions
```

Start a Claude Code session — the persona block should appear in the
session context, and `.claude/agents/` files should be generated.
