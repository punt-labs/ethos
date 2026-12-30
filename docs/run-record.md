# Pipeline run records

A **run** is one `ethos pipeline start`. Ethos writes one record for it and
reads the run's state from its missions.

## Commands

```bash
ethos pipeline start build ... [--parent <run>]
ethos pipeline status <run>
ethos pipeline list --runs
```

Each takes `--json`, except that `--parent` is an input to `start` only. In
the MCP `pipeline` tool, `start` takes `parent`, and `status` takes the run
ID as `id`. The MCP tool does not list runs.

## The record

`.punt-labs/ethos/runs/<run>.yaml`, in the shared record tree (the main
checkout of a repository with linked worktrees). Outside a repository it is
`~/.punt-labs/ethos/runs/<run>.yaml`. Start writes it once, after it has
created the missions.

| Field | Holds |
|-------|-------|
| `run` | The run ID |
| `pipeline` | The template's name |
| `template_hash` | SHA-256 of the template as loaded. Comments and layout do not change it |
| `created_at` | When the run started |
| `leader` | The leader's handle |
| `ticket` | The `--ticket` value |
| `branch` | The branch checked out where the run started. Absent on a detached HEAD |
| `parent_run` | The `--parent` value. It must name a run that has a record |
| `vars` | The `--var` values |
| `stages` | One entry per stage: its name and the mission created for it |

Ethos redacts the record as it does other records: a credential or a home
path in a variable is not written.

## State

`status` reads the missions each time. Nothing stores a state.

A stage's missions are the one in the record and every mission of the run
that replaces it, directly or through a chain (`mission dispatch
--pipeline <run> --replaces <mission>`).

| Stage state | When |
|-------------|------|
| `passed` | One of its missions closed with a pass |
| `open` | None passed and one is open |
| `abandoned` | None passed or is open, and the newest was abandoned |
| `failed` | None passed or is open, and the newest ended another way |

| Run state | When |
|-----------|------|
| `passed` | Every stage passed |
| `open` | A stage is open |
| `failed` | No stage is open and a stage failed |
| `abandoned` | No stage is open or failed, and a stage was abandoned |

A run with a failed stage and an open one is `open`.

## What a stage left

A finished stage shows the verdict of its deciding mission. A passed stage
also shows the merge commit and pull request, read from the first-parent
history of the default branch (`origin/HEAD`, else `origin/main`,
`origin/master`, `main` or `master`). A commit counts when its message has a
`Mission: <id>` line, or an `Ethos-Provenance:` line naming a manifest that
lists the mission. The pull request number is the `(#N)` that ends the
subject, or the number in a `Merge pull request #N` subject.

Ethos asks no remote. Fetch first, or a pull request merged elsewhere is not
shown. A `-` means the history does not say.

## Publishing

`ethos mission publish <mission>...` copies the record of each published
mission's run with it, stages it and lists it in the manifest.

An Ethos version without run records refuses such a manifest. Upgrade every
machine that verifies publications, including the one whose Git hooks run.

## Runs without a record

A run started before Ethos wrote records has none, and so does a start that
failed after creating some missions. `status` says so. List the missions
instead:

```bash
ethos mission list --pipeline <run> --status all
```

`list --runs` shows only runs that have a record.
