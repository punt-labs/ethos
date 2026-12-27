---
description: Start work from a pipeline template — list, show, pick, start
argument-hint: "list|show <name>|pick [goal]|start <name> [ticket]"
allowed-tools: ["mcp__plugin_ethos-dev_self__pipeline"]
---
<!-- markdownlint-disable MD041 -->

Start work from a pipeline template via `mcp__plugin_ethos-dev_self__pipeline`. A template is a list of stages; starting one creates one mission (a tracked task contract) per stage.

## Usage

- `/ethos-dev:pipeline-dev` — list the templates (default)
- `/ethos-dev:pipeline-dev list` — list the templates
- `/ethos-dev:pipeline-dev show <name>` — show a template's stages
- `/ethos-dev:pipeline-dev pick [what you want to do]` — recommend a template
- `/ethos-dev:pipeline-dev start <name> [ticket]` — create the missions for a template

Parse $ARGUMENTS: the first word is the subcommand. If no argument is provided, default to `list`.

Templates are data and differ between repositories. Never assume a template name: take names from `method: list`.

## list

Call `method: list`. Show each template with its `when` and `ends_with` lines, and any warning about a template that failed to load.

## show

Call `method: show` with `name`.

## pick

1. If the user did not say what they want to do, ask.
2. Call `method: list`.
3. Compare the description with each template's `when` line. Recommend one template and say why in one sentence. If none fits, say so.

Do not create anything. Offer `/ethos-dev:pipeline-dev start <name>`.

## start

1. Call `method: show` with `name`. If the name is unknown, call `method: list` and ask which one.
2. Ask for the values the template cannot know. Do not invent any of them.
   - `vars`: a value for each `{key}` in the stages.
   - `stage_workers` and `stage_evaluators`: a worker and an evaluator for each stage that does not name its own. The two must differ.
   - `ticket`, if it was not given. The user may have none.
   - `context` and `budget_minutes`, if the user wants them.
3. Call `method: instantiate` with `dry_run: true`, your own handle as `leader`, and those values. A dry run creates nothing.
4. If the dry run fails, show the whole error: it names each failing stage, such as a missing var or a write set (the files a mission may change) that overlaps an open mission. Resolve it with the user and dry run again.
5. Show the plan: each stage's mission type, dependencies, worker, evaluator and write set, and every warning. The mission IDs in a dry run are placeholders. Ask the user to confirm.
6. Call `method: instantiate` again with the same values and without `dry_run`. Report the pipeline ID and each stage's mission ID.
7. Tell the user that a stage's worker is spawned after `ethos mission claim <stage mission id>`, once the stages it depends on have passed and their work is merged.
