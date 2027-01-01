# MCP Integration

Connect to ethos's MCP server for structured identity operations
during a Claude Code session. Full integration for tools that
already speak MCP.

## When to Use

Your tool runs as an MCP server or Claude Code plugin and wants
to query identity, sessions, teams, roles, or missions
programmatically during a session.

## MCP Server

Ethos registers as an MCP server when running as a Claude Code
plugin. The server name is `ethos` (plugin key `self`). Tool names
follow the pattern `mcp__plugin_ethos_self__<tool>`.

## Available Tools

| Tool | Methods | What it does |
|------|---------|-------------|
| `identity` | whoami, list, get, create | Query and manage identities |
| `session` | roster, iam, join, leave | Session participant management |
| `talent` | create, list, show, delete, add, remove | Domain expertise files |
| `personality` | create, list, show, delete, set | Personality files |
| `writing_style` | create, list, show, delete, set | Communication style files |
| `ext` | get, set, del, list | Tool-scoped extensions |
| `team` | list, show, create, delete, add_member, remove_member, add_collab, for_repo | Team management |
| `role` | list, show, create, delete | Role management |
| `mission` | create, dispatch, show, list, close, abandon, result, results, reflect, reflections, advance, log, correct | Mission lifecycle; `dispatch` builds a contract from `worker`, `evaluator`, `write_set`, `criteria` (optional `extract_into`, `context`, `ticket`, `type`, `budget`, `budget_minutes`, `pipeline`, `depends_on`) |
| `pipeline` | list, show, start, next, status | Multi-stage work: one linked mission per stage; `start` creates the first and `next` each later one when its stage is ready; `start` takes `name`, `leader`, `worker`, `evaluator`, `vars`, `id`, `dry_run`, and optionally `stage_workers`, `stage_evaluators`, `context`, `ticket`, `budget_minutes`, `parent`; `next` takes the run ID as `id` and optionally `stage`, `write_set`, `criteria`, `context`, `worker`, `evaluator`, `budget_minutes`, `dry_run`; `status` takes the run ID as `id` |
| `adr` | create, list, show | Architecture Decision Records |
| `doctor` | *(standalone)* | Installation health |

## Example: Read Identity from MCP

```text
Call mcp__plugin_ethos_self__identity with:
  method: "get"
  handle: "claude"
```

Returns JSON with all core fields, resolved attribute content
(`writing_style_content`, `personality_content`, `talent_contents`),
and the `ext` map.

## Example: Check Active Session

```text
Call mcp__plugin_ethos_self__session with:
  method: "roster"
```

Returns the session roster with all participants, their personas,
and the parent-child tree.

## Example: Query Team for This Repo

```text
Call mcp__plugin_ethos_self__team with:
  method: "for_repo"
  repo: "punt-labs/ethos"
```

Returns the team name, members, roles, and collaboration graph.

## Example: Create a Mission

```text
Call mcp__plugin_ethos_self__mission with:
  method: "create"
  contract: |
    leader: claude
    worker: bwk
    write_set:
      - internal/hook/subagent_start.go
    success_criteria:
      - make check passes
    evaluator:
      handle: djb
    budget:
      rounds: 2
      reflection_after_each: true
```

## Example: Dispatch a Mission and Start a Pipeline

```text
Call mcp__plugin_ethos_self__mission with:
  method: "dispatch"
  worker: "bwk"
  evaluator: "djb"
  write_set: ["internal/widget/"]
  criteria: ["make check passes"]

Call mcp__plugin_ethos_self__pipeline with:
  method: "start"
  name: "build"
  leader: "claude"
  vars: {"feature": "widget", "target": "internal/widget"}
  stage_evaluators: {"review": "djb"}
  ticket: "PL-123"
  budget_minutes: 60
  dry_run: true
```

The result's `missions` has one entry per stage with `stage`, `id`, `type`,
`depends_on`, `worker`, `evaluator`, `write_set`, `success_criteria`,
`context`, `ticket` and `budget_minutes`; an unset value is empty or `0`. A
dry run and a real start return the same fields, with the values as the
contract stores them, redacted.

`write_set` and `extract_into` elements are split on commas and whitespace; a
split is named in the result's `warnings`. `dry_run` must be a boolean.

`pipeline start` checks every stage before it creates any mission:
the id, the vars, a worker and an evaluator, contract validation, evaluator
resolution, write_set overlap with the missions already open, the redaction
of each record, and an ID for every stage from the day's counter. A failure
creates nothing and names every stage that fails; `dry_run` runs the same
checks. An `id` that a stored mission already carries is refused.
`stage_workers` and `stage_evaluators` map a stage name to a handle and win
over the stage's own handle, `worker`, `evaluator` and its role. A stage's role
(`worker_role`, `evaluator_role`) is filled by the team named by `team:` in
`.punt-labs/ethos.yaml`, else the team with the active bundle's name. `worker`
and `evaluator` win over it, and a blank one is refused. A worker and evaluator
who share a role are refused. A role with no member is refused. A name that is not a stage is
refused, and a stage's worker and evaluator must differ. `context` is added
after each stage's own context; `ticket` and `budget_minutes` are set on every
stage. After the checks pass, only a mission another process stores in the
meantime, or an I/O failure, can leave earlier stages stored.

`start` writes a [run record](../run-record.md), and `parent` names the run
this one is part of. `status` returns the state of the run and of each stage.

`mission dispatch` also takes `budget_minutes` (recorded as `budget.minutes`,
not enforced), `pipeline` (a run's pipeline ID: no write_set conflict with
that run's open missions, so a failed stage can get a successor; a pipeline no
stored mission carries is refused), `depends_on` (full mission IDs of stored
missions) and `replaces` (the ID of a mission of the same run that ended
without a pass). A mission takes no result and does not close until each
mission in its `depends_on` has closed with a pass, or has been replaced by
one that did.

## Example: Create an ADR

```text
Call mcp__plugin_ethos_self__adr with:
  method: "create"
  title: "Conventions over enforcement for write-sets"
  context: "Write-sets need an enforcement model"
  decision: "Conventions verified in review, not runtime sandboxes"
  status: "proposed"
```

## Writing Extensions via MCP

```text
Call mcp__plugin_ethos_self__ext with:
  method: "set"
  handle: "claude"
  namespace: "my-tool"
  key: "preference"
  value: "dark-mode"
```

## Degradation

MCP tools are only available when ethos is installed as a Claude
Code plugin and the session is active. If your tool also supports
CLI or filesystem access, fall back to those when MCP is unavailable.

```python
def get_identity(handle: str) -> dict:
    # Try MCP first (if in a Claude Code session)
    try:
        result = call_mcp("mcp__plugin_ethos_self__identity",
                         method="get", handle=handle)
        return result
    except MCPNotAvailable:
        pass
    # Fall back to CLI
    result = subprocess.run(
        ["ethos", "identity", "get", handle, "--json"],
        capture_output=True, text=True
    )
    if result.returncode == 0:
        return json.loads(result.stdout)
    # Fall back to filesystem
    return load_ethos_identity(handle)  # from filesystem.md
```
