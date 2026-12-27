---
description: Start work from a pipeline template — list, show, pick, start
argument-hint: "list|show <name>|pick [goal]|start <name> [ticket]"
allowed-tools: ["mcp__plugin_ethos-dev_self__pipeline", "mcp__plugin_ethos-dev_self__identity"]
---
<!-- markdownlint-disable MD041 -->

Start work from a pipeline template via `mcp__plugin_ethos-dev_self__pipeline`. A template is a list of stages; starting one creates one mission (a tracked task contract) per stage.

## Usage

- `/ethos-dev:pipeline-dev` — list the templates (default)
- `/ethos-dev:pipeline-dev list` — list the templates
- `/ethos-dev:pipeline-dev show <name>` — show a template's stages
- `/ethos-dev:pipeline-dev pick [what you want to do]` — recommend a template
- `/ethos-dev:pipeline-dev start <name> [ticket]` — create the missions for a template

Parse $ARGUMENTS: the first word is the subcommand. If no argument is provided, default to `list`. If the subcommand is not one of these, say so and show this usage.

Templates are data and differ between repositories. Never assume a template name: take names from `method: list`.

If `show` or `start` has no name, list the templates and ask which one. If the list is empty, say that no templates are installed and that `ethos seed` installs the starter ones.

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
   - Workers and evaluators: one `worker` and one `evaluator` may serve all stages. Use `stage_workers` and `stage_evaluators` for a stage that needs someone else. A stage's own names from `show` win over `worker` and `evaluator`. A stage's worker and evaluator must differ.
   - `ticket`, if it was not given. The user may have none.
   - `context` and `budget_minutes`, if the user wants them.

   For handles, call `mcp__plugin_ethos-dev_self__identity` with `method: list`. The `leader` is your own handle, from `method: whoami`. If there are fewer than two identities, `ethos setup` creates them.
3. Call `method: instantiate` with `dry_run: true`, `leader` and those values. A dry run creates nothing.
4. If the dry run fails, show the whole error. A missing var is reported one at a time, so get its value and dry run again until the dry run passes. A write set that overlaps an open mission, or a worker or evaluator that is refused, needs the user's decision.
5. Show the plan and ask the user to confirm.
   - From the dry run: each stage's mission type and dependencies, and every warning. The mission IDs are placeholders.
   - From `show` and the user's values (the dry run does not return them): each stage's worker, evaluator and write set, with the vars filled in.
6. Call `method: instantiate` again with the same values and without `dry_run`. Report the pipeline ID and each stage's mission ID. If this call fails, show the whole error and do not call it again: missions are stored one stage at a time, so earlier stages may already exist and would block a retry. Tell the user that `ethos mission list` shows open missions, that this run's carry a pipeline ID starting with the template's name and today's date, and that `ethos mission abandon <id> --reason <text>` retires each one. Retry only after the user says those are cleared.
7. Offer the next action: run `ethos mission claim <first stage's mission id>`, then spawn that stage's worker with the mission ID. Each later stage follows the same way once the stages it depends on have passed and their work is merged.
