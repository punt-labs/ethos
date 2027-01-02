# Pipeline run records

A **run** is one `ethos pipeline start`. Ethos writes one record for it and
reads the run's state from its missions. Closing a git stage adds to the record.

## Commands

```bash
ethos pipeline start build ... [--parent <run>]
ethos pipeline next <run> [--stage <name>] [--dry-run]
ethos pipeline status <run>
ethos pipeline list --runs
ethos pipeline publish <run> [--base <ref>] [--adr <id>]
```

All take `--json`. In the MCP `pipeline` tool, `start` takes `parent`, and `next` and `status` take the run
ID as `id`. The MCP tool does not list runs.

`start` checks the run record before it creates a mission. It refuses a run
ID that has a record, and the IDs `contract`, `results`, `reflections` and
`record`, which name other Ethos records. A start that stops part way names
the run, the missions it stored and what to do.

## The record

`.punt-labs/ethos/runs/<run>.yaml`, in the shared record tree (the main
checkout of a repository with linked worktrees). Outside a repository it is
`~/.punt-labs/ethos/runs/<run>.yaml`. Start writes it after it has created the
first mission. `next` writes it when it creates a later one. A git stage that closes with a pass updates it under a lock of the
run's own.

| Field | Holds |
|-------|-------|
| `run` | The run ID |
| `pipeline` | The template's name |
| `template_hash` | SHA-256 of the template as loaded. Comments and layout do not change it |
| `created_at` | When the run started |
| `leader` | The leader's handle |
| `ticket` | The `--ticket` value |
| `branch` | The branch checked out where the run started, until the `open` stage closes; then the branch checked out there. Absent on a detached HEAD, and when the name cannot be stored |
| `pull_request` | The pull request found when the `pr` stage closed |
| `revision` | How many times `next` and git stages have written the record. Of two copies, the higher one is the later. Absent until the first such write |
| `parent_run` | The `--parent` value. It must name a run that has a record |
| `vars` | The `--var` values that a stage takes. `start` names each of the others |
| `context` | The `--context` value, added to each later mission |
| `stages` | One entry per stage: its name, the stage it waits on (`after`), and its mission or the `plan` for one. `creating` holds an ID `next` has reserved and not yet recorded. A stage that starts pipelines holds `pipeline` and `items`, or `no_items`, instead |

Ethos redacts the record as it does other records: a credential or a home
path in a variable is not written. A record that lacks `pipeline`,
`template_hash`, `leader`, an RFC 3339 `created_at` or a stage name is
refused as damaged.

## Next

A stage with no mission is `waiting` until the stage it waits on has passed,
and then `ready`. `next` creates the mission of each ready stage from its plan,
which has the variables and roles already filled in. The evaluator's content is
hashed when the mission is created. `--write-set` and `--criteria` replace the
plan's, `--context` is added after it, and `--worker`, `--evaluator` and
`--budget-minutes` change them.

`next` writes the reserved ID to the record before it creates the mission. A
call that stops in between is finished by the next one, under the same ID. It
refuses when that ID now belongs to another run.

The reservation saves the plan as this call changed it, so the next call makes
the mission that was asked for. A mission of this run under the reserved ID is
its stage's mission: `status` reads it so, and `next` records it.

With nothing ready, `next` names the open mission, or says which stage blocks
the run and prints the whole `ethos mission dispatch` command that replaces its
mission, on the same terms. It names the run's problems before that command.
For a stage closed as escalated it first says that the run ends there unless
someone decides otherwise. When it names missions while another stage is
blocked, it warns about that stage too. When it names more than one, it binds
no spawn and says to run it with `--stage` before each spawn. A replacement
takes the leader of the mission it replaces. The refusal of a mission whose dependency ended
without a pass prints the same command. A context over 300 characters is not
repeated; the new context points at the old mission.

## Stages that start pipelines

A template stage has either `archetype` or `pipeline: <name>`. A `pipeline`
stage takes only `name`, `description`, `inputs_from` and `pipeline`, and it
needs `inputs_from`. Loading a template loads what its stages name, through the
same layers: a missing template or a cycle (`a -> b -> a`) refuses it.

Such a stage has no mission. `next` takes its work as items:

```yaml
- ticket: PL-1
  vars:
    feature: login
    target: internal/login, cmd/login
  context: optional
```

`ethos pipeline next <run> --items <file>` reads that list; the MCP tool takes
it as `items`. Every item needs a ticket, which it is known by. An unknown
field, a blank or missing file, an item without a ticket and two items with one
ticket are refused, as are two tickets that redaction makes one. `next` says
which part of an item redaction rewrote. A variable the child template does not
take is refused; inside `{}` a comma ends a value, so quote a value that holds
one. The mission arguments are refused for this stage, and `items` for a
mission stage.

A run with several such stages takes items only with `--stage` (MCP `stage`):
the refusal names the stages that can take them. Each stage has its own list in
the result of the mission that chose the work. For `deliver` of `iterate`, give
`[]` only when that result says its list is empty. Its `accept` list is a
forecast: after `deliver` passes, check the tracker and give the stories as
they stand then, adding or removing from the list; give `[]` only when that
check finds none.

An empty list, `[]`, says that nothing was chosen. The record holds `no_items`
and the stage passes with no child run. A stage that has items refuses it.

Each item starts one child run of the stage's template, with the parent's
leader, the parent's shared context before the item's, and `parent_run` set.
Every item is checked before any is started: one bad item starts nothing. Two
checks are narrower. A child that is partly stored is not checked again as a
new start. Mission IDs are checked one child at a time, so the day's counter
can run out between children. The
parent's record then lists every item with its reserved `run` ID before the
first child starts, and `started` marks each child that has its record. A
stopped call is finished by the next one, under the same IDs. An item given
again names its run. New items add runs until the stage has passed.

A recorded item can stop passing the checks before its child starts. `next`
goes on with the other items and stages, then fails (the MCP tool returns an
error), naming it after what did succeed. To correct the item, give it again: an item
with no part of its child run stored takes the new `vars` and `context`. Once a
part is stored, they are not applied and `next` says so. A ticket alone changes
nothing.

`next` does not resume a child run around a stored mission that matches none of
its first stages, or that cannot be read: abandon or repair it first. A record
at an item's run ID must name this run as `parent_run` and the stage's
template.

The stage has `passed` when every item's child run passed. Else it is `open`
while a child is open, `ready` while a child is still to start, then `failed`,
`abandoned` or `unknown`. A child run that is not in this copy,
or cannot be read, is `unknown` and named in `problems`.
A failed mission is replaced inside the child run. `status` lists each child
with its ticket, state and the stage it is at (`children` in JSON).

Publishing a parent run publishes its missions and record. Publish each child
run by its own pull request.

## Git stages

Closing with a pass checks a mission of type `git` when its run has a record
and its stage is named `open`, `pr` or `land`. A replacement stands in the
stage of the mission it replaces, whatever its own type. When the replaced
mission has no files here, the replacement's type decides, and the close says
so. Any other close runs
no check, and so does `--status failed` or `escalated`. A check that fails says
what is missing and how to fix it, and leaves the mission open. A check that
does not run says why. A record that cannot be decoded refuses only the
missions it names. `ethos mission close` and the MCP
`mission` close run the same checks.

| Stage | The close needs | It records |
|-------|-----------------|------------|
| `open` | A branch other than the default one checked out in the checkout that closes | `branch` |
| `pr` | An open or merged pull request for the run's branch. One from a stranger's fork, or merged before the run started, does not count | `pull_request`, and the checked-out branch when only it has the pull request. The close prints both |
| `land` | A commit on the default branch that brought a mission of this run, carrying a verified provenance manifest | nothing |

The default branch is `origin/HEAD`, else `origin/main`, `origin/master`,
`main` or `master`. Ethos does not fetch.

A fork is the user's own when `origin` names it. `gh` names a fork's owner,
which must be `origin`'s. `glab` does not. When `origin` is the project that
takes the merge request, one from another project does not count. When
`origin` is a fork, every merge request listed counts.

The `pr` and `land` stages ask `gh` for a GitHub `origin` and `glab` for
another remote host. Each call is bounded at 15 seconds. When there is no
remote or CLI, or the CLI cannot answer, `pr` passes on the leader's evidence.

`land` decides in this order:

1. A recorded pull request that is open refuses the close.
2. When the default branch's history holds the run's work, the manifest is
   verified and the stage passes, whatever branch the pull request merged into.
3. Otherwise the hosting service words the refusal: not merged, merged into
   another branch, or merged without a manifest. A merge commit without one
   cannot gain it, so only `--status escalated` ends the stage.

The history is the default branch's first parents since the run started. It
holds the run's work when a commit, or one a merge brought in, names a manifest
listing a mission of this run. Mission IDs are counted per machine, so a listed
mission counts only when its contract at that commit names the run. A merged
commit whose message names no manifest, such as a publication commit, names
those it adds.

When a merge commit brought that commit in, the merge can have dropped or
changed what it published. So `land` also reads the commit on the default branch
that brought it: each manifest must be there, with every record and summary row
it lists. Other rows in `missions.jsonl` do not matter. Later commits are not
read. With no
pull request to go by, `land` names the passed missions of the run that no such
manifest lists.

A default branch with no provenance manifest belongs to a repository that does
not publish. `land` then asks only the hosting service, and refuses an unmerged
pull request or one merged into another branch. With no hosting answer, it
passes and says so.

A shallow repository that does not show the merge passes with a note. A merged
commit without a manifest cannot gain one. To end its `land` stage, close it
with `--status escalated`.

The `land` mission is closed after the merge, so its record is not in the merge
commit, and the check does not ask for it.

## State

`status` reads the missions each time. Nothing stores a state.

A stage's missions are the one in the record and every mission of the run
that replaces it, directly or through a chain (a `mission dispatch` with the
run's `--pipeline` and `--replaces`).

| Stage state | When |
|-------------|------|
| `unknown` | A file that `status` reads for it is damaged, or none passed and one of its missions is not in this copy |
| `waiting` | It has no mission, and the stage it waits on has not passed |
| `ready` | It has no mission, and the stage it waits on has passed |
| `passed` | One of its missions closed with a pass |
| `open` | None passed and one is open |
| `abandoned` | None passed or is open, and the newest was abandoned |
| `failed` | None passed or is open, and the newest was closed without a pass, as failed, escalated or with no passing result |

| Run state | When |
|-----------|------|
| `unknown` | A stage is unknown, or a results file that `status` reads for a mission outside the stages is damaged |
| `open` | A stage is ready and none is unknown; or a stage is open; or every stage passed and a mission outside the stages is open |
| `failed` | No stage is unknown, ready or open, and a stage failed |
| `abandoned` | No stage is unknown, ready, open or failed, and a stage was abandoned |
| `passed` | Every stage passed and no mission outside the stages is open |

`status` does not read every file, and a file it does not read changes no
state. It reads:

- the contract of each mission the record names. Damaged, its stage is
  `unknown`.
- the contract of each other mission. Damaged, `status` cannot tell which run
  or stage it belongs to. The stages keep their states, and `problems` names
  the mission.
- in a stage, the results file of each mission closed with status `closed`,
  and of the mission that decides a `passed`, `failed` or `abandoned` stage.
- outside the stages, the results file of each mission that is `closed` or
  `failed`.

So a mission closed with `--status failed` and then replaced by one that
passed has its results file left unread. The stage is `passed` even if that
file is damaged.

A run with a failed stage and an open one is `open`. The newest mission is
the one created last; missions created at the same instant are ordered by ID.

Mission IDs restart every day. A contract under an ID the run names counts
only when its `pipeline` is this run. Another run's contract gives no state,
verdict or pull request, and the run's mission is not in this copy.

A mission dispatched into the run without `--replaces` belongs to no stage.
`status` lists these missions apart. An open one keeps the run from being
`passed`. An ended one changes nothing.

## Problems

`status` and `list --runs` report what they could not read or decide:
missions that are not in this copy, mission files that cannot be read, a
mission that ended without a result, and history that git cannot show. Text
output prints them on stderr; JSON carries them in `problems`. `status` fails
on a damaged mission file that a stage needs. `list --runs` shows that run as
`unknown` and goes on.

A clone holds only what was published. A stage whose mission is absent reads
`unknown`. A stage that reads `failed` or `abandoned` can have a replacement
that this copy does not hold. A closed or abandoned replacement shows as a
problem when `missions.jsonl` here lists it. Otherwise it cannot be detected,
and the stage reads as the replaced mission left it. A failed or abandoned
stage also names the mission directories here that hold no readable contract.

## What a stage left

A finished stage shows the verdict of its deciding mission. A passed stage
also shows the merge commit and pull request, read from the first-parent
history of the default branch (`origin/HEAD`, else `origin/main`,
`origin/master`, `main` or `master`). A commit counts when its message has a
`Mission: <id>` line, or an `Ethos-Provenance:` line naming a manifest that
lists the mission. A commit whose contract for that mission names another run
does not count. A merge commit also counts what it merged. A commit that
changes only Ethos records under `.punt-labs/ethos/` (`missions/`,
`missions.jsonl`, `provenance/`, `runs/`, `adrs/`) does not count, unless a
merge brought it in and the merge as a whole changes more than those records.
The newest counting commit wins. Only commits dated at or after the run's start are read, which needs git 2.37
or later; an older git reports that it cannot read the history. The pull
request number is the `(#N)` that ends the
subject, or the number in a `Merge pull request #N` subject.

A shallow clone holds part of the history, and `status` says so when a passed
stage has no commit.

A passed `pr` stage shows the recorded pull request, before history does.

`status` asks no remote. Fetch first, or a pull request merged elsewhere is not
shown. A `-` means the history does not say.

## Publishing

`ethos pipeline publish <run>` publishes every mission of the run that has
ended: each stage's, replacements, and missions outside the stages. It names
those still open. It takes `--base` and `--adr` as `mission publish` does.
Close the `pr` stage before publishing, or publish again after it, so that the
published record holds the pull request. A second publication before a commit
replaces the first one's manifest. It refuses when
the checkout's copy of that manifest was edited. A damaged mission older than the run does
not stop publication; it is named as unreadable.

To publish a run again after committing an earlier publication, use `--base
origin/main`; the new manifest covers the whole branch, and `ethos provenance
message HEAD` names it.

`ethos mission publish <mission>...` copies the record of each published
mission's run with it, stages it and lists it in the manifest. It takes the
record from the shared store, or from `HEAD` when the store has none, as in a
linked worktree whose branch brought the record. When both hold one and they
differ, it refuses. The same file in both is not a difference, nor is a `HEAD`
record with a lower `revision` that differs only in what git stages record. What is published
is redacted. It names each run that has no record in either, in text
and in JSON (`runs_without_record`). It also
names the missions of those runs that neither the publication nor `HEAD`
holds, replacements included (`missions_not_carried`).
`provenance verify` refuses a commit that holds the record of a listed
mission's run when the manifest does not list it.

An Ethos version without run records refuses such a manifest. Upgrade every
machine that verifies publications, including the one whose Git hooks run.

## Runs without a record

A run started before Ethos wrote records has none, and so does a start that
failed after creating some missions. `status` says so. List the missions
instead:

```bash
ethos mission list --pipeline <run> --status all
```

`list --runs` shows only runs that have a record, oldest first. It reads the
missions once and does not read the history.
