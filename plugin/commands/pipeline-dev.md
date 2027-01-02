---
description: Start work from a pipeline template — list, show, pick, start, next, status
argument-hint: "list|show <name>|pick [goal]|start <name> [ticket]|next <run>|status <run>"
allowed-tools: ["mcp__plugin_ethos-dev_self__pipeline", "mcp__plugin_ethos-dev_self__identity"]
---
<!-- markdownlint-disable MD041 -->

Start work from a pipeline template via `mcp__plugin_ethos-dev_self__pipeline`. A template is a list of stages; each stage gets one mission (a tracked task contract): start creates the first, and next creates each later one when its stage is ready.

## Usage

- `/ethos-dev:pipeline-dev` — list the templates (default)
- `/ethos-dev:pipeline-dev list` — list the templates
- `/ethos-dev:pipeline-dev show <name>` — show a template's stages
- `/ethos-dev:pipeline-dev pick [what you want to do]` — recommend a template
- `/ethos-dev:pipeline-dev start <name> [ticket]` — start a run of a template
- `/ethos-dev:pipeline-dev next <run>` — create the mission of the stage that is ready
- `/ethos-dev:pipeline-dev status <run>` — show the state of a run

Parse $ARGUMENTS: the first word is the subcommand. If no argument is provided, default to `list`. If the subcommand is not one of these, say so and show this usage.

Templates are data and differ between repositories. Never assume a template name: take names from `method: list`.

If `show` or `start` has no name, list the templates and ask which one.

## list

Call `method: list`. Show each template with its `when` and `ends_with` lines, and any warning about a template that failed to load.

## show

Call `method: show` with `name`.

## pick

1. If the user did not say what they want to do, ask.
2. Call `method: list`.
3. Compare the description with each template's `when` line, or with its description if it has no `when`. Recommend one template and say why in one sentence. If none fits, say so.

Do not create anything. Offer `/ethos-dev:pipeline-dev start <name>`.

## start

1. Call `method: show` with `name`. If the name is unknown, call `method: list` and ask which one.
2. Ask for the values the template cannot know. Do not invent any of them.
   - `vars`: values that fill each `{key}` in a stage's write set (the files its mission may change), context or success criteria. Ask in plain words, such as "a short name for the work" or "the folder it changes". `show` prints write sets but not context or success criteria, so a key used only there appears first in a dry run error.
   - Workers and evaluators: a stage names roles (`worker_role`, `evaluator_role`), and `show` says who fills each. A stage's worker or evaluator is, in this order: its `stage_workers` or `stage_evaluators` entry, its own handle in the template, `worker` or `evaluator`, then the team member holding its role. The first member listed with a role fills it. So leave `worker` and `evaluator` out to let the roles decide. Each one replaces its role's member in every stage with no handle of its own, except where a stage entry names one. The team is the one `team:` names in `.punt-labs/ethos.yaml`, else the team with the active bundle's name. A role with no member is refused. A worker and evaluator who are one identity, or share a role, are refused.
   - `ticket`, if it was not given. The user may have none.
   - `context` and `budget_minutes`, if the user wants them.

   For handles, call `mcp__plugin_ethos-dev_self__identity` with `method: list`. The `leader` is your own handle, from `method: whoami`. If there are fewer than two identities, `ethos setup` creates them.
3. Call `method: start` with `dry_run: true`, `leader` and those values. A dry run creates nothing.
4. If the dry run fails, show the whole error. A missing var is reported one at a time, so get its value and dry run again until the dry run passes. A write set that overlaps an open mission, or a worker or evaluator that is refused, needs the user's decision.
5. Show the plan from the dry run and ask the user to confirm: each stage's mission type, dependencies, worker, evaluator and write set, and every warning. The mission IDs are placeholders. Say which stages one agent holds, so the user sees who reviews and who merges.
6. Call `method: start` again with the same values and without `dry_run`. Report the run ID, each stage's mission ID and every warning. If this call fails, show the whole error and do not call it again. A start that stopped part way names the run ID and the missions it stored. Tell the user that `ethos mission abandon <id> --reason <text>` retires each one, and that a retry needs another `id`.
7. Start creates the mission of each stage that takes no input, usually one, and binds your next spawn of its worker. Offer the next action: spawn that worker with the mission ID. When `start` or `next` names more than one mission, no spawn is bound: just before each spawn, run `next` with the run ID and that stage. Once a stage has passed and its work is merged, run `next`.

## next

Call `method: next` with the run ID as `id`. If the user gave none, ask for it. It creates the mission of each stage that is ready, or names the open one, and binds your next spawn of its worker when there is one mission. Report each mission and every warning, then offer to spawn the worker. Pass `stage`, `write_set`, `criteria`, `context`, `worker`, `evaluator`, `budget_minutes` or `dry_run` only when the user asks; `stage` also goes with `items`, as below. If nothing is ready, show the whole error; it names the blocking stage and the command that moves it on.

When a stage starts pipelines, `next` needs `items`: a list of `ticket`, `vars` (the child template's variables) and optional `context`, one child run each. Every item needs a ticket. Do not invent them. In `iterate`, take them from the result of the `tracker` mission, which holds one list for each such stage: DELIVER ITEMS for `deliver` and ACCEPT ITEMS for `accept`. In another template, take them from the mission result that lists them. Always pass `stage` with `items`. `[]` passes a stage. For `deliver`, pass it only when that result says its list is empty. The ACCEPT ITEMS list is a forecast: after `deliver` passes, check the tracker and give the stories as they stand then, adding or removing from that list. Pass `accept` `[]` only when that check finds none. Report each child run, and run `next` with a child's ID to go on with it.

## status

Call `method: status` with the run ID as `id`. If the user gave none, ask for it; `ethos pipeline list --runs` lists the runs. Show the run's state, each stage, the missions outside the stages and every warning. A state of `unknown` means a mission is missing from this copy or cannot be read; the warnings say which.
