# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

- A `monitor` pipeline template for after a release or deployment: it checks
  the publish results, watches the named signals for a period, asks a person
  to rule healthy, hold or roll back, carries that out and records it. It takes
  `feature`, `period` and `signals`, and the release's issue as the ticket.
  (PL-2757)
- A template variable given an empty value is refused at start, by name, as a
  missing one is. (PL-2757)
- A pipeline stage may say `pipeline: <name>` instead of `archetype`. `ethos
  pipeline next <run> --items <file>` (MCP `items`) then starts one child run
  per item, and `status` shows each child. An empty list records that nothing
  was chosen and passes the stage. Every item needs a ticket. An older `ethos` cannot read a run record
  that has pipeline stages. (PL-2739)
- `iterate` ends in a `deliver` stage that starts a `build` run for each chosen
  task or unsplit issue, and an `accept` stage: once every `build` run has
  passed, it starts an `accept` run for each open story whose tasks are all
  merged. A run with both stages takes items only with `--stage`. (PL-2739,
  PL-2987)
- `ethos pipeline next <run>` creates the mission of each stage that is ready,
  from the plan in the run record. `--write-set`, `--criteria`, `--context`,
  `--worker`, `--evaluator`, `--budget-minutes`, `--stage` and `--dry-run`
  change or preview it. The `pipeline` MCP tool gains the `next` method.
  (PL-2737)
- `ethos pipeline start` and `next` bind your next spawn of the stage's worker
  to its mission, so a pipeline stage needs no `ethos mission claim`. (PL-2737)
- For a failed or abandoned stage, `next` prints the `mission dispatch` command
  that replaces it, on the same terms. `dispatch` with `--replaces` may omit
  `--write-set` when the mission type needs none. (PL-2737)
- `ethos pipeline publish <run>` publishes every ended mission of a run with
  its run record. It takes `--base` and `--adr` as `mission publish` does.
  (PL-2740)
- A pipeline stage may name `worker_role` and `evaluator_role`. The team named
  by `team:` in `.punt-labs/ethos.yaml`, else the team with the active bundle's
  name, fills them. All thirteen built-in templates name roles, so a start needs
  no worker or evaluator flags when the repository's team fills those roles.
  `pipeline show` prints each role, who fills it and who else holds it. The
  `--worker`, `--evaluator`, `--stage-worker` and `--stage-evaluator` flags
  all win over a role. A blank `--worker` or `--evaluator` is refused. A worker
  and evaluator who share a role are refused. A real start now prints each
  stage's worker and evaluator. Giving a member a second role changes their
  evaluator hash, so open missions they evaluate refuse new evaluator spawns.
  (PL-2738)
- The starter roles gain `product` and `designer`. Starter and foundation
  `reviewer` and `coo` gain `Write`, the foundation `reviewer` and the starter
  `architect` gain `Bash`, so each can do the stages the templates give it.
  `ethos seed` upgrades the role files in your home directory that you have
  not edited. A repository set up with `ethos setup` keeps its own copies in
  `.punt-labs/ethos/roles/`, which `ethos seed` does not change: there, give
  `reviewer` the tools `Write` and `Bash`, and `coo` the tool `Write`. A role's
  tools are part of its holder's evaluator hash, so close open missions they
  evaluate first. (PL-2738)
- `ethos pipeline start` writes a run record. A run is one pipeline start,
  and `.punt-labs/ethos/runs/<run-id>.yaml` names the mission of each stage.
  See [run records](docs/run-record.md). (PL-2736)
- `ethos pipeline status <run>` shows the state of a run and of each stage,
  and what each finished stage left: verdict, pull request and merge commit.
- `ethos pipeline list --runs` lists the runs with their states.
- `ethos pipeline start --parent <run>` records that a run is part of another.
- The `pipeline` MCP tool gains the `status` method, and `start` takes
  `parent`.
- A pipeline dry run shows each stage's contract: worker, evaluator, write
  set, success criteria, context, ticket and time box. The CLI prints them,
  and `--json` and the `pipeline` MCP tool return them, also for a real
  start. The values are the stored ones, redacted, and the context every
  stage shares prints once. (PL-2846)
- `ethos mission publish` carries the record of each published mission's run.
  It names the runs without a record and the missions it does not carry.
  Ethos 6.0.0 and older refuse a provenance manifest that lists a run record.
  Upgrade every machine that commits or verifies publications first.
- A handoff check may set `on_unavailable: block`, `advise` or `skip`. It says
  what a stop does when ethos cannot run the check, for example when the host
  refuses the sandbox. Without it the check follows `on_fail`, as before.
  Ethos 6.0.0 and older reject a check set that uses the field. (PL-2756)

### Changed

- `ethos pipeline start` now creates only the first stage's mission. Run
  `ethos pipeline next <run>` when a stage has passed and its work is merged. A
  write-set overlap of a later stage is a warning at start. The built-in
  templates no longer ask a worker to check that the stage before passed.
  (PL-2737)
- Closing an `open`, `pr` or `land` stage of a run with a pass now checks git
  and the hosting service, on the command line and over MCP. A failed check
  leaves the mission open. See [run records](docs/run-record.md). (PL-2740)
- A run record gains `pull_request` and `revision`. An ethos built before this
  change refuses a record that has them. (PL-2740)
- `pipeline start` prints the run ID and the command that shows its state.
  Its JSON gains `run`, beside `pipeline`.
- `pipeline start` reports a `--var` that no stage uses, and does not record
  it.
- Finding the pull request of a stage needs git 2.37 or later.

### Fixed

- A session warning from `ethos mission abandon` no longer says
  `mission close`.
- A subagent stop gates the files that changed since the subagent started, in
  every worktree, and names each worktree in the command to run. Changes made
  with Bash, commits, stashes and deletions count. (PL-2756)
- A subagent is no longer gated on a file another subagent wrote with Write or
  Edit, if that subagent runs the same handoff checks and is still running or
  its stop saw the same content,
  or on a clean worktree that appears or vanishes at a commit already on a
  branch. A change with no known author still counts for every agent it may
  belong to. (PL-2756)
- A stop that cannot compare the repository with the subagent's start says so
  and why, instead of staying silent. (PL-2756)
- A stop is no longer blocked by an orphan or unborn worktree. A locked
  worktree with no directory no longer stops the comparison. (PL-2756)
- The same "handoff checks deferred" message is given to an agent once for the
  same content of the named worktree, and only after it is delivered. The
  records kept for this under `.punt-labs/local/ethos/handoff-said/` are
  deleted after seven days. (PL-2756)
- `on_unavailable: block` also blocks `live-verified` and untrusted-Xcode
  deferrals. (PL-2756)

## [6.0.0] - 2026-12-29

### Added

- A pipeline template may carry `when`, the situation it fits, and
  `ends_with`, the deliverable a run ends in. `ethos pipeline list`
  and `show`, and the `pipeline` MCP tool's list and show, print both when
  set. A template without them prints as before. A description, `when` or
  `ends_with` written as a YAML block is shown on one line. (PL-2679)
- `.punt-labs/ethos.yaml` accepts a `tracker` line: one line of free text
  saying where the repo tracks work, for example
  `tracker: "Linear team PL, label repo:ethos"`. Ethos stores it and never
  interprets it; there is no per-tracker code. The deposited guide tells an
  agent to read the line, or to work the tracker out from the repo and record
  it when absent. A bare `tracker:` with no value, a value that spans several
  lines, or one that is not text makes the whole config invalid, with an
  error naming the field. (PL-2682)
- The `foundation` starter team gains a product seat and a designer seat.
  Product defines the problem and writes the PR/FAQ, user stories,
  acceptance criteria and backlog order, and checks finished work against
  the criteria. Designer prototypes and critiques how the product looks and
  behaves; the screenshots the owner approves are the specification. Both
  report to the COO. `ethos seed` deposits them. (PL-2684)
- `/ethos:pipeline` in the Claude Code plugin: `list` shows the templates
  with the situation each fits, `show <name>` its stages, `pick` helps
  choose one for the work at hand, and `start <name>` asks for the values a
  run needs, shows a dry run, then creates one mission per stage. The
  template names are data, so the command takes any template the repository
  can list. (PL-2683)
- Twelve pipeline templates, each with the situation it fits and the
  deliverable it ends in: `conceive`, `groom`, `shape`, `prototype`,
  `design`, `spike`, `iterate`, `build`, `diagnose`, `document`, `accept`
  and `release`. Every run ends in a named deliverable: a merged pull
  request, an updated tracker, a ruling or a release. Six mission types back
  the new stages: `decide`, `demo`, `git`, `prototype`, `tracker` and
  `write`. (PL-2680)
- The guide `ethos enable` deposits carries a table that maps a situation
  to the pipeline that fits it: one row per template with a `when` line.
  A project-scope guide lists the templates the repository and a bundle it
  carries hold, and the built-in ones; a personal guide adds the machine's
  own, unless the repository resolves repo-only. `ethos enable --refresh` rebuilds the
  table; a plain `ethos enable` leaves it as it is. A template that cannot
  be read, or whose `name:` differs from its file name, makes the refresh
  fail and name the file, and the existing guide is kept. (PL-2681)

### Changed

- `ethos setup` copies the team, its identities and their attributes into
  `.punt-labs/ethos/`, so a clone resolves with an empty home directory. It
  writes no `active_bundle`, commits no extension files, writes nothing into
  a legacy submodule, and replaces a configured `team:` only with `--bundle`.
  An existing `.vendor.yaml` keeps every entry it records. These refusals
  come before the first write: an email or GitHub handle that another
  identity owns, whatever the case; an unreadable `.vendor.yaml`,
  `.gitmodules`, bundle or team file; and under `resolution: repo-only` a home
  bundle, a missing agent identity or a missing attribute. A failure while
  copying leaves a partial copy that a second run completes. A gap in a file
  setup does not copy is a warning that names the file. Setup keeps a stored
  identity and says by field how it differs from your answers. A second
  developer needs nothing in their home directory that the repository holds.
  (PL-2772)
- `ethos setup` and `ethos vendor` never write through a symbolic link in the
  repository. A linked file at a destination is replaced with a regular file,
  and a linked directory that would receive a file is refused before the first
  write. (PL-2772)
- `ethos doctor` compares emails and GitHub handles for duplicates as identity
  lookup does, so it reports every pair that lookup finds ambiguous.
  (PL-2772)
- **Breaking:** the pipeline commands are top level:
  `ethos pipeline list|show|start`, where `start` creates one mission per
  stage. `ethos mission pipeline` and its `instantiate` verb are removed,
  with no alias; scripts must use the new names. The `pipeline` MCP tool's
  method is `start`, and `instantiate` is an unknown method. The new
  `ethos pipeline pick` prints which template fits which situation, one row
  per template with a `when` line. (PL-2735)
- `depends_on` is enforced. A mission takes no result and does not close
  until each mission it depends on has closed with a pass, or has been
  replaced by one that did. The refusal names the dependency, its state
  and the next command. A mission blocked this way can be abandoned even
  after its worker was spawned. A contract takes `replaces`, the ID of a
  mission of the same pipeline run that ended without a pass; the
  `mission` tool's `dispatch` accepts it, `ethos mission dispatch` takes it
  as `--replaces`, and `mission show`
  prints `pipeline`, `depends_on` and `replaces` when set, and
  `Replaced by:` with each replacement of an ended mission. A contract
  that lists the mission it replaces in its own `depends_on` is refused.
  (PL-2773)
- The pipeline templates and mission types ethos ships are built into the
  binary and need no `ethos seed`. They are looked up in the repository, then
  the active bundle, then the binary, then `~/.punt-labs/ethos/`. A file in
  `~/.punt-labs/ethos/` no longer replaces a shipped name, including one an
  earlier seed wrote: to change a shipped template or type, put a file of
  that name in the repository or a bundle. Mission types are now also read
  from the active bundle. Under `resolution: repo-only`,
  `~/.punt-labs/ethos/` is not read for either. A name that differs from a
  shipped one only in letter case is not read from `~/.punt-labs/ethos/`.
  (PL-2714)
- `ethos seed` no longer writes mission types or pipeline templates. It
  removes the copies an earlier seed wrote and nobody edited, and keeps the
  rest. Its additive repair of seeded mission types is gone with them.
  (PL-2714)
- The MCP server's startup instructions no longer name any template. They
  point at the `pipeline` tool, which lists the templates the repository
  has. (PL-2680)
- `ethos mission lint` no longer suggests a pipeline for a contract. The
  table in the deposited guide and the `pipeline` tool's list are where a
  template is chosen. (PL-2681)
- Behaviour change: a pipeline template whose `name:` differs from its file
  name no longer loads. `list`, `pick`, `show`, `start` and the `pipeline` MCP
  tool refuse it with one message naming the file. A file such as
  `quick_fix.yaml` holding `name: quick-fix` must be renamed
  `quick-fix.yaml`. (PL-2735)

### Removed

- The `ethos ui` command and its local web dashboard. Use
  `ethos mission show`, `ethos find missions` and `ethos audit show` to read
  the same records. (PL-2451)
- The pipeline templates `coe`, `coverage`, `docs`, `formal`, `full`,
  `product`, `quick` and `standard`, and the mission types `audit`,
  `design`, `orchestrate`, `report` and `test`. `ethos seed` removes the
  unmodified copies an earlier seed left and keeps a file you edited. Once a
  type's file is gone, a new mission of that type is refused with `unknown mission type`; stored
  missions of those types still list and show. There are no aliases: use
  `build` where you used `quick` or `standard`, `diagnose` for `coe`,
  `document` for `docs`, and `conceive` for `product`. (PL-2680)

- The gstack team bundle and its six plugin skills (`gstack-debug`,
  `gstack-design`, `gstack-plan`, `gstack-qa`, `gstack-review`,
  `gstack-ship`). `ethos seed` no longer deposits the bundle and removes the
  unmodified flat skill copies an earlier seed left; a bundle directory left
  on disk is not touched. `ethos disable` still withdraws the permission
  rules older versions wrote for the skills. A repo whose
  `.punt-labs/ethos.yaml` still says `active_bundle: gstack` keeps working
  where the bundle directory is still on disk; on a machine without it, team
  and pipeline commands fail and `ethos seed` says so. The remedy is
  `ethos team activate foundation`, or vendoring the team into the repo.
  Generated agents no longer list a gstack skill. `ethos seed` now names each
  flat skill copy it removes. (PL-2654)
- The slash commands `/ethos:ext`, `/ethos:identity`, `/ethos:personality`,
  `/ethos:role`, `/ethos:session`, `/ethos:talent` and `/ethos:writing-style`.
  The `ethos` command line and the MCP tools of the same names are unchanged.
  `/ethos:enable`, `/ethos:disable` and `/ethos:team` remain. `ethos disable`
  still withdraws the permission rules older versions wrote for the removed
  commands. (PL-2655)
- The MCP tools `enable` and `disable`. Use `enablement` with `action`
  `enable` or `disable`. (PL-2655)

### Fixed

- The OpenTelemetry libraries are updated to 1.48.0, which fixes three
  moderate security advisories in their network exporters. Ethos records usage
  on the local machine only and sets up no network exporter.
- A session's mission no longer follows it into a repository that holds no
  contract for that mission. Commits there get no `Mission` or `Delegation`
  trailer. Audit lines there name no mission. `ethos mission create` there no
  longer warns that the mission was not found. Agent spawns there are no
  longer denied or recorded under the mission. (PL-2774)
- `ethos mission claim` now fails in a repository that does not hold the
  mission. A mission created outside any repository can be claimed only from
  outside one. (PL-2774)
- A `MISSION_ID` set in the environment still applies in every repository.
  Commits get its trailers, and Agent spawns are bound to it. (PL-2774)
- Audit lines written before this fix can still make the storage upgrade copy
  another repository's mission into this one. Delete the copied
  `.punt-labs/ethos/missions/<id>` directory to undo the copy. (PL-2774)
- The storage upgrade no longer loses credentials when a repository overlay
  exists in both its old and new location. Keys only the old copy holds are
  copied into the new one (whose values win a shared key) before the old copy
  is deleted. Invalid legacy keys and unions over the namespace key limit leave
  both copies in place and are reported, never named or printed.
- `ethos mission publish` accepts a mission with an empty write set when its
  type allows one. It refused every such mission. (PL-2714)
- `ethos pipeline list` exits 1 when it cannot read a template, after
  printing the others, and names each such file. (PL-2735)
- A `.yml` template or mission-type file, or a `.yaml` file whose name starts
  with a dot, is named in an error instead of being skipped. (PL-2735)
- A merge that stops on a conflict commits once it is resolved. The
  pre-commit hook refused it with `source blob mismatch` when the merged
  branch carried a provenance manifest older than its source. The hook now
  skips a manifest whose file, records and summary rows match the merged
  commit; it still refuses a record changed or added in the resolution, and
  a stale manifest of your own branch. A manifest replaced by a symbolic
  link is now checked. (PL-2785)

## [5.6.0] - 2026-12-25

### Added

- A `pipeline` MCP tool (`list`, `show`, `instantiate`) creates one linked
  mission per stage, as `ethos mission pipeline` does, and `mission` gains a
  `dispatch` method that builds a contract from `worker`, `evaluator`,
  `write_set`, `criteria` and optional `extract_into`, `context`, `ticket`,
  `type` and `budget`, as `ethos mission dispatch` does. A `write_set` or
  `extract_into` element is split on commas and whitespace on both surfaces,
  and a split is reported. (PL-2511)
- `pipeline instantiate` checks every stage before it creates any mission: the
  id, the vars, a worker and an evaluator per stage, contract validation,
  evaluator resolution, write_set overlap with the missions already open, the
  redaction of each record, and an ID for every stage from the day's counter
  (999 a day). A failure creates nothing and names every stage that fails,
  never a stand-in mission ID, on MCP and on
  `ethos mission pipeline instantiate`. An `id` that a stored mission already
  carries is refused, as is a run whose day counter will issue an ID that a
  stored mission already has (a reset or restored counter). `dry_run` and
  `--dry-run` run the same checks. The run's first stage is stored under the
  create lock, which refuses an `id` another run took in the meantime, so two
  runs with one explicit `id` cannot both claim the same files. After the
  checks pass, only a mission another process stores in the meantime, or an
  I/O failure, can leave earlier stages stored. (PL-2512)
- `pipeline instantiate` sets one stage's worker or evaluator: MCP
  `stage_workers` and `stage_evaluators` (stage name to handle), CLI repeatable
  `--stage-worker stage=handle` and `--stage-evaluator stage=handle`. An
  override wins over the stage's own handle and the default; a stage name the
  pipeline does not have is refused; a stage's worker and evaluator must still
  differ. `context` (added after the stage's own context), `ticket` and
  `budget_minutes` (CLI `--context`, `--ticket`, `--budget-minutes`) apply to
  every stage. (PL-2512)
- A contract's budget gains `minutes`, a positive time box shown by
  `mission show` and set by `mission dispatch` (MCP `budget_minutes`, CLI
  `--budget-minutes`). Nothing enforces it. Contracts decode strictly, so a
  binary built before this change cannot read a contract that sets
  `budget.minutes`: every reader must run this version or later before any
  contract sets it. (PL-2512)
- `mission dispatch` takes a pipeline ID (MCP `pipeline`, CLI `--pipeline`) and
  `depends_on` (MCP `depends_on`, CLI repeatable `--depends-on`). A mission
  dispatched with a run's pipeline ID does not conflict on write_set with that
  run's open missions, as the run's own stages do not, so a failed stage can
  get a successor. A pipeline ID that no stored mission carries and a
  `depends_on` that names no stored mission are refused. A hand-written
  `pipeline:` in a contract given to `mission create --file` is not checked and
  gets the same exemption. (PL-2512)
- `ethos serve` sends MCP server instructions in its initialize response, so
  a client that lists tools by name only still tells the agent to use the
  Ethos tools and to start delegated work from a pipeline. The text is chosen
  once at startup: on when a repository tool would run, otherwise one text
  per reason Ethos is off (no enablement marker, a personal disable, the
  committed opt-out, or an enablement state it cannot read). The opt-out text
  tells the agent not to lift the opt-out. When the store cannot be used, it
  says so and points to doctor instead. (PL-2511)
- The `enablement`, `enable` and `disable` MCP tools say when a call changed
  the checkout's state: the repository tools are now live, or now skip their
  work, and the server instructions sent at startup no longer describe this
  checkout. They add nothing when the state did not change. (PL-2512)
- The server instructions name every registered tool, and a test fails when a
  registered tool is named neither there nor in the guide, or a named tool is
  not registered. (PL-2512)

### Changed

- The seeded `coe` pipeline runs investigate, root-cause, test, fix,
  document: the test stage writes the failing regression test before the fix
  stage makes it pass. (PL-2512)

- Every tool the server registers is now classified for verifier spawns
  (DES-069): `adr`, `talent`, `personality`, `writing_style`, `role`, `team`,
  `ext`, `vendor`, `enablement`, `enable` and `disable` write inside the repo
  and are denied there; `status` only reads. They were denied as unclassified.
  A test fails when a registered tool has no classification. (PL-2511)
- `pipeline` and archetype file names are refused only when they could leave
  their directory (empty, a path separator, `.`, `..`, a leading dot, NUL), and
  the refusal is its own error, not "not found". `quick_fix.yaml` and
  `Report.yaml` load again. `list` no longer shows a name `show` would refuse.
  (PL-2511)
- A mission whose archetype file exists but cannot be parsed now fails to load
  with that error instead of being validated against the embedded archetype of
  the same name. Its write_set still counts when another mission is created.
  (PL-2511)
- The `pipeline` MCP tool reads `dry_run`, `name`, `leader`, `worker`,
  `evaluator` and `id` strictly: a value of the wrong type is an error, not a
  default. With no home directory it says so instead of reporting "pipeline not
  found". (PL-2511)
- The guide `ethos enable` deposits teaches the Ethos MCP tools first and
  pipelines as the normal way to start delegated work, with the template to
  pick for each kind of change. The `/mission` skill starts multi-step work
  from a pipeline. Existing repos get the new guide with
  `ethos enable --scope project --refresh`. (PL-2511)

### Fixed

- Handoff checks with `network: loopback` now run on a Linux kernel without
  IPv6, using IPv4 loopback alone. They were deferred with "address family not
  supported by protocol".

## [5.5.0] - 2026-12-17

### Added

- Usage records now count each ethos skill and slash command used, by name
  only (never arguments or prompt text): skills the model invokes, commands
  typed or invoked through the Skill tool, and the development plugin's
  `-dev` commands. A new `UserPromptExpansion` hook and a `Skill` match on
  `PreToolUse` run `ethos hook feature-use`, which counts even where ethos is
  off. (PL-2223)

### Fixed

- MCP calls to `status`, `enablement`, `enable` and `disable` were dropped
  from usage records; the recorded tool and action names now come from the
  tools the server registers. (PL-2223)
- Tests no longer write logs or usage records into the developer's real
  `~/.punt-labs/ethos`. A process in a test run (a Go test binary, or one with
  `ETHOS_UNDER_TEST=1`) writes diagnostics only into a home inside the temp
  directory, and CI fails any test job that leaves ethos state in the
  runner's home. (PL-2221)
- Tests can no longer reach the real checkout when TMPDIR is inside it: test
  runs make the temp directory a git ceiling. A test run had written an
  "ethos off" marker into a developer checkout this way. (PL-2233)

## [5.4.1] - 2026-12-15

### Fixed

- Release builds no longer time out running the full test suite. The v5.4.0
  tag was never published for that reason; 5.4.1 carries all of its changes.

## [5.4.0] - 2026-12-15

### Added

- Enable or disable Ethos for one checkout (the default) or share enablement
  with the project using `--scope project`. CLI and MCP report the effective
  state; project opt-out also applies to hooks and MCP tools.

### Changed

- Claude SessionStart no longer generates, installs, or prunes tracked
  agent definitions. Run `ethos enable --scope project --refresh` to reconcile them and
  update the repository's pinned guides.
- Ignore Claude's personal instructions and import/settings lock files.
- `ethos enable` allows the Ethos CLI, MCP tools, and skills without adding
  approval prompts. Enable and disable remove old Ethos ask rules without
  changing other tools' permissions or any deny rules.
- Enable restores integration files if a step fails and writes the enabled
  marker last. The installer no longer enables or seeds the invoking repo;
  updated Git shims pass through when the binary is absent.

### Fixed

- The seeded `code-reviewer` agent no longer reviews only unstaged
  `git diff` output. It covers unstaged, staged, and untracked files during
  development, diffs the branch against its base before a pull request, and
  states the exact scope it inspected before reporting no findings.
- The three seeded review agents (`code-reviewer`, `silent-failure-hunter`,
  `invariant-completeness-reviewer`) use `model: inherit` instead of
  `model: opus`, so they run on the session's model.
- The seeded review agents pass markdownlint and are no longer excluded
  from the repository's Markdown lint.
- The setup guide's troubleshooting entry for failing seal and trailer hook
  checks (including hook currency) now says to run
  `ethos enable --scope project` in the affected checkout and rerun
  `ethos doctor`. It no longer implies an automatic repair: SessionStart
  and the storage upgrade skip hooks in a shared or tracked
  `core.hooksPath`, hooks symlinked into the work tree, and malformed
  hooks. Existing repositories get the corrected guide with
  `ethos enable --scope project --refresh`.

## [5.3.2] - 2026-11-27

### Added

- Handoff snapshot sidecars can select isolation by OS. A policy can opt
  into live verification on macOS while retaining snapshot reuse on Linux.
  Before a live-verified gate can run, an operator must approve the selected
  policy with `ethos handoff approve-live <slug>` (add `--agent <handle>`
  for policies selected by an agent or its role).
  ([#724](https://github.com/punt-labs/ethos/pull/724))

### Fixed

- macOS handoff gates accept the Homebrew roots `/opt/homebrew`,
  `/usr/local/Homebrew`, `/usr/local/Cellar`, and `/usr/local/opt`, plus
  the exact path `/usr/local/bin/brew`, on both amd64 and arm64. Darwin
  snapshots now have five seconds to verify system inputs.
  ([#723](https://github.com/punt-labs/ethos/pull/723))

## [5.3.1] - 2026-11-27

v5.3.0 was tagged but never published. This release includes its changes
and the fixes below.

### Added

- Declared Linux handoff gates run automatically in verified worktree
  snapshots. Stops reuse a verdict only when its key and proof match, and
  concurrent stops for the same key share one run. If a configured gate
  cannot prove isolation, a required gate blocks the initial stop and an
  advisory gate shows a notice; both name the project gate to run instead.
  Unconfigured stops remain quiet. (#707)
- Linux profiles can run native prehydration before the gate, such as an
  offline dependency install from a pinned runtime. (#710)
- Linux snapshots support refreshed, read-only policy data, such as a
  Govulncheck database. If the data is missing or stale, the deferral names
  the `ethos handoff refresh-data` command to run in the checked checkout.
  (#713)
- Linux handoff snapshots support `scratch.files` and defer without caching
  when overlay events or the final overlay contents show undeclared changes.
  (#714)
- Ethos runs its existing handoff `make check` in a Linux amd64 snapshot
  with a pinned offline runtime. (#698)
- macOS runs supported handoff gates in private, verified snapshots.
  Projects can also opt into `live-verified` gates with explicit operator
  approval through `ethos handoff approve-live <slug>`; operators can revoke
  approval with `ethos handoff revoke-live <slug>`. Live verification detects
  changes rather than preventing writes. It retains a verdict only when the
  opening and closing proofs agree and neither watcher detects a change.
  Darwin gates that declare `scratch.seed`, `scratch.files`, `prehydrate`,
  or `data` still defer and name the project command to run. (#711)

### Changed

- Parallel system-input hashing and a bounded Linuxbrew file-digest memo
  reduce handoff proof time. Reused verdicts still require a matching proof.
  (#715)

### Fixed

- Release CI enables and verifies unprivileged sandbox mounts before
  running Linux handoff tests, using the same setup as Test CI. (#721)
- On macOS, live-verified handoff checks report the reason when the initial
  or final checkout key cannot be verified, instead of a generic deferral.
  (#719)
- Linux snapshot gates accept the declared Linuxbrew and TeX system roots.
  (#709)
- Snapshot cleanup removes read-only scratch directories, recovers stale
  scratch left by a prior run, and reports cleanup errors. (#716)
- Linux snapshots expose `/dev/stdin`, `/dev/stdout`, and `/dev/stderr`.
  (#717)
- Linux snapshots get a private, writable `/var/tmp` per launch, and set
  `USER` and `LOGNAME` from the synthetic sandbox passwd entry unless the
  profile supplies them. (#718)
- Verifier writes accept macOS checkout path aliases such as `/var` without
  allowing symlinks to redirect writes outside the declared paths.
- `ethos doctor` no longer reports a project check set
  (`.punt-labs/ethos/checks/<slug>.yaml`) as an unclassified file.
- Agent generation no longer prints an "unsupported edge" line for each
  `collaborates_with` or `delegates_to` edge of a team. Both types are valid;
  they are not rendered into agent files.
- OpenCode Nightly uses the Punt Kit release and playbook that support
  `punt release run`.

## [5.3.0] - 2026-11-27

Tagged but not published. See [5.3.1] for the changes.

## [5.2.4] - 2026-11-26

### Fixed

- Subagent handoff no longer runs storage repair before checks, which could
  rewrite a consumer's tracked `.gitignore`.

## [5.2.3] - 2026-11-25

### Added

- Opt-in Git test hooks, selectable testing tiers, and a quarantine inventory
  with owner and expiry checks. See [TESTING.md](TESTING.md).
- Release-candidate smoke now validates the plugin manifest (`claude plugin validate`),
  exercises the installed binary over MCP stdio (`ethos serve`) and release-critical
  plugin hooks, and runs the behavioral suite against the staged `ETHOS_BINARY`
  on tag pushes (PL-1582).
- Published-artifact smoke now exercises the marketplace plugin install
  (`ethos@punt-labs`) alongside CLI, MCP, and hooks, and delivers a verified Biff
  wall alert on failure with a `force-published-failure` drill input (PL-1592).

### Changed

- Subagent handoff reuses verified results for explicitly declared Linux
  snapshot checks and coalesces concurrent requests for the same inputs.
  Other handoff checks defer visibly and name the project command to run.
- Development Git hooks test the staged index or pushed commit in isolated
  worktrees. Pre-commit includes reverse dependents of affected packages.
- The Go unit and subprocess selectors split mixed packages, and CI runs an
  audit redaction race check separately from its latency measurement.
- Subagent handoff resolves repeated audited edit paths only once per
  attribution class, reducing stop latency in long editing sessions.
- Warm audit-log appends validate a bounded tail when no session audit history
  has been published. Full reads and pre-commit sealing still verify all
  history (DES-087).

### Fixed

- Nightly write-set checks detect changed ignored files outside Ethos runtime
  paths. Nightly failure and cancellation notifications do not replace a
  newer Nightly alert already on the Biff wall.
- The Nightly behavioral judge requests a schema-constrained verdict and
  rejects ambiguous, refused, or truncated responses.
- The Nightly reviewer check distinguishes code examples in reports from
  prohibited file changes.

## [5.2.2] - 2026-11-24

### Changed

- Hook diagnostic logs identify the project, hook, tool, session, and agent
  when available, and record each edit, commit, and handoff check's duration
  and outcome.

- Release CI installs each staged binary and verifies its version and an
  identity create/get round trip before publishing. It repeats the smoke test
  through the public GitHub Release installer path and checks the installed
  binary against the candidate's SHA-256.

- Nightly runs the repaired behavioral suite only on upstream main, fails
  on missing prerequisites, and sends Biff alerts for failed or cancelled
  behavioral jobs. A manual dispatch can deliberately fail to drill alert
  delivery without calling Claude.

## [5.2.1] - 2026-11-23

### Security

- Clear 10 open Dependabot alerts (3 high): `google.golang.org/grpc`
  1.80.0 → 1.83.2 (GHSA-2v4p-qf9q-27wj, GHSA-vp52-pcj8-j9qc,
  GHSA-hrxh-6v49-42gf, GHSA-qc2q-p7wx-3px3), the `go.opentelemetry.io/otel`
  modules 1.43.0 → 1.47.0 (GHSA-q7gw-24fr-5p69, GHSA-8wmf-6v46-5gfg), and
  `golang.org/x/net` 0.53.0 → 0.59.0 (GHSA-5cv4-jp36-h3mw).

### Fixed

- Pre-commit audit sealing avoids redundant path checks and uses a five-second
  cooperative budget for local archival. A busy stream is not waited on;
  unfinished live data stays private and later seals resume both live
  redaction and historical verification (PL-1417).

- Generated agent edit hooks use a bounded POSIX shell reader instead of
  Bash, so checks run on NixOS and retain payloads when stdin stays open,
  including under macOS Bash 3.2. Ethos receives a fresh pipe rather than
  Claude Code's inherited stdin; a reader file-size limit bounds temporary
  storage where supported. The spool is unlinked before reading, so abrupt
  termination cannot leave edit payloads in a named file; watchdogs and file
  descriptors are cleaned up. A storage-free Go timer replaces shell sleepers,
  preventing watchdog startup races and orphaned sleep processes while the
  inherited stdin reader remains entirely in the shell. A capability probe
  selects a bounded legacy shell timer when an older Ethos is on PATH.

- Cancelling a generated agent edit hook now stops the edit checks it
  started. The hook shell runs `ethos hook post-edit` in the background and
  stops it from its exit trap; post-edit stops its checks' process groups when
  it is signalled or its hook shell dies, instead of letting them run to their
  ten-second timeout. Regenerate agent files to pick up the hook change.

- Quote the seeded review agents' descriptions so YAML-significant punctuation
  cannot invalidate their frontmatter (PL-1385). Strict YAML regression coverage
  checks every deployed review agent.

## [5.2.0] - 2026-11-23

### Changed

- SubagentStop skips handoff checks, `files: all` included, when the agent
  made no Write/Edit call and the checkout is unchanged since SubagentStart.
  A read-only stop in a repository with a `make check` handoff gate no longer
  waits for the full gate; Bash edits still run it.

- The baseline-ops skill no longer tells sub-agents to run `make check`
  after every edit. Edit checks run automatically (DES-085); the full gate
  runs once at handoff or commit.

### Added

- Private shared diagnostic logging for CLI, hooks, MCP tools and the UI, with
  redaction and multi-process-safe rotation in `~/.punt-labs/ethos/logs/ethos.log`.
  Repair diagnostics now use this sink; existing `repair.log` files are left
  untouched. Audit and session streams remain separate.
- Private, local-only usage records in `~/.punt-labs/ethos/telemetry.db`, with
  typed metadata schemas and 90-day retention. Nothing is exported. Either
  `ETHOS_TELEMETRY=off` or `PUNT_TELEMETRY=off` disables capture.

- Check-set adapters for make, go, uv and npm build literal argv and probe
  project markers in the check cwd. Adapter policies round-trip without
  rewriting `run`; make variables never receive edited paths or expand dollars.
  Published schema validation covers adapter shapes and effective placeholders.

- Ethos dogfoods `go-default`: advisory file/package checks on edits, blocking
  staged Go formatting at commit, and the full `make check` gate at handoff
  with a 30-minute budget.

- Configured commit checks run after seal and provenance verification, using
  the actual staged index and blocking by default. SubagentStop runs configured
  handoff checks after roster leave, with recursion-safe block feedback. Both
  stages preserve unconfigured behavior and honor `~/.punt-hooks-kill`.

### Fixed

- Handoff rename inference bounds untracked discovery to 512 paths and 64 KiB,
  with one-second Git enumeration, intent-to-add and diff budgets. Exhaustion
  skips inference with advisory feedback instead of delaying handoff.
- Handoff rename attribution accepts only exact-content renames, not Git
  similarity alone. Modified or unrelated similar targets are skipped with
  advice; vanished paths do not trigger a broader dirty-tree fallback.
- Handoff glob checks follow an agent's vanished Write/Edit paths to Git rename
  targets in the same checkout, including untracked `mv` destinations and staged
  `git mv` renames. Discovery uses a private index, excludes other agents' known
  paths, and leaves the real index unchanged. Temporary indexes stay under the
  canonical store's untracked local area and are removed on success and failure.
  Lookup errors are advisory;
  deletions and the existing dirty-tree fallback rules are unchanged.
- Generated agent post-edit hooks forward stdin over a fresh shell pipe on
  Linux (DES-029), preserve the kill switch, and fail open even if Ethos fails
  or is missing from PATH.
- Unconfigured handoffs do not block on audit or file-discovery failures;
  handoff policies found only in a linked worktree still apply.
- Vendor preview and apply refuse to overwrite a different project-only check
  set at the default canonical destination from a linked worktree. Both paths
  are reported; an explicit destination remains available through CLI and MCP.
- Linked checkouts resolve repository check policy from their own `checks:`
  reference and registry first, falling back to the canonical main checkout only
  when no local reference is selected. Edit checks use the edited checkout;
  handoff checks resolve each attributed root separately. Identity/role policy
  stays canonical, and vendor preview/apply and content validation use the same
  repository-policy selection.
- `ethos hook pre-commit` and `ethos hook subagent-stop` now honor
  `~/.punt-hooks-kill` before reading input or locating/repairing storage. Neither
  writes data, leaves the roster, changes the index or ignore files, seals audit
  data, verifies provenance, or runs checks. Pre-commit only reads the actual
  committing index: private `.punt-labs/local/` paths or a failed query refuse
  with exit 2 and index-only unstaging guidance that works without HEAD or after
  further edits; a safe index succeeds silently. SubagentStop
  returns success silently as before.
- Commit checks refuse matched partially staged files before running commands,
  even for advisory checks, and list every file with stage/stash guidance.
  Detection uses the actual committing index, including custom indexes and linked
  worktrees; unmatched paths and the no-check fast path are unaffected.

- The plugin's SubagentStop hook allows 1800 seconds, matching the handoff
  stage cap so the default 600-second watchdog does not interrupt the full gate.

- Handoff glob checks no longer fall back to other agents' dirty files in a
  shared main checkout. Dirty-tree fallback is limited to linked worktrees
  without another session agent's Write/Edit paths; `files: all` still runs
  when no files are attributed to the stopping agent. Vanished audited files
  retain root attribution through existing ancestors, so deleted parent
  directories neither abort handoff nor erase another agent's worktree use.
  Indeterminate roots disable fallback without blocking the stop.

- Edit-stage checks support layered project-defined check sets referenced by
  identities, roles and repo configuration, with glob scopes, literal argv,
  time budgets and explicit advisory or blocking feedback. Unconfigured repos
  retain advisory defaults; invalid policies fail open.

- Generated agents now use fast, advisory post-edit checks instead of running
  the full `make check` gate after every edit. Checks stay within the session's
  checkout or its linked worktrees, time out promptly, never block edits, and are skipped when
  `~/.punt-hooks-kill` exists.

- **`ethos --version` and `ethos --help` no longer prompt in an enabled repo
  (punt-kit DES-039).** `ethos enable` stops granting the `Bash(ethos -*)`
  ask rule, which matched every command starting with an option; the CLI ask
  tier is now one rule per unsafe verb. `ethos enable` and `ethos disable`
  both remove the old rule from a repo an earlier version enabled.

## [5.1.1] - 2026-11-15

### Fixed

- **An unclosed code fence in `CLAUDE.md` runs to the end of the file
  (PL-1087).** Claude Code's Markdown lexer treats a fence that never closes
  as code through EOF, so an `@`-import after it never loads. `ethos enable`
  now refuses such a host before writing the marker, the guide, the hooks, or
  any permission rule. An import above the open fence counts as present, so
  re-running `enable` is a no-op and `disable` removes it; `disable` leaves an
  inert copy below the fence alone instead of refusing. Fences now close only
  on a same-marker run at least as long as the opener, and a line such as
  ```` ```x``` ```` is an inline code span, not a fence.
- **Dead sessions are purged again (PL-1093).** The purge proved "every live
  audit line is sealed" by reading sealed chunks only from the pre-DES-079
  tracked directory, so it never saw what `ethos audit seal` writes and kept
  every dead session forever. It now reads the trace archive under the
  canonical store and the legacy directory, reads live files under the store
  even from a linked worktree, and probes a session written by another
  checkout against that checkout's own store. Anything it cannot verify is
  kept; nothing unsealed is deleted.
- **`ethos doctor` Storage is never a permanent WARN (PL-1094).** Ethos now
  performs every repair it knows instead of reporting it: it deletes a
  `.gitignore` line that hides the sessions record directory, and it seals a
  dead session's unsealed audit lines and then purges it. Conditions that
  need no action, such as pre-v4.21 missions fenced from lifecycle writes,
  read PASS and are counted ("layout v5; 23 legacy missions fenced, no action
  needed"). WARN remains only for what ethos must not change itself
  (permission denied, I/O errors, damaged data, hooks owned by other tools);
  each states its cause and what clears it. `ethos doctor` re-checks every
  open condition, so a WARN clears once its cause is gone.
  `ethos doctor --verbose` lists every recorded condition.

## [5.1.0] - 2026-11-14

### Added

- `ethos:optimize-team` skill — interviews a repo and composes the smallest
  team that covers what the repo dispatches, at the lowest per-session
  `.claude/agents` context cost. Ships through the plugin
  (`plugin/skills/optimize-team/`) so it resolves under the plugin namespace
  as `ethos:optimize-team` per `standards/plugins.md`, alongside the
  plugin-shipped `ethos:mission` and `ethos:create-from-project` skills. The
  skill is propose-then-ratify: it shows a context-budget estimate for the
  proposed roster and writes no YAML until the operator confirms (ethos-qffs,
  PL-319).
- `fable` accepted as a fourth role model alias (`model: fable`), so a role
  can target the top reviewer tier the optimize-team decision table assigns
  to its hardest-to-review work.

### Changed

- `ethos enable` now owns the repo-local Claude permission boundary. It broadly
  allows the production CLI, MCP server, and skill namespace while exact
  `permissions.ask` rules keep state-changing operations prompt-gated.
  `ethos disable` removes the same current values; neither command touches
  global settings or grants `ethos-dev` rules (PL-1036, punt-kit#471).
- Every ethos skill now ships through the plugin (`plugin/skills/<name>/`) and
  resolves under the plugin namespace, so the Claude Code picker shows them as
  `ethos:baseline-ops` and `ethos:gstack-*` with clear names and help text
  instead of bare `/baseline-ops` with license-boilerplate help. `baseline-ops`
  and the six gstack pipeline skills (`gstack-plan`, `gstack-design`,
  `gstack-debug`, `gstack-qa`, `gstack-review`, `gstack-ship`) moved off the
  seeded flat `~/.claude/skills/` namespace; generated agents reference them as
  `ethos:<skill>`, and an older binary's flat copies are retired on the next
  `ethos seed` (PL-532).

## [5.0.1] - 2026-11-10

### Changed

- `ethos doctor` runs the storage upgrade with no time budget, so one run
  finishes a conversion that other commands spread over many runs at 5 s a
  step. Every other command, hook and MCP call keeps the 5 s step and 30 s
  pass budgets. On a repository with a 5.4 MB live audit file the first
  `ethos doctor` took 43 s and stamped; the next took 2 s (ethos-2bu9).

## [5.0.0] - 2026-11-10

### Changed

- Ethos repairs its own storage (DES-084). Every CLI command, MCP call and
  git hook runs the storage upgrade before reading storage: a store in any
  layout since v3.11 is converted to the DES-079 layout, stamped, and the
  user hears at most one line (`ethos: upgraded storage (N items; see
  ~/.punt-labs/ethos/logs/repair.log)`). The user runs nothing. A repair
  that cannot finish is retried on the next run; a loss is recorded in the
  repair log, never fatal, and never blocks a command or a commit.
- Product messages state what ethos found or did. None tells the user to
  run a command or promises what a later run will do; a guard test keeps it
  that way.
- A mission contract loads by the rules its type carried when it was
  created, on any host: the archetypes ethos ships are the last layer of
  archetype resolution, so a closed report mission with no write set no
  longer fails validation where the repository and global trees never
  seeded that archetype.
- A legacy session audit file archives under its own date. An earlier
  import that gave the session an archive directory under another date no
  longer causes the file to be refused as a collision and left in the
  record tree.

### Removed

- `ethos repair`, `ethos audit quarantine`, `ethos audit migrate`,
  `ethos mission scrub`, `ethos mission migrate`, `ethos adr migrate`,
  `ethos session purge` and the hidden aliases `show`, `list`,
  `resolve-agent`, `iam`, `create`, `ext del`, `session create|delete|
  write-current|delete-current|roster` and `vendor --no-teams|--from`. The
  storage upgrade does their work automatically. Each removed command exits
  with git's usage error (`unknown command`). `identity get`,
  `hook commit-trailers`, `hook commit-message` and `audit seal` stay,
  hidden, because scripts and installed hook sections call them.
- Legacy layout readers and the dead code behind them.

## [4.22.1] - 2026-11-09

### Fixed

- The release workflow, and the behavioral and end-to-end CI jobs, now fetch
  full git history, so the shim old-binary tests in `plugin/hooks` run in the
  tag-triggered build instead of failing on a depth-1 clone. v4.22.0 was tagged
  but never published: its release job failed on those tests, so no GitHub
  release or binaries exist for it. 4.22.1 is the first release carrying the
  4.22.0 changes. A new test in `test/` fails any workflow job that runs the
  Go tests without `fetch-depth: 0`.

## [4.22.0] - 2026-11-09

### Added

- `ethos hook pre-commit` and `ethos hook commit-msg <file>` run the commit-time
  seal and trailer policy the git hook shims delegate to; `ethos doctor` gains a
  "Hook binary" row that FAILs an enabled repo whose binary predates them and
  WARNs when `~/.local/bin/ethos` and a different `ethos` on PATH both exist.
  `hook commit-msg` reports store failures itself, so an unusable bundle or
  policy no longer refuses the trailer step as the old `hook commit-message`
  did; a trailer that cannot be written still blocks.

- SessionStart now rewrites a stale ethos git hook section in an enabled repo
  and tells the session which hooks it refreshed or installed, so a release
  that changes the pre-commit seal takes effect without re-running
  `ethos enable`. A refresh failure, a partial refresh, a non-shell hook the
  seal could not be chained into, and a stale hook inside the work tree (via
  `core.hooksPath`, never rewritten) are told to the session instead of only
  logged, and a skipped refresh after a store failure is said too. One
  malformed hook no longer stops the check of the other. The automatic
  refresh never writes outside the repo's private hooks area: a shared
  `core.hooksPath` outside the repo and a hook symlinked into the work tree are
  left alone and reported, and a bundle or policy problem no longer skips the
  refresh.

### Changed

- The pre-commit and commit-msg git hooks are thin shims that call the binary, so a release changes seal and trailer policy without rewriting any installed hook; they exit 2 when the binary fails or prints anything on stdout, and a binary too old for them, including v4.8.0 and earlier that answer with help and exit 0, blocks the commit and names `make install`.
- Hook stdin is framed incrementally instead of re-validated after every read, and input past 64 MiB is refused with `ErrInputTooLarge`. The pre-tool-use hook denies an oversized payload instead of failing open.
- The audit-log hook waits the reader's 10s input timeout (was 1s) and reports a stdin read failure as the cause of the dropped entry.

### Fixed

- The hook wrappers keep a partial stdin payload under bash 3.2 (macOS
  `/bin/bash`), where a timed-out `read` discarded it, so a stalled payload is
  forwarded and its timeout logged. The capture logs its own failures (cat
  failing, no temp file) and removes its temp file when the hook is cancelled.
- The `ethos doctor` hook sandbox starts its timeout when the hook starts and
  gives its own `git init` a separate bound, so a short hook timeout no longer
  cancels the hook, or the setup, before it runs.
- `make tools` retries transient release-download errors (HTTP 5xx) on both the golangci-lint tarball and checksums fetches, bounds each attempt at two minutes (retries stop starting after five), and falls back to the GitHub API asset route when `releases/download` keeps failing, so a GitHub release-download outage no longer fails the required `verify make tools` job. Checksum verification is the same on either route.
- `ethos enable` refreshes the git hook sections of an already-enabled repo
  even when it then refuses to retire legacy ignore rules, so a repo with
  legacy data no longer keeps a stale hook that blocks every commit. A
  first-time enable that refuses installs no hooks.
- `ethos doctor` reports a stale seal hook section as FAIL instead of WARN,
  because the stale section can block commits, or WARN in a repo where ethos is
  not enabled and the hook passes through; a stale trailer section stays WARN.
- `ethos find missions --format paths` omits missions whose directory was purged or is not a directory and notes each on stderr, and fails on any other stat error; `json` and `table` still list them.
- `make docs` ignores the machine-local `.punt-labs/local/` tree, so worker prompts from a mission run on the host no longer fail `make check` at the markdown lint stage.
- `make` pins `GOTOOLCHAIN` to the `toolchain` line in `go.mod`, so `make lint` and `make test` run the Go that CI runs, even when the host's system Go is newer; golangci-lint v2.13.1 cannot read the export data (format version 5) a go1.27 standard library emits.

### Security

- oauthlib 4.0.0 -> 4.0.1 in the e2e harness lockfile (`tests/e2e/uv.lock`) clears GHSA-3jp2-3mrg-2vxc (Dependabot #61); the Go binary does not use oauthlib and is unaffected.

## [4.21.0] - 2026-11-07

### Added

- `ethos mission publish` snapshots complete selected blame records into the
  invoking checkout and its actual Git index. Immutable provenance manifests,
  `ethos provenance message` and `ethos provenance verify` preserve source
  associations through squash merges and fresh clones. The installed pre-commit
  hook verifies newly staged manifests against the committing index.
- `ethos mission export --full` explicitly exports retained mission prompts,
  reflections and event history, including unsealed tails. It reports missing
  expected history and excludes session audits, private overlays and agent
  scratch. Plain export remains contract plus final result; neither export stages
  files.
- `ethos repair` inventories and permanently deletes a bounded set of obsolete
  repository trace/runtime files after default-no terminal confirmation or
  explicit `--yes`. It preserves shared authority, credentials, current local
  data, current publications/exports and arbitrary files. It performs no backup,
  migration, authority backfill or Git-index changes. Windows supports inventory
  but refuses destructive repair.

### Changed

- Repository runtime data now belongs under the canonical shared store's
  `.punt-labs/local/ethos/`: live streams, retained archives, private identity
  overlays, locks, receipts, scratch and atomic staging. Linked worktrees retain
  their source deposits and publication/index effects without owning the only
  copy of local history.
- Default `record: blame` sealing retains trace locally without querying or
  changing the index. `record: full` adds publication copies according to each
  entry's captured consent; switching modes does not promote older private
  history. Invalid recording policy refuses repository operations instead of
  falling back to global storage.
- Mandatory reflection decisions and correction authority are shared records.
  Required events persist before acceptance; optional prose/archive failures do
  not revoke an accepted decision or block otherwise permitted lifecycle progress.
  Readers distinguish unavailable detail from an unsubmitted decision.
- Repository ADR commands use repository-owned records with repo-first reads,
  redaction and supported global fallback. Repository-local extension overlays
  use the canonical local tree; legacy siblings remain read-only and require
  explicit credential-preserving operator reconciliation.

### Fixed

- Commands and MCP requests retain one configuration/root snapshot through
  subordinate operations, including setup, team selection, agent generation,
  lifecycle sealing and content validation.
- Agent generation and doctor share deterministic output plans. Doctor reports
  exact generated/installed drift and misplaced runtime files; multiple roles
  for one identity no longer produce an impossible currency check.
- Git hooks create no discovery temporary files. Commit-message updates render
  trailers through Git and stage under the shared local root before atomic
  installation, preserving quoted body text and existing trailers without an
  append or cross-device copy fallback.
- Plugin release preparation handles quoted paths, and development restoration
  finds the correct pre-release snapshot after a squash merge.

## [4.20.4] - 2026-11-03

### Security

- Ethos no longer auto-approves tool calls. The PreToolUse hook answered
  `permissionDecision: "allow"` for every call it did not deny, and in Claude
  Code "allow" approves a call without asking, past the user's own permission
  checks, in every repo with ethos hooks installed (a Bash command Claude Code
  refused ran with the hooks on). A pass-through now carries no
  `permissionDecision`, so Claude Code's own rules decide. `deny` is unchanged:
  verifier allowlists and mission preconditions still refuse.

- The MCP server no longer answers a Claude Code call whose caller nobody
  declared. With the PreToolUse hook missing, disabled, killed
  (`~/.punt-hooks-kill`) or unable to declare a caller, `identity whoami`,
  `session roster`, `join`, `leave` and `iam` without a `session_id`, mission
  binding, and the `doctor` Human identity row fell back to the environment and
  the process tree, which the server shares with every session it outlives, and
  could answer with another session's identity and no error. They now return
  "Claude Code call arrived without _caller: the ethos PreToolUse hook did not
  declare the caller (is it installed, enabled, and not killed?)". An explicit
  `session_id` on `roster`, `join` and `leave` still works, and a client that is
  not Claude Code keeps the old chain.
- The PreToolUse hook denies a call to an ethos MCP tool when it cannot read or
  parse the payload or a step fails, naming the cause, instead of exiting with
  an error and no output (which let the call through with no caller declared).

### Fixed

- Closing or abandoning a mission over MCP returns an error result, not a
  warning in a successful one, when its session bindings could not be cleared
  (including a Claude Code call with no declared caller). The status change
  stands; the result says so, and that the closed mission may still stamp commit
  trailers.
- A hook that stalled or failed while reading its payload was indistinguishable
  from one given no input. `ReadInput` now returns an error wrapping
  `ErrInputTimeout` (with the bytes read) when the deadline fires, and an error
  for a read failure other than end of input, and treats only a complete JSON
  object as a whole payload. The hook wrappers append
  `ethos session-start: stdin read timed out after 10s (N bytes)` (with their
  own hook's name) to `hook-errors.log` when their own read times out.
- Hooks wait up to 10 seconds, as one overall deadline, for Claude Code's
  payload instead of one second with a tenth-of-that gap between chunks, so a
  writer that pauses mid-payload no longer truncates a large Edit.

- The MCP identity and session tools work under Claude Code. Claude Code gives
  MCP servers no `CLAUDE_PID`, so `identity whoami`, `session roster` and `iam`
  without a `session_id`, mission binding, and the `doctor` Human identity row
  failed with "cannot identify the calling session". The PreToolUse hook now
  declares the caller on every ethos MCP call (`_caller`: the payload's
  `session_id`, and its `agent_id` for a subagent or the leader's corroborated
  `CLAUDE_PID`), and the server resolves it from the exact roster participant,
  never from the environment. A subagent resolves to its own persona. See
  `docs/claude-code-mcp-identity.md`.
- MCP calls from a nested `claude -p` resolved the outer session. The nested
  session's MCP server inherited the outer `CLAUDE_PID`, corroborated it, and
  returned the outer roster with no error. The caller now comes from the hook
  payload's own `session_id`.
- Hook wrappers truncated payloads over 8 KiB. A writer that paused after its
  first 8 KiB left `read -r -t 1` with a partial line, and `hook-errors.log`
  filled with `invalid JSON input (8192 bytes)`; a multi-line payload was cut at
  its first newline. The wrappers still read stdin in bash and hand ethos a
  fresh pipe (DES-029: Go hung on the fd Claude Code's `/bin/sh` passes down,
  on Linux), but now read the whole payload, waiting up to 10 seconds.
- A subagent with no ethos persona (general-purpose, Explore) made every MCP
  call that resolves the caller fail with `invalid caller persona ""`. Per
  DES-007, `identity whoami` now answers that the caller has no ethos identity,
  naming its `agent_type` (or its `agent_id` when none was recorded); `iam`
  lets such a caller declare a persona; `doctor` reports it on the Human
  identity row. No other identity answers for it.

## [4.20.3] - 2026-11-03

### Fixed

- `ethos doctor` no longer fails "Orphaned agent files" for a hand-authored
  agent. Every agent file ethos writes (the SessionStart generator and the
  legacy-stub installer) now starts its frontmatter with the YAML comment
  `# generated by ethos — edit .punt-labs/ethos, not this file`. A
  `.claude/agents/<handle>.md` whose handle matches no identity and has no
  marker is not ethos's, so doctor passes and lists it as "not ethos-generated,
  ignored". With the marker it is a leftover for an identity since removed
  (for example by `ethos vendor --prune`), and doctor fails it as safe to
  delete. A handle that matches a known identity but is not on the active team
  still fails as stale. Files generated before this release carry no marker and
  read as hand-authored until the next SessionStart rewrites them; a leftover
  whose identity is already gone is not rewritten, so delete it once by hand.
  An agent with a source file in `.punt-labs/ethos/agents/` is never reported:
  the installer re-copies it every SessionStart. If doctor cannot stat that source
  file, it fails with the error instead of classifying the agent. The marker follows the file's
  line ending, so a CRLF stub is marked too.
- `ethos doctor` no longer fails "Identity directory" for a repo that has no
  `.punt-labs/ethos/identities/` of its own. Under layered resolution identities
  resolve from the global store, so doctor passes when the global identities
  directory exists and names it. Previously this passed only if the repo also
  held a repo-local team, which failed repos with only an `ethos.yaml` or only
  `missions/`. Under `resolution: repo-only` a missing repo identities
  directory still fails. The check now also fails an identities path that is
  not a directory, cannot be read, or holds no `*.yaml` file, and a global
  directory that cannot be read is named instead of blamed on the repo. Under
  layered resolution a fresh install, with no identities in the repo or the
  global store, is a WARN pointing at `ethos setup`, as for "Human identity";
  under repo-only it fails. Identities supplied by the active bundle satisfy
  the check in both modes.
- `ethos doctor` no longer reports an agent file as "safe to delete" when it
  cannot tell whether its identity exists. A stat error (for example EACCES on
  the identities directory) fails with the error. Under `resolution: repo-only`
  an identity that exists only in the global store reads "not vendored — run
  ethos vendor" instead of "no longer exists".
- `ethos doctor` has a new "Team members" check. Under layered resolution it
  fails, listing every member of the active team whose identity is in none of
  the repo, bundle, or global stores. Under `resolution: repo-only` it defers
  to "Repo-only completeness".

## [4.20.2] - 2026-11-03

### Fixed

- The recovery commands `ethos audit seal` and `ethos audit quarantine` print
  (`ethos audit quarantine <path>`, `git add -f <marker>`) now quote the path,
  so a checkout path with spaces or quotes can be copied into a shell as is.
- Under `resolution: repo-only`, a caller found in the global store no longer
  becomes someone else when the repo or the active bundle holds an identity with
  the same handle but another email or GitHub name than the global one (both
  set, and not equal).
  `whoami` and session start reported the local identity. They now fail with an
  error naming both files; rename one, or correct the field in one of them. A
  local copy that lacks a field, or spells an email in another case, is the
  same person and still resolves.
- The audit hook no longer loses the entry for a large tool call. A hook payload
  bigger than one pipe write, such as an Edit of a large file, was parsed after
  the first read and rejected as "invalid JSON input". The hook now keeps
  reading until the payload parses as one JSON value, or the pipe closes, or the
  timeout passes.
- Under `resolution: repo-only`, the caller lookup no longer hides damage. A repo
  identity file ethos cannot load now fails the lookup with the file named,
  instead of falling through to a match in the global store. A global store
  that fails for any reason but a missing file now reports that failure instead
  of the repo's miss.
- A damaged chunk, or an interrupted quarantine, in a session directory the repo
  gitignores no longer blocks every commit. Such a chunk is local only and
  cannot reach the tracked tree, so the seal skips that session, prints one line
  naming the chunk and `ethos audit quarantine <path>`, and seals the others.
  The seal skips only when the session directory is ignored and the index
  holds nothing under it; if any chunk there is tracked or staged, the same
  damage still blocks the commit.
- An audit notice that a line was rewritten no longer ends in a dangling
  "; it ". It did whenever a credential or address rewrite was the only rule
  that applied.
- `ethos audit seal` and `ethos audit quarantine` no longer print one notice per
  rewritten line. A commit that rewrote 130 lines printed 130 lines. Each run
  now prints one line per session for the rewritten lines and one for the loss
  markers, with the count and the distinct rules, never a value.
- `ethos audit quarantine` said "staged, commit to record" in a repo that
  gitignores the session, where nothing was staged. It now says "kept local
  (this repo gitignores it)" then, and keeps the old wording when it staged.
  The wording comes from what the index holds after the run, not from the
  ignore rules: a chunk tracked before the repo began to ignore its directory
  has its removal staged, and when changes are staged under the directory but
  the ignored marker is not, the line says so, with the `git add -f` to record
  it. When git cannot say, the line says the status
  is unknown.
- The quarantine notice `retired chunk NAME was withheld from the tracked tree`
  no longer prints in a repo that gitignores the session directory, where
  nothing was tracked. It says `retired chunk NAME kept local (this repo
  gitignores it); the original is in ...` there. It keeps the location of the
  original, so the notice is reworded, not dropped. Tracked repos see the old
  text.

## [4.20.1] - 2026-11-03

### Fixed

- In a repo that sets `resolution: repo-only` and vendors a team that does not
  include the person running ethos, `ethos doctor` no longer fails the Human
  identity check, and `whoami` and session start no longer fail to find the
  caller. The caller is a person, not repo data, so ethos now looks for them in
  `~/.punt-labs/ethos/identities` when the repo does not hold them, and doctor
  reports PASS with "resolved from the global store". A caller found in neither
  place still fails. Team and agent identities still resolve from the repo only.
- Commits are no longer blocked in a repo that gitignores
  `.punt-labs/ethos/sessions/` (biff, mcp-proxy and quarry do). The pre-commit
  audit seal and `ethos audit quarantine` now skip staging any path the repo
  ignores, print one note saying so, and keep the audit files locally. Before,
  `git add` refused the ignored path, the seal rolled back, and every commit
  failed. A failure of the ignore check itself is still an error.
- The setup guide no longer tells agents to run `ethos disable --purge`, a flag
  that does not exist. It now says what `ethos disable` does (it keeps the
  guide, config and audit data on disk) and what `--force` is for, and it
  describes the git hooks `ethos enable` chains. A test fails if the guide
  names an `ethos` command or flag the CLI does not define.

## [4.20.0] - 2026-11-03

### Security

- Clear 1 open Dependabot alert (high, GHSA-7hp6-4w63-5g45) by bumping the
  E2E harness pin `litellm[proxy]` 1.99.0 → 1.100.4 in `tests/e2e/pyproject.toml`
  and `tests/e2e/uv.lock` (E2E harness only; the Go binary is unaffected).

- **Mission records and audit lines are redacted before they reach disk
  (DES-080, ethos-3e3f).** Contracts, results, reflections, delegation
  records and prompts, the mission event log, `missions.jsonl`, plain
  `ethos mission export`, `ethos mission migrate`, the audit sentinel, the
  legacy-audit migration and quarantine markers now pass through one
  redactor: home and repository paths become `~` and `<repo>`, email
  addresses become `[redacted-email]`, and credentials (GitHub, Anthropic,
  OpenAI, Stripe, Slack, GitLab, Google, npm, Hugging Face and AWS keys,
  JWTs, `Bearer` and `Basic` headers, PEM and PGP private-key blocks, URL
  passwords, and values of secret-named keys) become `[redacted-secret]`.
  Previously only audit lines and the delegation prompt were redacted,
  for paths and addresses only. Fields ethos enforces (tool grants, write
  set, extraction targets, precondition paths) get the path pass only.
  Every mission writer refuses the write when it cannot redact; the audit
  hook drops the tool input instead of blocking the tool call. Matching is
  by name and over-redacts some ordinary text, such as `max_tokens=4096`.
  Identity files are unchanged: an identity's email is its beadle binding.
  Already-sealed chunks are not rewritten.
- Clear 3 open Dependabot alerts (1 high, 2 low) by bumping
  `tests/e2e/uv.lock`: filelock 3.32.3 → 4.2.4 (E2E harness only; the Go
  binary is unaffected).

### Removed

- The stray `.punt-labs/ethos/ethos.yaml` in this repository. No code read
  or wrote it.

### Fixed

- With the opt-in `ethos serve --opencode-session-metadata`, native OpenCode
  MCP `whoami`, implicit roster lookup, and `iam` use
  request-local `ai.opencode/sessionID` metadata and the exact registered
  participant instead of the server's process identity. Missing or invalid
  caller bindings fail visibly; `iam` cannot recreate a removed participant
  or target a different caller. Default MCP behavior ignores that metadata,
  preserving existing consumers. Missing-participant recovery recommends
  joining the existing roster rather than overwriting it with creation.
  Explicit roster setup is required; mission and fork
  traceability are not changed.

- **`.claude/settings.json` conforms to `punt-kit/standards/permissions.md`.**
  `Bash(bash:*)` and `Bash(sed:*)` were allowed; the standard forbids both
  by name (§3). `Bash(bash:*)` nullified every network deny rule, because
  `bash -c "curl ..."` satisfies the allow list while `Bash(curl:*)` is
  denied; `Bash(sed:*)` nullified `Edit(.env)` and `Edit(.envrc)` by
  editing in place. A bare `"Bash"` entry subsumed the whole per-command
  allow list, so removing the other two would have changed nothing on its
  own — it is gone, and the enumerated commands now govern. `Bash(vox:*)`
  is retained as its own live entry, no longer a dead subset of the bare
  entry: it is the sole grant authorizing the CLI fallback commands
  (`vox say`, `vox music`, etc.) that `.punt-labs/vox/CLAUDE.md` documents
  for a plugin-less agent and the stop-hook continuation path. The five
  missing plugin MCP wildcards (`beadle_email`, `dungeon_grimoire`,
  `lux_lux`, `vox_mic`, `z-spec_zspec`) are added, satisfying §3's "all
  Punt Labs plugin MCP servers, or none". Required Bash, MCP, and deny
  sets are now complete and no dead `Write(path)`-style rule remains.

  `.bin/health/claude-permissions.py` reports this repo as `2 missing`
  after the change: its `REQUIRED_BASH` set (lines 75, 88) lists
  `Bash(bash:*)` and `Bash(sed:*)` as *required*, contradicting the
  standard it checks against. The standard governs; the checker is stale
  and is fixed separately in the workspace repo.
- **Z-spec tool reports no longer dirty the working tree, at any
  directory depth.** The `zspec` MCP tools write their results beside the
  spec they ran on (`<stem>.fuzz.json`, `<stem>.report.json`, and the
  partition/audit equivalents), and `.gitignore` covered only
  `docs/*.fuzz`, so each `check` or `test` run left untracked files
  behind and the first `git add -A` would commit a one-machine,
  one-moment result that goes stale the moment the `.tex` changes.
  `make check` re-runs `fuzz` over every spec, which is the gate that
  actually holds. Every `docs/` artifact pattern is now `docs/**/*.ext`
  rather than `docs/*.ext`: a bare `*` does not cross `/`, while the
  `fuzz-check` gate detects specs with `find docs -name '*.tex'` at any
  nesting depth, so the single-level patterns would have left a nested
  spec's artifacts untracked — including the pre-existing `.mf`, `.sty`,
  `.fuzz`, and `.pdf` rules, which are widened with them.
- **Write-set enforcement no longer admits an absolute path under a
  relative entry.** Path canonicalization preserves the absolute/relative
  distinction end to end — `splitSegments` carries an absoluteness flag
  computed before the empty-segment filter, `CanonicalPath("/docs/x.md")`
  differs from `CanonicalPath("docs/x.md")`, and containment requires the
  two sides to agree — so the PreToolUse allowlist refuses `/docs/x.md`
  against `docs/**` instead of treating them as the same file
  (ethos-vaib). The verifier's own absolute contract-path allowlist entry
  keeps matching. Implemented against `docs/spec-writeset-admission.tex`.
- **`Store.Update` refuses terminal missions.** The one mutating
  operation without a terminal-state guard could rewrite a closed or
  abandoned contract's status back to open; it now refuses with the same
  error shape as its siblings, and a forged caller-side status cannot
  resurrect a mission (ethos-fhns). The remaining sibling gap — Update
  forging open→closed past Close's result gate — is tracked as
  ethos-w1ii.
- **`ethos mission lint` no longer flags files a glob write-set entry
  covers.** The inputs-coverage heuristic compared entries as literal
  strings behind a trailing-slash guard, so `docs/**` never covered
  anything; it now uses the same path-semantic containment primitive as
  write-set admission (ethos-8ady).
- **A verifier spawn that loses its MISSION_ID is loud now.** The
  SubagentStart gate's empty-MISSION_ID skip emits a one-line diagnostic
  when the spawn handle is an open mission's evaluator, naming the two
  enforcement mechanisms left inactive and the three indistinguishable
  causes; a store fault during the check degrades to an explicit
  "cannot determine" variant, never to silence. The diagnostic is
  delivered where it can be seen — the hook's `systemMessage` and the
  spawn's own context, not just stderr (which the hook scripts redirect
  into `hook-errors.log`). Gating behavior is unchanged per
  ethos-yf6n's triage. Implemented against `docs/spec-hook-gates.tex`
  and verified live through a real subagent spawn.

### Added

- **`ethos doctor` reports files ethos does not recognize under
  `.punt-labs/ethos/` and `.punt-labs/local/ethos/`** (DES-079 slice 1,
  bead `ethos-g3g3`). A new package, `internal/layout`, holds one ordered
  table mapping every path ethos writes inside a repository to its class
  (source and configuration, blame tier, trace tier, never tracked). A
  test runs every in-tree writer it knows of and fails when one creates a
  path no entry matches, and a test fails when two entries of different
  classes can match one path. The new check warns and lists
  up to 10 unrecognized files; files in other tools' directories under
  `.punt-labs/` are not checked. Exported mission records placed under
  `.punt-labs/ethos/` with `ethos mission export --dir` are recognized.
  The check scans the working tree it runs in (a git worktree's own
  files), reports any symlink on the way to either directory as not
  scanned, names a `core.hooksPath` directory under `.punt-labs/` and the
  class (or none) of each hook file in it, and says when it could not
  scan.

- **`ethos mission scrub`** rewrites the tracked mission records of a
  repository written by an earlier ethos through the redactor. It is a
  dry run by default and lists the files that would change; `--apply`
  rewrites them. It continues past a file it cannot process, exits
  non-zero if any failed, and exits 2 outside a repository. Sealed chunks
  and legacy `log.jsonl` and `audit.jsonl` files are not touched.
- **Design for native OpenCode integration (DES-078,
  `docs/design-opencode-plugin.md`).** Design only, no implementation.
  It maps the formal model in `docs/spec-opencode-integration.tex` onto an
  OpenCode V2 Effect plugin that shells out to the `ethos` binary, with
  OpenCode and Claude Code as equal harnesses:
  - `ethos enable` prompts for the harness(es) to enable when none is
    named on an interactive terminal, with `claude` and `opencode` both
    preselected.
  - `ethos enable claude`, `ethos enable opencode`, and
    `ethos enable claude opencode` skip the prompt.
  - With no harness named and no terminal, it exits with a usage error.
    `ethos disable` mirrors this.
  - Sessions register lazily through a create-if-absent `session ensure`.
    Lineage is recorded once and never changed.
  - Fork claim propagation (`claim-forked`, `Roster.ParentSession`) uses
    the same Go code for both harnesses, and Claude Code's own `/fork`
    handling is in the same implementation stage.
  - Lineage and last-seen live in per-session sidecar files that a
    roster rewrite cannot erase; `ethos session purge` checks last-seen
    first and never purges a session with a live participant; a
    `session.deleted` handler ends OpenCode sessions.
  - `claim-forked` keeps a durable pending record for the life of the
    fork claim, closes only fork-propagated delegations (never Tier B
    dispatch delegations), and every delegation-skeleton close is a
    compare-and-set on verdict `open`.
- **Model-checked session and fork-claim lifecycle
  (`docs/spec-opencode-lifecycle.tex`).** A Z specification of the
  roster, lineage, purge, delete, and `claim-forked` state machines,
  checked with ProB. Ten invariants (lineage stable, acyclic, no live
  session purged, no orphan open skeleton, reconcile on exit, sweep
  complete, no foreign abort, no verdict overwrite, live spared, no live
  fork aborted) hold under seventeen amendments; the ledger records
  seventeen counterexamples found against the earlier prose design (the
  last two were found in PR review: a resumed claim that exits "do not
  retry" with its skeleton open, and a live fork skeleton aborted after
  a crash and a Tier B dispatch), and every invariant is
  checked as a negated goal with mutants killed, except where the spec
  records a surviving mutant as unverified defensive code or hygiene. Some
  rows are
  bounded rather than exhaustive; the spec states which.
- **Third-party notice for the imported output styles.**
  `.claude/output-styles/NOTICE.md` reproduces the MIT copyright and
  permission notice of
  [smixs/awesome-claude-output-styles](https://github.com/smixs/awesome-claude-output-styles),
  from which six of the seven tracked styles are copied, and records which
  file came from where. The repo-root `LICENSE` names only Punt Labs and
  does not displace that notice. `machine.md` is original work.
- **Seven Claude Code output styles are tracked at
  `.claude/output-styles/`.** `caveman`, `executive`, `machine`,
  `no-ai-slop`, `plain-english`, `smart-brevity`, and `unslop` now travel
  with a clone instead of existing only on the machine that wrote them, so
  a contributor selecting one gets the same definition everyone else has.
  They sit under `.claude/`, which `.markdownlint-cli2.jsonc` ignores, so
  they are not markdown-linted — the same treatment as the generated agent
  files.
- **Three new Z specifications extend formal coverage to the subsystems
  producing the current bug queue.** `docs/spec-writeset-admission.tex`
  models path canonicalization and write-set admission and reproduces
  ethos-vaib (leading-slash loss admits `/docs/x.md` under `docs/**`) and
  ethos-8ady (the lint coverage heuristic's `HasSuffix(w, "/")`
  short-circuit) as ProB counter-examples, with the corrected semantics
  model-checked clean and certified complete.
  `docs/spec-audit-durability.tex` models audit-line durability across
  checkouts, worktrees, and sessions; ProB reaches the ethos-015a loss
  state in one step under the current design, and of three candidate
  fixes only a per-machine spool (bead ethos-ss2x) satisfies the safety
  property unconditionally — the spec's verdict section is the formal
  input to that bead. `docs/spec-hook-gates.tex` models the composed
  SubagentStart verifier gate and PreToolUse write gate; the
  silent-disabled state is reachable under today's mute empty-MISSION_ID
  skip and unreachable under a loud-skip variant that changes
  diagnostics only (per ethos-yf6n's triage).
- **`make check` now type-checks Z specifications.** A `fuzz-check`
  target detects Z specs by content (`usepackage{fuzz}`), runs fuzz on
  each, hard-fails in CI when fuzz is absent, and skips loudly (one
  line) on local machines without it. CI installs fuzz from
  punt-labs/z-spec v0.20.5 (ethos-cy70).

### Docs

- **`DESIGN.md` gains DES-079, DES-080 and DES-081; `prfaq.tex` is revised
  to v3.4.** DES-079 (decided) defines what ethos puts in git: a blame
  tier tracked by default and a trace tier kept machine-local unless a
  repository opts in. DES-080 (decided) extends redaction to every
  mission-record and audit writer. DES-081 (proposed) records the ethos 2.0
  storage direction. The PR/FAQ now states what is committed today and
  marks the rest as in progress. This entry changes documents only; the
  implementing pull requests (`ethos-3e3f`, `ethos-g3g3`, `ethos-yjh0`)
  add their own entries when they merge.

### Changed

- **Every temporary file and staging directory ethos creates inside a
  repository now has `.ethos-tmp` in its name** (DES-079). A crash of an
  earlier version can have left a temporary file under its old name:
  `*.tmp`, `*.jsonl.tmp`, `.<id>.migrate-*/` under
  `.punt-labs/ethos/missions/`, `.CLAUDE.md.tmp*` or `.CLAUDE.md.*` (or
  `.<target>.tmp*` beside the target when `CLAUDE.md` is a symlink),
  `.ETHOS-SETUP.md.*`, `..vendored-manifest.*`, `.gitignore.*`, or
  `.pre-commit.*` and `.commit-msg.*` in the hooks directory. Any of these
  can be deleted. `ethos doctor` lists the ones under `.punt-labs/ethos/`
  and `.punt-labs/local/ethos/` as unrecognized (old `*.tmp` files and
  the `.punt-labs/ethos/.CLAUDE.md.*`, `.ETHOS-SETUP.md.*` and
  `..vendored-manifest.*` leftovers of the guide deposit), except an old
  `.<id>.migrate-*/` staging directory, which is classified never-tracked
  and not listed; it does not see the ones elsewhere in the repository.
  The audit sweep still recognizes and removes old `*.jsonl.tmp` chunks.
- **`ethos mission export` without `--dir` writes to
  `.punt-labs/ethos/missions/` under the repository root**, not under the
  current directory. Outside a repository it fails and says why.
- **`ethos doctor` warns when it could not verify the git hooks directory
  with git** (git missing or failing, or the repository root not being
  git's top level), because `core.hooksPath` is then ignored, and shows
  git's own error. It skips a nested git working tree under
  `.punt-labs/ethos/`, such as an old team-registry submodule, and reports
  it as not scanned.
- **`ethos enable` requires git to install hooks.** Without git, or when
  git cannot verify the hooks directory (a repository root that is a
  subdirectory of another repository, a stale linked worktree, a moved
  submodule), it refuses before writing anything. **`ethos disable`
  refuses an unverified hooks directory** and names the fix; with
  `--force` it removes the import and marker and reports that hook
  sections may remain under `core.hooksPath`.
- **`ethos doctor` under an unverified hooks directory:** the
  hook-presence check fails in an enabled repository and warns in a
  dormant one ("cannot verify hooks"), the hook-currency check warns, and
  the advice matches the cause (install git, fix `safe.directory`, or run
  from the repository's top level).
- **Finding the repository asks git.** With git installed, ethos uses
  `git rev-parse` (in the C locale, with `GIT_DIR` and `GIT_WORK_TREE`
  cleared, and honoring `GIT_CEILING_DIRECTORIES`) to find the working
  tree and the store, and refuses a `.git` git does not accept rather
  than skipping it as git does; with
  git missing, too old or not working it applies strict `.git` rules
  (and never reads a non-file `.git`, so a FIFO no longer hangs it). Git's
  "not a git repository" means not in a repository when no `.git` git
  rejected lies on the path; any other git
  failure, or a refused `ETHOS_REPO_ROOT`, makes `ethos doctor` fail a
  "Repository store" row, the MCP server run only its read methods, the
  session hooks say why the persona is missing, the audit hook skip the
  entry and say so, and other commands refuse instead of silently using
  the global store. Every command is classified; those that touch only
  global stores (session roster commands, `iam`, `adr list`/`show`/
  `settle`) still run, while `whoami`, `session start` and `adr create`
  refuse. `ethos serve` picks up a repaired repository without a
  restart. `ethos setup` checks all of this, and that the bundle it will
  use exists ("no bundles installed; run `ethos seed` first"), before
  writing anything; `ethos seed` warns on a malformed repository config.
  A linked worktree of a bare repository keeps its store at its own top
  level. Without git, ethos refuses a start inside a git directory or a
  bare repository and stops searching at a filesystem boundary.
- **While the store cannot be located, `pre-tool-use` denies
  mission-bound tool calls and every `Agent` spawn**, and the message says
  how to fix it: repair or remove the `.git` named, or set
  `ETHOS_REPO_ROOT`.
- **Every git command the `ethos` binary runs has a time limit**: 10
  seconds in general, 2 seconds for the session-start working context,
  and 5 minutes for a team-bundle clone. A git that fails or does
  not answer is reported as an error naming the command and directory,
  never read as "no repository", "no remote" or an empty identity.
  Identity resolution fails instead of falling back to `$USER`; session
  start tells the session why and records the repository as unresolved;
  the pre-commit audit seal blocks the commit and leaves the tree
  unchanged. The `pre-commit` and `commit-msg` hook scripts exit 1 with
  git's error when `git rev-parse` or `git interpret-trailers` fails,
  instead of skipping the seal or the trailers; a warning git prints on
  success no longer stops the seal.
- **A command that needs the repository store exits 2 (was 1) when the
  store cannot be located**, and also when `.punt-labs/ethos` exists but
  cannot be read (a dangling symlink, a file, no permission), instead of
  writing to the global store. The repository is located once per
  command.
- **A dangling or looping `.git` symlink, a dangling `.punt-labs` or
  `.punt-labs/ethos` symlink, and a dangling `.punt-labs/ethos.yaml` are
  errors**, reported by every command and hook, instead of reading as
  "not a repository", and so is any `.git` git does not accept (an
  empty or missing `HEAD`, missing `objects`, an unreadable entry, a
  FIFO), including from a working directory reached through a symlink:
  ethos refuses instead of answering from the global store or an
  enclosing repository. A
  malformed or dangling `ethos.yaml` no longer stops the hooks,
  `ethos doctor` or `ethos serve`; they report it, as they do an
  unusable `active_bundle`, `repo-only` policy or unknown `resolution:`
  value. While the configuration or the store cannot be used, no hook
  answers a persona and `ethos serve` refuses its guarded writes and
  identity answers (and, for an unusable bundle or policy, its guarded
  reads). An unusable bundle or policy also makes every store command
  except `team activate`, `team deactivate` and `team add-bundle` exit
  1; `team activate` refuses a global bundle under `repo-only`, and
  otherwise records the bundle without assigning the leadership roles.
  In an enabled repository, `pre-commit` and
  `commit-msg` block the commit when `ethos` is not installed, the
  `.punt-labs/ethos` path is broken, or the `enabled` marker is not a
  regular file; `ethos enable` refuses such a marker. Git tracing set in
  the environment or in git configuration no longer makes ethos fail.
  An unreadable git configuration file is reported instead of treated as
  "not set". `ethos team add-bundle` names every unreadable global or
  XDG git configuration before cloning, refuses an unreadable system
  configuration, and before contacting the remote refuses a non-empty
  `--global` destination, a submodule path already in the index, a
  submodule path that is a symlink, one that exists and is not a git
  repository by git's own test, and one whose `.git` belongs to the
  superproject or one of its worktrees (any other existing clone there
  is left to
  `git submodule add`). On
  Unix, `ethos team add-bundle` no longer overrides your ssh command,
  shows git's clone progress, runs its clone with no terminal so an ssh
  or credential prompt fails
  at once instead of waiting, and Ctrl-C, a closed terminal or a timeout
  stops the clone with its ssh children. Identity and origin reads use
  the located repository, not the current directory; outside a
  repository the identity read still honours included git configuration
  files. A merge commit is not sealed; its audit lines are sealed by
  the next ordinary commit.
- **The MCP `identity` tool refuses while the repository store or its
  configuration cannot be read**, instead of answering from the global
  store.
- **Session rosters whose repository could not be resolved** show
  `unresolved` in `ethos session list` (`repo_unresolved` in its JSON),
  and `ethos session show` prints the reason. `ethos session purge`
  skips them, names the fix and lists them under `skipped` in `--json`;
  `ethos session purge --force` removes them, live or stale, and lists
  them under `forced_unresolved` in `--json`.
- **`ethos mission dispatch`, `scaffold` and `correct` refuse a malformed
  `.punt-labs/ethos.yaml`** instead of recording `claude` as the leader.
- The seeded `silent-failure-hunter` and `invariant-completeness-reviewer`
  review agents are pinned to `model: opus` instead of `model: inherit`.
  Both run on every full diff and every 20+ line fix diff, and their work —
  finding swallowed errors and verifying a claimed invariant actually holds —
  is reasoning-heavy; `inherit` floated their model and cost with the invoking
  session. Matches `code-reviewer`, already pinned to `opus`.
- **`biff-notify` CI workflow adopts `biff enable`'s hardened template.**
  Notifications fire only for failures of push, schedule and
  workflow_dispatch runs, never for runs triggered by pull requests, which
  keeps `BIFF_RELAY_TOKEN` away from pull-request code. The
  checkout reads the default branch, so a failing branch cannot redirect
  the relay. Action pins and the `punt-biff` version are updated.
- **`docs/spec-mission-lifecycle.tex` is re-baselined to current code.**
  The Abandon operation now models DES-076 semantics (aborted
  delegations never block; `--disclaim` excludes a named delegation),
  DES-072 correction events are excluded with a cited three-fact
  argument, the traceability table is refreshed to commit 244b6c3, and a
  currency rule now requires lifecycle-touching PRs to amend the spec or
  state why it is unaffected (also in `docs/development.md`'s Standards
  Checklist).

## [4.19.1] - 2026-09-19

### Fixed

- **v4.19.0's upgrade path landed every upgrader on an immediate `ethos
  doctor` FAIL with a remedy that did nothing.** `implement.yaml` and
  `test.yaml` deployed before the seed manifest existed sit in the
  seeder's untracked no-clobber skip category, so v4.19.0 adding
  `require_delegated_worker: true` to those files never reached an
  existing install — the new "Code archetype delegated-worker guard"
  check then FAILed against the stale global file, and its own remedy,
  "run `ethos seed`", re-ran the exact seed that had just skipped it
  (GH #525). `ethos seed` now additively repairs a skip-category file
  when the shipped content's only difference is top-level YAML keys the
  file lacks entirely: the missing keys are appended verbatim (the
  file's own lines are never touched) and the repair is reported on its
  own line; unlike other seeded writes it is deliberately not recorded in
  the manifest, so the repaired file's formatting survives every later
  run. A file with a genuinely conflicting value or a user-added key
  still skips exactly as before —
  the repair applies only when there is no conflicting value and no
  user-added key. `ethos seed`'s own output now
  reports the two repair kinds distinctly — `repaired (was empty)` for
  the pre-existing zero-byte case, `repaired (missing fields added)` for
  this one — rather than reusing a label that was only ever true for the
  first. A skip that additive repair actually evaluated and declined now
  says why — `skipped (exists; beyond additive repair: conflicting value
  for key "...")` or `... local key "..." is not in the shipped
  content` — instead of a bare `skipped (exists)` that recreated the
  same ambiguity one level down (no way to tell "seed will fix this on
  its own" from "this needs a hand-edit"). `ethos seed` also now prints
  everything it wrote even when a later file in the same run fails: it
  mutates files in place as it goes, so a partial failure used to report
  only the error and discard every Deployed/Repaired/Updated line from
  earlier in the same run. The doctor check's remedy text now also names
  the layer-correct action: a stale global file names `ethos seed` (a
  real fix now), and a stale repo-local file — which `ethos seed` never
  reaches, since it never writes a repo-local archetype — names the
  actual path to hand-edit or delete.

## [4.19.0] - 2026-09-19

### Added

- **`ethos doctor` gained two checks.** "Audit trailer hook" mirrors the
  existing "Audit seal hook": on an enabled repo it now FAILs when the
  commit-msg hook is missing or inactive, closing a gap where a
  hand-removed or host-clobbered trailer hook produced no FAIL anywhere
  (ethos-bfml/ethos-hy40). "Code archetype delegated-worker guard" FAILs
  when the deployed `implement` or `test` archetype is missing
  `require_delegated_worker: true`, naming which layer (repo-local or
  global) is stale (ethos-e05k). `ethos doctor` now runs 14 checks, up
  from 12.

### Changed

- **`ethos doctor`'s seal-hook activity check is now proven by execution,
  not by pattern-matching shell text.** The installed hook is run
  verbatim in a disposable sandbox and the check observes whether it
  actually invokes `ethos audit seal`/`ethos hook commit-trailers`,
  closing the class of false-negative shapes (comments, heredocs, `eval`,
  aliased wrappers) a lexical scanner can only special-case one at a time
  (ethos-kcbv). `git` is a hard dependency of this specific check now; it
  already was a hard dependency of the hooks themselves.
- **The "Orphaned agent files" FAIL detail now distinguishes a stale
  generated file (a resolvable identity, just not on the active team —
  safe to delete) from a genuine orphan (no matching identity anywhere —
  investigate before deleting)**, instead of one undifferentiated "not on
  any team" message (ethos-jw1z).

### Fixed

- **The deposited guide no longer tells agents that installing ethos
  mid-session is impossible, and now carries the caveat that actually
  bites.** The old "never run `make install` — the running binary cannot
  overwrite itself" rested on a premise that has not held since
  2026-03-20, when `make install` gained the `rm -f` before its `cp`
  (#55): unlinking replaces the directory entry while a running process
  keeps its own inode, so no supported install path — the Makefile's
  `rm -f`+`cp`, `go build -o`, or `install.sh`'s temp-file+`mv` — ever
  writes into a running image or raises `ETXTBSY`. The prohibition cost
  a needless human round trip every time an agent needed its own fix
  activated. Replaced in the guide and in `docs/development.md` with the
  real gotcha it had been crowding out: reinstalling does **not** restart
  a running MCP server, so an `ethos serve` from before the install keeps
  answering from the old binary until it is reconnected — the same
  warning z-spec's guide already carries.

- **`validate-content` now checks the deposited guide against the embedded
  one, an invariant that was previously held by nothing.** This repo
  dogfoods `ethos enable`, so `.punt-labs/ethos/CLAUDE.md` is enable's own
  output and must equal `internal/enable/guide/CLAUDE.md` — the bytes every
  consumer receives. `checkSetupSync` had covered `ETHOS-SETUP.md` since
  DES-071, but the guide beside it was covered only by whoever remembered
  to edit both copies; drift would have meant this repo reading guidance no
  consumer gets. `make check` now fails with the remedy named (`ethos
  enable`). Found while fixing the self-install text above, which depends on
  exactly that byte-identity. `validate-content` runs 12 checks, up from 11.

- **The audit PII sweep now covers Bash's `command`, the largest
  free-text surface in the system.** `promptBearingKeys` named twelve
  keys and not that one, so an address inside `bd update -d "…"` or
  `git config user.email` sealed verbatim into a git-tracked audit
  chunk — twice per line, in `tool_input.command` and again in
  `tool_input_preview`. The inconsistency is what made it a defect
  rather than a gap: `send_email`'s body was already reduced by this
  policy, so the system stated a protection for address-shaped content
  and then missed it on the tool carrying the most model-authored text
  of any on the surface (5,293 of the `tool_input` keys in this repo's
  sealed chunks, more than every other tool combined).

  Six further keys join it, each earned by a tool actually writing prose
  under it rather than by the name sounding prose-like. `old_string` and
  `new_string` (Edit) are file content, and `content` was already swept
  for Write — the same bytes to the same file under a different key.
  `args` (Skill) carries a whole `/loop` poll prompt. `title`,
  `commit_title`, and `commit_message` (the github PR tools) are
  authored prose whose sibling `body` was already covered, and a merge
  commit message is where a `Co-Authored-By` trailer address lands. A
  survey of 224 sealed chunks found four of these seven keys already
  holding real addresses; the remaining three were absent only because
  the leak had not happened yet.

  **This is forward-looking: chunks already sealed are not rewritten.**
  A sealed chunk cannot be hand-edited without breaking its seal, and
  `ethos audit quarantine` is the documented path if one ever must be.
  Future chunks are clean; existing ones are unchanged.

  The widening is not free, and the cost is now measured rather than
  assumed. `emailPattern` accepts two legitimate non-prose shell tokens:
  `git@github.com` in a clone line, and a Go toolchain module path
  (`golang.org/toolchain@v0.0.1-go1.26.5.linux-amd64`), which satisfies
  the lettered-TLD anchor at `.linux` where the shorter
  `gopkg.in/yaml.v3@v3.0.1` does not. Both are now rewritten in the log.
  The pattern is deliberately not narrowed to exempt them — one pattern
  serves every key, so a carve-out keeping a clone line legible would
  open the same hole in a mail subject. Both shapes are pinned in a test
  so the redaction is a known property, not a future bug report.
- **A submitted value YAML cut short at an unquoted `#` is now refused
  instead of persisted.** `- name: PR #515 merged, 6/6 checks green`
  parses as the two-character name `PR`, and every validator passed it
  because `PR` is non-empty — so on PR #516 a result asserting a merge,
  a CI count, and a review-thread count was written to `results.yaml`
  and round-tripped through `ethos mission close` with `status: pass`,
  describing nothing. Covered fields, by command:
  - `mission result` — `evidence[].name`, `open_questions[]`,
    single-line `prose`, `files_changed[].path`
  - `mission reflect` — `reason`, `signals[]`
  - `mission correct --file` — `claim`, `corrected`,
    `evidence[].name`. The costliest of the four: a correction
    retracting a false claim about a PR would itself be cut at that
    PR's number.
  - `mission create` and `mission lint` — `success_criteria[]`,
    `context`, `write_set[]`, `extract_into[]`, `inputs.files[]`,
    `inputs.references[]`, `inputs.trigger.subject`,
    `preconditions[].message`, `preconditions[].require_read[]`,
    `delegations[].spawn_pattern`, `delegations[].extract_into[]`

  Which fields are covered follows from one property: whether the
  field's grammar admits whitespace. A handle, an enum, a mission ID, a
  timestamp, and a number cannot contain `" #"`, so a trailing comment
  on one discards nothing and is still accepted — including on the
  fields `mission create --scaffold` annotates. Free text and paths both
  admit whitespace and are both checked; `validateWriteSetEntry` rejects
  null bytes, colons, drive letters, and traversal but not spaces, so
  `path: reports/PR #515.txt` would otherwise persist as `reports/PR`
  and still satisfy write-set containment. Detection is exact rather
  than a length heuristic — the parser reports the text it dropped — so
  a quoted value, a `prose: |` block (where `#` is literal), a `#` with
  no leading space (`ethos-56a#2`), and a comment on its own line are
  all accepted. The error names the field and shows what YAML kept
  beside what it dropped, without claiming which of the two the author
  meant.
- **YAML aliases and merge keys are refused in submitted mission
  artifacts.** They defeated the check above by construction: decoding
  resolves indirection, so a truncated scalar anchored on one field
  arrived in a checked field as an alias node with no value of its own
  to inspect. A mission artifact is an audit record, and one that needs
  alias resolution to read is a poor audit record, so both are refused
  rather than resolved. An anchor nothing refers to moves no text and
  stays legal.
- **`ethos doctor`'s new hook-verification and archetype checks had a
  review-round defect cluster, all fixed in this same release.** A
  non-not-found archetype load error (malformed YAML, a permission
  error) silently PASSed as "nothing to enforce" instead of FAILing —
  ethos-e05k's failure mode recurring inside the check written to catch
  it. The sandbox executed the hook via a bare `execve`, so a
  shebang-less hook (which git runs fine via libc's `execvp` and its
  POSIX-mandated `ENOEXEC` retry through `sh` — not git's own code)
  read as unexecutable; it now matches that fallback exactly.
  When the ethos stub was never reached, every cause (a missing
  interpreter, a sandbox timeout, a host section that exits before the
  ethos call) collapsed into the same misleading "stale — run `ethos
  enable`"; each now gets its own message. Execution ran even in a
  dormant, not-enabled repo — a foreign hook's shell no longer runs
  there at all. The argv match required byte-exact equality, so a hook
  calling `ethos audit seal --quiet` read as stale; now a prefix match.
  Four `PASS`-on-error paths in "Orphaned agent files" (a malformed
  glob, a broken repo config, a nil team store, a broken team file) now
  FAIL. Nothing in `internal/doctor` guarded against Windows, so every
  enabled Windows repo would FAIL a healthy hook; it now WARNs
  "cannot verify by execution on this platform" instead. A diverted
  `core.hooksPath` warning was discarded at two call sites; it now
  rides along in the check's Detail. Full defect list, fixes, and
  residual (what is still not closed) in DES-077's addendum.
- **A second review pass on the same doctor cluster found a critical
  sandbox escape and several sharper or corrected findings, all fixed
  in the same release.** The sandbox's `git init` inherited the
  caller's process environment; a caller-set `GIT_DIR` or
  `GIT_OBJECT_DIRECTORY` (an ordinary `git submodule foreach` or CI
  wrapper) let a sandboxed hook execute inside the REAL repository
  being checked instead of the disposable sandbox, silently. Fixed
  with an allowlisted environment plus a containment self-test that
  asks git directly whether the sandbox is the sandbox before running
  anything untrusted in it. A hook that backgrounds a child outlived
  both the check returning and the sandbox's own cleanup; it is now
  killed via its whole process group, not just its direct PID.
  `CheckOrphanedAgentFiles` was mutating identity files as a side
  effect of classification (a legacy `voice:` migration triggered by a
  read-only diagnostic); it now checks existence only. The
  hand-maintained archetype list for the delegated-worker guard is now
  derived from the same seed content `ethos seed` deploys, closing a
  second instance of the exact silent-enforcement-loss shape the check
  exists to catch. A host-section failure now WARNs instead of FAILing
  "stale" when the installed ethos section is provably byte-current.
  Full defect list, fixes, and residual in DES-077's second addendum.
- **A third review pass (PR #515, Copilot + qodo) found a security-relevant
  execution-ordering gap and a verification-spoofing pair, both fixed in
  the same release.** `CheckDelegatedWorkerArchetypes` silently dropped
  the global archetype layer and read PASS on an install it never
  inspected when `os.UserHomeDir()` errored; it now FAILs loudly. A
  hook lacking the executable bit — one git would never run — was still
  executed inside the sandbox before its own exec-bit check; the check
  now runs first, so a non-executable hook is never run at all. That
  check is skipped on Windows, where a regular file's permission bits
  come from the read-only attribute alone and never carry an execute
  bit: running it there would FAIL every enabled install with a
  `chmod +x` remedy that does not exist on the platform, and would mask
  the unverifiable-platform result below. `ethos doctor` consequently
  cannot detect a non-runnable hook on Windows at all. The
  stub's argv log used a lossy, forgeable plain-text format (`"$*"`
  joining and no authentication), so a single-argument call could be
  mistaken for a two-argument one and a hook that never calls ethos
  could fabricate a matching log line directly; the log now carries
  boundary-preserving, per-argument lines behind a fresh per-run nonce.
  `reapProcessGroup` surfaced `ESRCH` (the expected result when nothing
  is left to reap) as an error. A dormant repo's standalone, unmarked
  hook that literally calls `ethos audit seal` — no BEGIN/END markers —
  read as a plain PASS "not enabled here," the same as a genuinely
  absent hook; the dormant check now also runs a lexical (non-executing)
  scan for the literal call and WARNs "chained but not enabled here"
  when it finds one. On the one platform this sandbox cannot
  execution-verify at all (Windows), a hook with zero textual trace of
  the required call downgraded all the way to an honest-sounding WARN
  instead of FAILing; it now FAILs when there is no textual evidence at
  all, and WARNs only when the call is present but unverifiable by
  execution. `procgroup_unix.go`'s build constraint (`!windows`) claimed
  every non-Windows target, including several (plan9, js/wasm) that
  don't have the Unix process-group APIs it uses; narrowed to the
  precise `unix` constraint (and the fallback widened to `!unix`) — this
  project's four shipped targets were never affected, since the module
  already fails to build for those targets for an unrelated,
  pre-existing reason. A doc comment claimed process-group cleanup
  kills "the whole tree a sandboxed hook spawns"; it does not — a
  `setsid`-detached descendant escapes by construction, no portable
  unprivileged containment closes that on every shipped target, and
  this was never the sandbox's security boundary in the first place
  (hook execution is untrusted-code execution by design). The comment
  now says only what `kill(-pgid)` actually delivers. Full defect list,
  fixes, and residual in DES-077's third addendum.

## [4.18.0] - 2026-09-08

### Added

- **`ethos mission abandon --disclaim <delegation-id>`** (CLI) and the
  matching `disclaim` array parameter on the MCP `mission` tool's
  `abandon` method — retires a mission whose only delegation was
  wrongly attributed to it by the dispatch-binding capture. Repeatable.
  Not a bypass flag: each named delegation is checked mechanically
  against the new `Delegation.BoundVia` provenance field and must have
  been bound via the capture path and already be closed. The result
  gate is untouched. Full behaviour, gates, and rejected alternatives
  in the Fixed entry below and in DES-076.
- **Windows cross-compilation.** `GOOS=windows GOARCH=amd64 go build
  ./...` now succeeds for the whole module — `internal/process` gained
  a Windows process-tree walker (`CreateToolhelp32Snapshot`), and
  `internal/session` and `internal/mission` gained `LockFileEx` file
  locking alongside their Unix `flock` implementations. Windows remains
  **not a supported or shipped target**: no release binary, no CI job,
  and the cross-build is verified per review rather than by automation.
  See the Fixed entry below for what that does and does not guarantee.

### Fixed

- **`ethos mission create`/`dispatch`'s write-set conflict check no
  longer compares against missions in the shared, cross-repo global
  mission tree, but still detects an un-migrated mission genuinely
  belonging to the current repo — including one referenced only from a
  SEALED audit chunk.** A two-tree Store (any invocation run inside a
  repo checkout) scopes the scan to the repo's own mission tree plus any
  open global-tree mission the repo's own session audit trail references
  (the same ownership signal `ethos mission migrate` uses) — the global
  tree cannot be attributed to a repo by its `repo:` field (measured:
  zero of 841 on-disk contracts carry one), so unconditionally scanning
  it produced false conflicts against unrelated repos' open missions
  (ethos-6adb), while unconditionally excluding it made a same-repo,
  pre-migration mission invisible to admission control. The audit-trail
  scan itself originally read only the frozen pre-DES-058 legacy audit
  file, missing every session whose trail had been sealed by `ethos
  audit seal` — the normal state for an actively-committed repo, not an
  edge case — so it now also reads sealed chunks and the live (not yet
  sealed) tail. Both the live tail AND the sealed chunks now also cover
  a linked worktree's own state, not only the main work tree: a session
  running in a worktree (the common case, not an edge one) previously
  had its own not-yet-sealed audit content invisible to this scan, and
  — because git-tracked means identical at the same commit, not
  identical across every checkout — a worktree on an unmerged branch
  can also carry SEALED audit chunks the main tree's own working copy
  does not have, which were likewise invisible until now. A mission
  whose only ownership evidence lived in either place was previously
  invisible to `create`/`dispatch`'s conflict check; both are now
  detected. `ethos mission migrate` shares this exact ownership-scan
  mechanism and gained the same fixes, plus a `checkoutRoot` parameter
  mirroring the CLI's existing worktree-aware store construction. See
  DES-075 in DESIGN.md for the full storage-layer decision.
- **`ethos mission create`/`dispatch` no longer reports success for a
  contract that was not durably persisted, and no longer reports FAILURE
  for one that durably was.** The contract writer syncs the file before
  rename AND syncs the containing directory after it (a rename is a
  directory-metadata change with its own durability requirement,
  distinct from the file's own contents) and removes its temp file on
  every error path (matching `session.Store.writeRoster`'s existing
  discipline); `Create` reads the just-written contract back before
  returning. The rename is the commit point: a failure to confirm the
  directory sync afterward is now a warning, not an error, since the
  contract is already correctly on disk at that point and turning an
  unconfirmed durability signal into a hard failure produced the exact
  inverse of the original bug — `mission create` reporting failure for a
  mission that existed, with a retry hitting "already exists" and no
  clean path forward. Together these close the gap where a torn write or
  crash around the rename could leave `mission create` printing
  `created: m-...` for an ID no later `mission show`/`result submit`
  could find (ethos-ouy9).
- **`ethos mission abandon` no longer races a concurrent worker spawn,
  including in its own error and directory-absent fallback paths.** Its
  delegation-count-and-commit sequence now unconditionally holds the same
  repo-tier per-mission lock `dispatchTierB` and `mission close`'s
  delegation sweep already use — round 1 of this fix still skipped that
  lock when the repo-tree directory did not yet exist, or fell back to an
  unlocked check on a lock-acquisition failure, both of which reopened
  the race (ethos-lj4k).
- **Stderr warnings from the mission-ownership audit scan no longer say
  `mission migrate` when they can also fire during `mission
  create`/`dispatch`.** That scan is now shared by both, and a
  `mission migrate`-prefixed warning during an ordinary create could
  read as a migration silently running.
- **`ethos mission create`/`dispatch` no longer attribute an unrelated
  later `Agent()` spawn to the mission just named.** The session binding
  those commands stage is now single-use and scoped to the ONE spawn
  whose agent type matches the contract's declared `Worker`: a
  throwaway probe mission previously captured whatever the leader
  spawned next in the same session — including a fully unrelated
  agent — as a Tier B delegation of itself, corrupting the audit trail
  the moment the leader's own unrelated work ran (reproduced live
  2026-09-07: a probe mission attributed the leader's own PR-fix agent).
  `ethos mission create`/`dispatch` still print the binding they take,
  on every bind, now naming the worker it is scoped to. A narrower
  residual case remains — a same-type spawn for unrelated work — and
  its abandon-side cleanup is a later entry below. **The initial fix
  (worker-matching against a single, shared binding slot) was itself
  incomplete** — see the round-3 entry near the end of this section for
  the corrected design (per-mission, not per-session, binding storage).
- **`ethos mission abandon` can now retire a mission whose only
  delegation was wrongly attributed to it by the dispatch-sidecar
  capture above**, via a new `--disclaim <delegation-id>` flag (CLI) and
  a matching `disclaim` array parameter (MCP `mission` tool, method
  `abandon`) — repeatable for a mission with more than one captured
  delegation. This is NOT a bypass flag: each named delegation is
  mechanically checked against a new provenance field
  (`Delegation.BoundVia`, recorded at spawn time) and must have been
  bound via the exact sidecar-capture path and already be closed; an
  explicit-`MISSION_ID`-env or inherited delegation is refused by name,
  as is a delegation still in flight or already disclaimed. Every
  disclaim is permanently recorded on the delegation's own record and
  on the mission's append-only event log. `Abandon`'s result-artifact
  gate is completely untouched — a mission with a submitted result
  still refuses regardless of any disclaim (ethos-7tqd; see DES-076
  round 2 in DESIGN.md for the full decision and security review).
- **`ethos mission abandon` no longer requires `--disclaim` for a
  delegation that was refused before its worker ever ran.** A
  delegation with `verdict: aborted` is now excluded from Abandon's
  blocking-delegation gate unconditionally and automatically,
  independent of `BoundVia` or any disclaim, wherever it was written —
  the exclusion holds because every current writer is unreachable from
  the gate while its mission is still open, not because every writer
  fires before the worker starts (the `max_delegation_depth` and
  content-hash-gate refusals do; `Store.Close`'s own sweep does not,
  but only ever runs once the mission is already non-open, one
  precondition short of Abandon's own gate). Before this, a mission
  whose only "delegation" was a pre-run refusal still required an
  operator to disclaim it as if it were a genuine dispatch-sidecar
  capture, even though nothing about it needed proving — there was
  never any work to have judged (DES-076, DESIGN.md; review finding C7,
  m-2026-09-08-004 round 2).
- **Two `ethos mission dispatch --worker <same handle>` calls to
  DIFFERENT missions before either worker spawned no longer
  misattribute both spawns.** The dispatch-binding fix above bound the
  session to only ONE mission at a time; a second dispatch to the same
  Worker before the first spawn silently discarded the first mission's
  binding, so the eventual first-mission spawn filed under the SECOND
  mission and the second mission's own spawn went unattributed
  entirely. This repo pins one specialist handle per domain (e.g. `bwk`
  for every Go internals mission), so this was the normal
  back-to-back-dispatch workflow, not an edge case. Pending dispatch
  bindings are now keyed per MISSION, not per session, so any number of
  pending dispatches to the same Worker coexist and resolve in dispatch
  order (oldest first) as their matching spawns occur. `claude --resume`
  reusing a session ID also no longer inherits a stale claim or pending
  dispatch from a session that ended cleanly (ethos-7tqd; see DES-076's
  round 3 amendment in DESIGN.md, including an explicit accounting of
  what residual risk this does and does not close). A stale pending
  dispatch naming an already-closed mission no longer permanently
  head-of-line-blocks a newer one for the same Worker, and two
  concurrent `Agent()` spawns in the same session (a normal shape when
  independent tool calls are batched in one turn) can no longer both
  match the same pending entry. When two or more pending dispatches
  match one spawn's worker (a real ambiguity, e.g. two same-Worker
  missions dispatched before either spawn), a stderr warning now names
  the count, the worker, every competing mission ID, which one FIFO
  chose, and that `MISSION_ID` overrides the match — silent only when a
  single mission legitimately matches (see DES-076's residual-risk
  update in DESIGN.md).
- **A block or warning produced when a spawn matched a pending dispatch
  or an active claim no longer reads as a `MISSION_ID`
  environment-variable problem.** A pending dispatch whose mission could
  not load, or was no longer open, now names the session, the worker,
  the mission, and `ethos mission release` (or the narrower `ethos
  mission close`/`abandon <id>`) — not the generic wording meant for the
  MISSION_ID env var, which was never involved (ethos-7tqd; DES-076's
  2026-09-08 full-branch-review amendment in DESIGN.md).
- **`ethos session end`'s cleanup of a session's mission bindings now
  also clears the delegation-binding sidecar**, not only the
  active-mission claim and the pending-dispatch store. A survivor let
  the commit-msg hook tag a later, unrelated session's commits with a
  stale delegation — the same class of bug `ethos mission release`'s own
  delegation-binding clear exists to prevent (ethos-jawp), reopened
  through session end instead.
- **`ethos mission abandon --disclaim`, on both the CLI and the MCP
  `mission` tool, now names every delegation ID that was already
  disclaimed when a later step in the same call fails** — a second
  disclaim failing mid-list, or the abandon itself failing after every
  disclaim succeeded (e.g. a result artifact still exists). Disclaiming
  is irreversible on success; an operator retrying after either failure
  previously had no way to know some delegations were already
  permanently disclaimed.
- **`ethos mission abandon`'s delegation-count check now names an actual
  remedy for a delegation directory left behind by a crashed
  `WriteDelegationSkeleton` write** (a directory with no `record.yaml`
  — nothing to load, disclaim, or count as real work), instead of
  surfacing a bare "no such file or directory" that read like an
  internal bug with no path forward.
- **Pending-dispatch FIFO ordering no longer depends on `sort.Slice`'s
  unspecified tie behavior**, and no longer follows a symlinked pending-
  dispatch entry. Two entries recorded at the exact same mtime (real on
  filesystems with coarse resolution) now tiebreak deterministically on
  mission ID; a symlinked entry is refused, matching every other sidecar
  reader in the package.
- **A pending dispatch that matched a spawn but whose mission contract
  cannot load no longer permanently denies every subsequent spawn of
  the same worker.** It is skipped (never cleared — a Load failure
  proves nothing) so a newer, resolvable pending dispatch for the same
  worker behind it is reachable instead of stuck forever. Reachable
  without exotic faults: mission contracts are git-tracked, so `mission
  dispatch` followed by `git checkout` to a branch without the contract
  reproduces it directly.
- **`ethos session purge` (and the repo-scoped `PurgeTombstoned`) now
  also clears a purged session's mission sidecars** — the active-mission
  claim, the delegation-binding sidecar, and every pending dispatch —
  not only its roster. When a purge REFUSES to remove the roster
  (unsealed audit lines, or an unreadable roster, without `--force`), it
  now clears only the pending-dispatch store, not the claim or the
  delegation-binding sidecar: the claim is the lookup key a later purge
  pass's own unsealed-lines probe reads first to find a session's
  mission live logs, so clearing it on a refusal would make the NEXT
  purge pass conclude the session has no bound missions and drop the
  roster, stranding the very unsealed lines the refusal exists to
  protect. The pending-dispatch store carries no such role — it is pure
  coordination state and the headline capture-on-resume hazard — so it
  is always safe to clear, refusal or not. Before this, only a CLEANLY
  ended session (normal `SessionEnd`) had its sidecars cleared; a
  session that ended abnormally left them in place indefinitely, with no
  GC path, so `claude --resume` reusing that session ID could have its
  first matching spawn captured by a stale claim or pending dispatch
  from before the death. This closes the gap for the next
  `ethos session purge` run, not automatically on every resume — purge
  is still an explicit, operator- or tooling-invoked step.
- **The `mission dispatch`/`mission create` advisory naming a fresh
  dispatch's queue position (CLI and MCP) no longer disagrees with the
  matcher it describes.** It used a bare Worker-equality filter, while
  the matcher additionally skips stale and unresolvable entries; an
  unresolvable entry ahead of a fresh dispatch was reported as "ahead
  of it and will be matched first" when the matcher would actually skip
  it and match the fresh dispatch immediately — the opposite of what
  would happen. Both surfaces now share one classification function
  with the matcher, so the reported position and the actual match
  cannot diverge, and the ~30 duplicated lines between the CLI and MCP
  copies collapse into one implementation.
- **A single mission-sidecar-clear failure at session end (or during
  `ethos session purge`) no longer permanently orphans that sidecar.**
  The clear now runs before the roster is removed, and a failure keeps
  the roster in place instead of silently discarding it — the roster's
  presence is the retry token a later purge needs to find and retry the
  orphaned sidecar; before this, the roster was removed regardless of
  whether the clear succeeded, and once the roster was gone no later
  purge could ever find the session again.
- **`ethos session start --persona <handle>` now validates the handle
  resolves to a known identity before writing the roster**, instead of
  minting a session keyed on a dangling reference. A typo'd `--persona`
  previously exited 0 and silently degraded `whoami` to the git/OS identity
  rather than ever surfacing the mistake (ethos-gu3p).
- **`ethos session end` now hints `unset ETHOS_SESSION`** when the variable
  names the session that was just ended, symmetric with `session start`,
  which prints `export ETHOS_SESSION=...`. Previously the command that
  invalidates the variable gave no hint, while the command that sets it
  did (ethos-4pvt). The hint checks that the variable names THIS session,
  not merely that it is set — `session end --session A` while
  `ETHOS_SESSION` names a different, still-live session B must not tell
  the operator to clear B's only remaining discovery channel outside
  Claude Code.
- **Writing or clearing a pending dispatch from `mission dispatch`/
  `create`, `mission release`, a mission's own `close`/`abandon`, or
  `ethos session purge` no longer races `dispatchAgent`'s own held
  dispatch-pending lock.** `WriteDispatchPending` and
  `ClearDispatchPending` are plain filesystem primitives with no
  locking of their own — correct for the one caller that already holds
  the per-session dispatch-pending lock across its whole match-through-
  admit sequence (`internal/hook/pretooluse_dispatch.go`'s
  `dispatchAgent`), but every OTHER caller ran as a separate process
  with no such lock, so a `release`/`close`/`abandon`/purge clear could
  remove a pending entry out from under an in-flight admission, or a
  fresh `dispatch` write could land right after a concurrent cleanup
  scan had already decided the session's pending-dispatch directory was
  empty, leaving a released or purged session bound again. Every
  external caller now runs its mutation through a new
  `mission.WithDispatchPendingLock`, which acquires the same lock
  `dispatchAgent` holds; the primitives themselves stay unlocked so
  `dispatchAgent`'s own internal calls (already under its one
  acquisition) do not self-deadlock against a real `flock`, which locks
  an open file description, not a process, and has no re-entrant
  exemption for a second acquisition from the same process.
- **A resumed session's `ethos mission claim` or `mission dispatch` no
  longer races `session.Store.Delete` (and `Purge`/`PurgeTombstoned`,
  which funnel through it) and gets orphaned outside purge discovery.**
  Session teardown cleared a session's mission sidecars, then removed
  its roster, both under the roster's own flock — a lock no sidecar
  WRITER ever took. A resumed session reusing the same session ID could
  write a fresh claim or pending dispatch in the narrow gap between the
  sidecar clear and the roster's actual removal; once the roster was
  gone, `List()`/`Purge()` could never find that session again, so the
  fresh binding had no GC path at all. `session.Store.deleteFiles` now
  holds the same per-session lock `dispatchAgent` uses across its whole
  clear-through-roster-removal span, not only around the dispatch-
  pending clear substep, and `ethos mission claim` now takes that same
  lock before writing — closing the gap on both the teardown side and
  the write side.
- **A resumed session's `ethos mission claim` or `mission dispatch` no
  longer recreates a sidecar for a session `session.Store.Delete` has
  already torn down.** The previous fix (above) made `deleteFiles` hold
  the dispatch-pending lock across its whole clear-through-roster-removal
  span, which closed the race where a concurrent write landed IN that
  span — but it did not stop a writer that was already blocked waiting on
  the lock from resuming the instant AFTER `deleteFiles` released it,
  which happens only after the roster is already gone. Serializing the
  two operations reordered the hazard instead of eliminating it: a claim
  or dispatch write that woke up post-release still recreated the exact
  undiscoverable-binding shape the lock-hold exists to prevent, one step
  later than the race it closed (Bugbot, PR #509). `runMissionClaim` and
  `bindDispatchedMission` (both the CLI and MCP copies) now check, inside
  the same locked critical section as the write itself, that the
  session's roster still exists before writing — a session with no
  roster refuses with an actionable message instead of silently binding.
  A legitimate new session reusing the same ID is unaffected: its roster
  is always created before any mission command can run against it.
- **The session-liveness check above no longer refuses a `mission
  claim`/`dispatch` write for a roster that is merely corrupt, not
  absent.** `RefuseIfSessionGone` treated every `session.Store.Load`
  error identically — a missing roster and a present-but-unparseable
  one both refused the write with "no longer exists." Only a missing
  roster (`os.ErrNotExist`) is evidence the session ended; a roster that
  exists but fails to decode is exactly what `List()`/`Purge()` would
  still find on their next pass, so refusing on it blocked a live
  session's legitimate write on unproven evidence — the same
  "unresolvable is not stale" distinction `staleBindingReason` already
  applies to a contract that fails to load. Every non-`ErrNotExist`
  error now warns to stderr (naming the session and the underlying
  error) and lets the write proceed.
- **A mission event-log append that fails because `fsync` failed AFTER
  a fully successful write no longer leaves the line on disk.** Every
  caller of the append primitive (`Store.DisclaimDelegation` among
  them) treats a returned error as proof nothing new persisted, so it
  can safely roll back a sibling mutation it made contingent on the
  append succeeding — `DisclaimDelegation` restores the delegation
  record to its pre-disclaim bytes on an append failure specifically
  because it trusts that. A `Write` succeeding and then `Sync` failing
  broke that trust: the line was genuinely readable in the file even
  though the caller believed the append never happened, so a
  `DisclaimDelegation` retry after such a failure could append a SECOND
  `disclaim_delegation` event for what looked like the same disclaim.
  The append primitive now truncates the file back to its pre-write
  length on either a write failure/short write or a sync failure, not
  only the write case (the file-based single-tree log already truncated
  on a write failure; it never needed the sync case because it never
  calls `fsync` at all).
- **The sync-failure truncate-back rollback (of the two rollback cases the
  bullet above introduces) is now itself fsynced.** `Truncate` alone
  shortens the file's in-memory length but does not force it to disk, so
  a crash between the truncate and the filesystem's own flush could
  leave the pre-truncate length on disk after restart — the same line
  the append primitive had just reported as never persisted, readable
  again once the process comes back up. The append primitive now
  `fsync`s a second time after a successful rollback truncate,
  best-effort; the original error remains the primary cause reported to
  the caller, but a second `fsync` failure is now surfaced distinctly in
  the error text rather than silently discarded, since it means the
  rollback itself may not survive a crash. At this point the
  write-failure/short-write rollback case still had no such follow-up
  `fsync` — see the next entry.
- **The write-failure/short-write rollback truncate — the other of the
  two cases, left unfsynced by the entry above — is now fsynced too.**
  This is the more severe half: a short write leaves a *partial* line,
  so a revived rollback resurrects malformed JSONL rather than a
  complete record. Both rollback sites now share one helper
  (`rollbackTruncate`) instead of each carrying its own copy of the
  truncate-then-fsync logic, so the rationale is stated once rather than
  duplicated across two sites in one function. As of this entry, both
  rollback cases from the "write failure/short write or a sync failure"
  truncate-back two bullets up are fsynced, not only the sync one.
- **`ethos mission abandon`'s formatted output no longer prints an empty
  "Disclaimed: " line, or silently drops a malformed disclaimed-ID entry
  with no signal.** `formatMissionAbandon` now matches
  `writeMissionWarnings`'s own established convention for a malformed
  array entry: skip it from the rendered line, but report it loudly on
  stderr naming the cause, and only emit the `Disclaimed:` line at all
  when at least one entry actually decoded.
- **`GOOS=windows GOARCH=amd64 go build ./...` now succeeds.** Windows is
  still not a supported/shipped target (no release binary, no CI job), but
  the whole module now cross-compiles: `internal/process` gained a
  Windows process-tree walker (`CreateToolhelp32Snapshot`), and
  `internal/session` and `internal/mission` gained Windows file-locking
  (`LockFileEx`) alongside their existing Unix `flock` implementations,
  replacing build tags that previously excluded Windows entirely
  (ethos-cm2r, ethos-qtp2).

## [4.17.0] - 2026-09-07

### Fixed

- **Session identity now resolves per call from the harness, never from a
  cached process-tree walk.** Ethos identified "which Claude Code session is
  calling me" by walking to the topmost `claude` ancestor, which every
  concurrent Claude Code session on a host shares (the `claude daemon run`
  process). Every session's `SessionStart` overwrote the same PID-keyed
  pointer file, so a commit in one repo could carry another repo's
  `Mission:`/`Delegation:` trailers (ethos-vqwn). Session resolution now
  prefers `CLAUDE_PID` (the env var Claude Code sets on every spawned
  subprocess, distinct per session), corroborated against the caller's live
  process ancestry before being trusted, and is no longer cached for the
  lifetime of a long-lived process such as `ethos serve`.
  A session that was genuinely expected — running under Claude Code, or an
  explicitly-set `ETHOS_SESSION` — but cannot be identified now raises a
  named error and a non-zero exit, instead of silently resolving to the
  caller's git or OS identity. The remedy it names is specific to the actual
  cause: a broken or missing session pointer file is told to restart the
  Claude Code session (or run `/clear`) so `SessionStart` re-writes it; an
  `ETHOS_SESSION` naming a session that no longer exists is told to run
  `eval "$(ethos session start)"` to mint a fresh one — `ethos session
  start` alone only prints an `export` line to stdout and repairs neither
  case. This includes `whoami`, previously the
  one command that warned on a broken or nonexistent `ETHOS_SESSION` and
  still silently substituted the git/OS identity. Running with no Claude
  Code context at all (a headless, CI, or plain-terminal invocation) is
  unaffected and still resolves via git config or the OS user with no
  session in play. A session that was already running when this fix
  deploys keeps working for its **roster**: participant lookups and `iam`
  writes tolerate a primary participant still keyed on the pre-fix
  walk-derived PID, so a session that has resolved does not break on
  `whoami`/`iam` merely because it predates this fix. A caller that is
  simply not yet a declared participant in an otherwise-valid session
  (has not run `iam` yet) is not an error either — only a session that
  itself cannot be identified or loaded is. `ethos session start` no
  longer pays a startup delay resolving its own not-yet-existing
  session, and the session-current pointer file is now written
  atomically, closing a window where a concurrent reader could see a
  blank file and silently misattribute identity.
  **Upgrade note, corrected from an earlier draft of this entry:** the
  session-**pointer** lookup itself has no equivalent tolerance and
  cannot safely grow one (see the next entry) — an in-flight session
  whose pointer file was written under the pre-fix walk-derived key
  fails loud on its first call after upgrade (`whoami`, `iam`, commit
  trailers, and mission rebind all report "cannot identify the calling
  session"), not silently, and not by resolving to a wrong answer.
  Restarting the Claude Code session (or running `/clear`) makes
  `SessionStart` re-fire and rewrite the pointer under the corroborated
  key, after which the session behaves normally again — a one-time,
  per-session cost at upgrade, not a lasting break.
- **A caller with no usable `CLAUDE_PID` could resolve an unrelated,
  concurrent session's identity (PR #502 review).** Session-pointer
  resolution still fell back to the topmost-`claude`-ancestor walk
  whenever `CLAUDE_PID` was absent or failed corroboration (an older
  Claude Code harness, a transient process-table read failure, or
  ancestry deeper than the walk's depth cap) — reconstructing the exact
  shared-PID collision the fix above exists to close, because that walk
  returns the same PID every concurrent Claude Code session on a host
  shares. Session-pointer lookup no longer calls the walk at all; when
  `CLAUDE_PID` cannot be trusted, it now reports "cannot identify the
  calling session" (naming the harness-version or `ETHOS_SESSION` remedy)
  instead of guessing. The walk remains legitimate, and unchanged, for
  its other two uses — roster participant-lookup tolerance and the
  under-Claude-Code presence check — neither of which trusts the walk's
  PID as a lookup key for someone else's state.
- A subagent's `SubagentStart` announcement could report the wrong
  parent persona when the parent's session roster held both a
  legacy-keyed and a preferred-keyed record for the same process and
  the legacy record happened to appear earlier in the roster —
  `resolveParentLine` ran a single lookup pass testing both keys per
  participant instead of trying every participant for the preferred
  key before falling back to the legacy key. Fixed to a genuine
  two-pass lookup, matching the fallback semantics documented above.
- The hidden `ethos session write-current` command could write a
  permanently blank session pointer file at exit 0 given a blank
  session ID, or corrupt the current-session directory itself given a
  blank PID (`filepath.Base("")` resolves to `.`). Both arguments are
  now rejected with an error instead of silently accepted.
- Post-release restore commits no longer carry `[skip ci]`.
  `scripts/restore-dev-plugin.sh` tagged its commit with `[skip ci]`, which
  suppressed all workflows on the head of the post-release PR — while the
  repo's ruleset requires 2 status checks. With zero check runs ever created,
  the release tool's wait-for-checks loop deadlocked (observed on PR #496
  during the v4.16.1 release) until a later commit without `[skip ci]` was
  pushed.

## [4.16.1] - 2026-08-31

### Changed

- **BREAKING: the module path is now `github.com/punt-labs/ethos/v4`.**
  `go.mod` declared `module github.com/punt-labs/ethos` while the repo was
  tagged `v4.x`. Go's semantic import versioning requires a `/vN` suffix for
  major version 2 and above, so the module was unresolvable by tag in either
  form — `go install github.com/punt-labs/ethos/cmd/ethos@v4.15.0` and the
  `/v4`-qualified form both failed with `invalid version: module contains a
  go.mod file, so module path must match major version`. The practical effect
  was that **ethos v4 had never been installable by any consumer via `go
  install` at a tagged version**; every existing install came from `make
  install` in a local checkout, which bypasses module resolution, so the
  defect stayed invisible. Go was in fact treating the module as v1 and
  ignoring the v4 tags entirely — a commit-SHA install resolved to a
  `v1.2.1-0.2026...` pseudo-version. Consumers must now import
  `github.com/punt-labs/ethos/v4/...` and install with
  `go install github.com/punt-labs/ethos/v4/cmd/ethos@vX.Y.Z`. Git remote
  URLs are unchanged: semantic import versioning changes the module path, not
  the repository address. Found while wiring a pinned `ethos` provisioning
  step into a downstream repo's CI, where the install step could not be made
  to work at any tagged version (beadle-28ex).

## [4.15.0] - 2026-08-22

### Added

- **Skills are now a first-class ethos primitive: per-identity and per-bundle declarations reach generated agents (DES-073).** `internal/hook/generate_agents.go`'s `skills:` frontmatter was hardcoded to `baseline-ops` for every generated `.claude/agents/<handle>.md`, regardless of identity or bundle. Identity gains an optional `skills: [...]` field (slugs), bundle.yaml gains an optional `default_skills: [...]` applied additively to every identity in the bundle — merged as a union with the identity's own `skills:`, then deduplicated, not an override — and the generator now emits `baseline-ops` (always) + the identity's own skills + the bundle's default skills, deduplicated. `ethos seed` deploys a bundle's `skills/<slug>/SKILL.md` tree to `~/.claude/skills/` alongside the sidecar top-level skills when that bundle is active; a slug collision with a sidecar skill resolves bundle-wins, with a warning logged. Skill descriptions ride the per-session skill index unconditionally; skill bodies ride the wire only when a sub-agent that preloads them is spawned. The `gstack` bundle ships its first skill content: `gstack-plan`, `gstack-design`, `gstack-ship`, `gstack-review`, `gstack-qa`, and `gstack-debug`, distilled from the corresponding `garrytan/gstack` skills (MIT-licensed, origin attributed in each `SKILL.md`) — `gstack-plan` and `gstack-ship` preload on every gstack agent via `default_skills`; the rest preload only where relevant (e.g. `gstack-qa` on the QA agent). (ethos-fwex)
- **`ethos mission correct` — additive-only correction events for closed missions (DES-072).** A correction is a new `correct` event on the mission's existing append-only event log, never a new file and never a rewrite of `contract.yaml`/`results.yaml`/`reflections.yaml`. `Store.Correct`'s guard is the inverse of every other write path — it refuses an OPEN mission and accepts every terminal status — and it never touches the `Mission` schema's fields, so it cannot falsify the `TerminalIsFinal` invariant. `ethos mission correct <id> --kind factual|fabrication|decision --corrected "..." [--claim ...] [--round N] [--supersedes ...] [--evidence name=status]` (or `--file`, matching `mission result`/`mission reflect`'s convention); the correction's author must resolve to a real, fully-configured identity. `mission show` and `mission log` render correction events inline; `mission results` gains a `Corrections:` section on both text and `--json` output (the results `--json` wire shape changes from a bare array to `{results, corrections}` — the one intentional break this design requires). The MCP `mission` tool gains a `correct` method and a DES-020 formatter; `ethos ui`'s mission detail view renders corrections the same way it renders results. `ethos doctor` gains a check flagging any tracked `contract.yaml`/`results.yaml`/`reflections.yaml` carrying a genuine YAML comment — these files are exclusively `yaml.Marshal` output, which never emits comments, so any comment present is definitionally a hand-edit (the exact failure mode `ethos-ecpv` hit before this mechanism existed). (ethos-268t)

### Changed

- **This repo now vendors a complete engineering-team identity closure and runs `resolution: repo-only`.** `.punt-labs/ethos/` holds a self-standing 20-identity snapshot (`.vendor.yaml` records the closure and its ext files) instead of the full 31-identity global roster; `.punt-labs/ethos.yaml` sets `resolution: repo-only`, so identity/team/attribute/role resolution here no longer falls back to `~/.punt-labs/ethos/`. `ethos doctor`'s "Repo-only completeness" check confirms the closure resolves with zero global reads. Also cut 9 identities (`kpz`, `ylc`, `kwb`, `ahj`, `bne`, `csl`, `rej`, `srn`, `tdt`) with zero evidence of ML, Smalltalk, TypeScript, JavaScript, Swift, or product-discovery work anywhere in this repo, and their orphaned attribute files. Refresh the vendored set after a `team` submodule/upstream change with `ethos vendor --team engineering --apply --prune`. (ethos-dsby, ethos-kxyc)

### Fixed

- **`Store.Close` mapped an escalate-verdict result to `DelegationVerdictPass`.** `internal/mission/store.go`'s delegation-verdict mapping checked only `VerdictFail`; every other result verdict, including `VerdictEscalate`, fell through to `DelegationVerdictPass`, so closing an escalated mission silently flipped its open delegation records to `verdict: pass`. `VerdictEscalate` now maps to `DelegationVerdictAborted`. (ethos-15mp)
- **`ethos vendor --team` silently dropped explicit positional handles instead of combining with them.** `internal/vendor/vendor.go`'s `seeds()` was a `switch` where `--team` and positional handles were mutually exclusive branches: setting `--team` made any named handle vanish from the seed set with no error, contradicting the command's own usage line `ethos vendor [handle...] [flags]`. `seeds()` now unions the team's members with any explicit handles, deduplicated via the existing `appendUnique`. `--all` was also silently overriding both — it is now rejected outright when combined with `--team` or positional handles, via `MarkFlagsMutuallyExclusive` and an explicit args check.
- **`validate-content` ignored a repo's `resolution: repo-only` setting and always consulted the developer's personal global identity store.** `cmd/validate-content/main.go` hardcoded `identity.NewLayeredStore`/`team.NewLayeredStore` — the plain, non-repo-authoritative constructors — and never read `.punt-labs/ethos.yaml`'s DES-057 `resolution` field the way `cmd/ethos/identity.go`'s `repoAuthoritativeMode` does. Found running the real repo-only migration (ethos-dsby): `make check` failed citing six identities already `git rm`'d from this repo but still present as unrelated identities in the developer's own `~/.punt-labs/ethos/identities/`. `validate-content` now reads the same resolution policy before building any store, so a repo-only repo's global fallback is dropped everywhere `ethos doctor` already drops it — identity, team, attribute, and role stores alike. (ethos-9kdk)
- **`ethos vendor --apply` (without `--prune`) reported "Removed N file(s)" for files it never deleted.** `cmd/ethos/vendor.go`'s status line keyed the "Removed" head on `p.Applied` alone; `internal/vendor/vendor.go`'s `prune()` only runs when `Prune` is also set, so `--apply` alone left every stale file on disk while the CLI claimed otherwise. Found while running the real repo vendor+repo-only migration: `ethos vendor --team engineering --apply` printed "Removed 53 file(s) no longer in the closure:" with a real path list, but `ls`/`git status` confirmed zero deletions. The head now reads "Removed" only when both `p.Applied` and `--prune` are set, and the "(with --prune)" hint now shows on `--apply` alone too, not only on a plain dry run — a preview list needs the same hint whichever flag combination produced it. (ethos-7075)
- **`cmd/validate-content` claimed parity with `cmd/ethos`'s DES-057 repo-only handling but never resolved the bundle layer, and nothing in CI verified the ext-completeness manifest `ethos vendor` writes.** ethos-9kdk (above) threaded `repoAuthoritative` through validate-content's stores but still built them with no bundle layer at all — a repo-local bundle supplying an identity's talent was invisible to CI — and carried neither of `repoAuthoritativeMode`'s two fatal guards, so a `resolution: repo-only` misconfiguration that would exit(1) under the real CLI validated cleanly instead. The bundle-resolution and repo-only-guard logic previously duplicated inline in `cmd/ethos/bundle.go` and `cmd/ethos/identity.go` now lives once in `internal/bundle` (`ResolveRoot`, `VerifyRepoOnly`); both `cmd/ethos` and `cmd/validate-content` call it, so the two binaries cannot drift on what "repo-only" means the way `internal/attribute`/`internal/role`/`internal/team`'s bundle-aware layered stores already didn't. `cmd/validate-content` also now runs `internal/doctor`'s `CheckRepoSetComplete` — the same ext-completeness predicate `ethos vendor` and `ethos doctor` use — closing the gap where that check ran nowhere in CI. (ethos-ccjz)
- **`cmd/validate-content`'s attribute checks (6&8) still missed the bundle layer after ethos-ccjz.** That fix added a bundle store to the identity, team, and role checks but left checks 6&8's own `stores` slice building only `attribute.NewStore(ethosRoot, kind)` plus a conditional global store — a talent, personality, or writing-style file supplied only by the active bundle was never listed, so an invalid slug or empty-content file there passed CI silently. `stores` now also appends `attribute.NewStore(bundleRoot, kind)` whenever `bundleRoot != ""`, matching the other three stores. This repo carries no bundle today, so the gap was inert here, but the check's doc comment overclaimed coverage it didn't have. (ethos-c7v0)
- **`ethos vendor --apply --json`/MCP still claimed pruning that never happened, and the JSON contract for it was never called out here.** ethos-7075 fixed the CLI's human-readable "Removed" line to require both `--apply` and `--prune`, but the JSON `vendor.Plan` had no field distinguishing a preview pruned list from an actual deletion, so a scripted or MCP consumer reading `applied: true` plus a populated `pruned` array could draw the same false conclusion the text fix closed for humans. `vendor.Plan` gained a `prune` bool (from `v.opts.Prune`); `writeVendorPlan` and the MCP formatter (`internal/hook/format_output.go`'s `formatVendor`) both key their "removed" vs. "would remove" wording on `applied && prune` rather than `applied` alone. `formatVendor`'s pruned-files block previously said "No longer in the closure" any time `pruned` was non-empty, with no regard for `applied`/`prune` at all — an agent driving vendor via MCP with `apply=true` and no `prune=true` saw files listed as gone from the closure with zero indication they were still on disk. This is a machine-readable output contract change: `ethos vendor --json` and the `vendor` MCP tool now both emit a `prune` field alongside `pruned`, and a script or agent reading either output must check `prune`, not just `applied`, before assuming files were removed. (ethos-823n, ethos-gy40)

## [4.14.0] - 2026-08-19

### Fixed

- **`make dev` and `make undev` guards never actually guarded, and `make dev` now retargets a stale symlink.** There is no `.ONESHELL` in the Makefile, so each recipe line is its own shell and the `@if ...; exit 0; fi` guards ended only their own line — make then ran the very commands they were meant to skip. Demonstrated: a second `make dev` printed "plugin cache already symlinked" and then moved the symlink *into* the existing `.bak` directory, leaving a stray `<version>.bak/<version>` link (the real backup survived); `make undev` outside dev mode printed "not in dev mode" and then ran `rm` against the real cache directory, failing the target with "Is a directory". Both are now single-shell recipes. `dev` additionally distinguishes three states rather than two, because after the `plugin/` move a leftover symlink is actively broken rather than merely redundant: a link created before the move points at the repo root, where there is no `hooks/`, so every `${CLAUDE_PLUGIN_ROOT}/hooks/*.sh` silently fails until someone thinks to run `make undev` first. A link already pointing at `$(CURDIR)/plugin` is a no-op, a link pointing anywhere else is retargeted in place (leaving the existing `.bak` alone), and only a genuine directory is ever backed up. `undev` now refuses with a remedy instead of half-restoring when `.bak` is missing.
- **L4 scenarios ran every case with `--bare`, so no scenario ever observed ethos.** `--bare` strips exactly the mechanisms ethos uses to inject context — the `SessionStart` hook, `.claude/agents/*.md`, CLAUDE.md — so `empty-repo` (the only scenario that shipped) proved the Claude Code baseline and nothing else; `cmd/e2e-attribute`'s `## Personality`/`## Writing Style`/`## Talents`/`## Team:` buckets were structurally guaranteed to read zero. Scenarios now declare `hermetic: bool` (default `true`, so `empty-repo` is unchanged); `hermetic: false` drops `--bare` and runs a real session against `repo_fixture`. A new `fixtures/ethos-loaded` + `scenarios/ethos-loaded.yaml` scenario carries one minimal ethos identity, personality, writing style, talent, and single-member team through the pipeline. Two supporting fixes were required for the proof to be real rather than coincidental: `_invoke_claude` now sets `ETHOS_REPO_ROOT` for non-hermetic scenarios, so `StoreRepoRoot`'s walk-up can't escape the throwaway fixture copy and silently grade the wrong tree; and `make test-e2e[-smoke]` now builds `.tmp/e2e-bin/ethos` from the checkout under test and puts it first on the caged subprocess's `PATH`, so the hook runs the code in this PR rather than whatever `ethos` happens to be installed globally. `cmd/e2e-attribute` also gained `messages_text_bytes`/`messages_attribution`: Claude Code has no top-level field for hook-injected `additionalContext`, so it lands as an extra message rather than as part of `system` — the existing `system_attribution` bucket could never have found it, hermetic or not. See `docs/design-e2e-test-framework.md`.

### Added

- **`ethos-self` L4 scenario** (`tests/e2e/scenarios/ethos-self.yaml`, `tests/e2e/fixtures/ethos-self/`): a non-hermetic scenario that copies this checkout's own real `.punt-labs/ethos/` (identities, personalities, writing styles, talents, roles, teams, agent stubs), `.claude/` (settings.json, every generated `agents/*.md`), and `CLAUDE.md` — not a synthetic minimal fixture like `ethos-loaded`, but the actual wire payload a developer's `claude` session on this repo carries today. Baseline capture: 388,454 total bytes. `cmd/e2e-attribute`'s marker-based slicing only recovers `## Personality` (1,882 bytes) and a combined `## Writing Style`-and-later bucket (72,869 bytes) from the hook's `additionalContext` message — the `## Team:` and `## Working Context` sections the hook itself emits (confirmed via direct `ethos hook session-start` invocation, ~165KB of `additionalContext`) do not appear in the captured wire payload, most likely truncated somewhere between hook stdout and the outgoing request. This is a measurement gap for a follow-up, not something this scenario's own scope covers.
- **L4 Wire Observability test tier** (`tests/e2e/`): a real `claude --print` subprocess driven against a local mock-upstream LiteLLM proxy, so Claude Code's actual outgoing wire payload can be observed without spending Anthropic tokens or requiring an API key. Scenario discovery is a file drop — `pytest_generate_tests` in `tests/e2e/conftest.py` globs `tests/e2e/scenarios/*.yaml` at collection time, so a new scenario needs zero `conftest.py`/Makefile/workflow edit. Token/payload profiling (`type: token`) is the first scenario type, carrying three assertions per capture: structural shape, a payload-size ratchet, and a nine-pattern credential/PII scan. `make test-e2e-smoke` (every push) runs the fast smoke scenario; `make test-e2e` (per-release) runs the full sweep. `cmd/e2e-attribute/` is a Go skeleton that slices a captured system prompt by the `internal/hook/persona.go` markers and reports byte-level attribution (system prompt, tool schemas, messages) — token counts and baseline diffing are explicitly deferred pending the tokenizer decision (`docs/design-e2e-test-framework.md` §6). `make lint` now also runs `ruff check`, `ruff format --check`, and `mypy --strict` against `tests/e2e/` on every commit. See `docs/design-e2e-test-framework.md`.

### Changed

- **The shippable plugin surface moved to `plugin/`, so a marketplace install fetches only the plugin.** `.claude-plugin/`, `commands/`, and `hooks/` now live under a single `plugin/` directory, which lets the marketplace entry use Claude Code's `git-subdir` source (`"source": "git-subdir"`, `"path": "plugin"`). That source is a blobless partial clone plus a `sparse-checkout set --cone`, so an install stops fetching whole directories: `cmd/`, `internal/`, `tests/`, `test/`, `docs/`, `scripts/`, `research/`, `.github/`, `.beads/`, and this repo's own `.punt-labs/` working data and `.claude/` dev config are all absent. Measured against this branch on GitHub: 52 files / 1.2 MB of working tree (2.1 MB including `.git`) versus 1,662 files / 16 MB (20 MB including `.git`) for an equivalent shallow full clone — a 32x file-count and 13x working-tree reduction. Note that cone mode always materializes the files sitting in the *repo root*, so roughly 1 MB of root-level documents (`DESIGN.md`, `CHANGELOG.md`, `prfaq.pdf`, `prfaq.tex`, `AGENTS.md`, `README.md`) still travel with an install; `plugin/` itself is only 156 KB. Shrinking that remainder means moving root documents into a subdirectory, which this change does not attempt. Nothing in the surface reaches outside itself at runtime — the MCP server is the `ethos` binary on `PATH`, and every hook script depends only on `$HOME`, that binary, and `$REPO_ROOT/.punt-labs/ethos/enabled` — and `${CLAUDE_PLUGIN_ROOT}/hooks/*.sh` in `hooks.json` stays correct because the whole `hooks/` directory moved together. Two consequences for anyone working in this repo: the `hooks` Go package moved with the scripts it embeds (an embed directive cannot reach above its own package directory), so its import path is now `github.com/punt-labs/ethos/plugin/hooks`; and `make dev` now symlinks `$(CURDIR)/plugin` rather than `$(CURDIR)`, because `CLAUDE_PLUGIN_ROOT` has to be the same directory the marketplace would check out. `SealIdent`/`TrailerIdent` and the hook scripts' own header comments deliberately keep their pre-move `hooks/...` spelling: the idents are frozen tokens written into every `.git/hooks` section ethos has ever installed and `doctor` matches an installed section by exact ident, and the header comments are still the correct plugin-root-relative paths, so leaving them alone also keeps the embedded scripts' drift fingerprints stable. No user-visible behavior change; existing installs are unaffected until the marketplace entry is repointed.
- **Test pyramid renumbered, dependency-escalation order.** The former L4 (Agent Behavioral) is now **L5 (End-to-End Agent)**; the newly-landed E2E/wire-capture tier is **L4 (Wire Observability)**, not L6 — L4 now needs no API key and no live Anthropic spend, so it sits below L5, which does. L2 renamed CLI Behavioral → **CLI Behavior**; L3 renamed MCP Integration → **MCP Server Behavior**. See `docs/testing-strategy.tex` and `docs/testing-roadmap.md`.

### Removed

- **Sprint Team Integration (formerly L5)**, retired without ever being implemented — no `test-sprint` target, no fixture repo, no CI job ever existed under that name. See `docs/testing-roadmap.md`'s Summary table.
- **Dead submodule residue: the empty `.gitmodules` and four no-op `submodules: recursive` checkout directives.** `#100` mounted `punt-labs/team` at `.punt-labs/ethos` as a submodule; `#334` vendored that content into the tree as ordinary tracked files and deleted the stanza from `.gitmodules` — but git leaves the now-zero-byte file behind, so the repo has carried a tracked, empty `.gitmodules` ever since. It declared no submodule, and there are no gitlinks (mode `160000`) anywhere in the tree, so `git submodule status` was already silent; the file's only effect was to make automated scans report this repo as "has `.gitmodules`, no parseable url" and to invite the false conclusion that a broken or SSH-pinned submodule was here. The matching `submodules: recursive` inputs on `actions/checkout` in `test.yml` (three jobs) and `behavioral.yml` (one) were no-ops for the same reason. Purely internal hygiene — no behavior change, and **not** a keyless-clone fix: the submodule was HTTPS (`https://github.com/punt-labs/team.git`) for its entire life, and a keyless `git clone --recurse-submodules` of `main` succeeded (rc=0) both before and after this change. The vendored `.punt-labs/ethos/` tree is untouched — it is this repo's own repo-local resolution layer (documented as git-tracked in `CLAUDE.md`'s Storage Layout, and `@`-imported by it), not submodule leftovers. The legacy-submodule instructions in `AGENTS.md` are likewise retained: that layout is still supported for consumers via DES-051's two-layer fallback.
- **`tests/token-harness/hello/`**, the ad-hoc L4 (wire-observability) proof-of-integration harness. Every one of its assertions (structural shape, the 700KB payload ratchet, the nine-pattern secret scan) carries forward unchanged into the new `tests/e2e/scenarios/empty-repo.yaml` smoke scenario — no signal regression. `make test-tokens-hello` and the `token-harness-hello` CI job are replaced by `make test-e2e-smoke` and the `e2e-smoke` CI job.

## [4.13.1] - 2026-08-12

### Fixed

- **Hardcoded "You report to Claude Agento (COO/VP Engineering)" line in every generated agent file (#457, ethos-5r7v).** `internal/hook/generate_agents.go`'s `buildAgentFile` wrote an unconditional literal into every `.claude/agents/<handle>.md` regardless of the team's actual `reports_to` graph — every team using ethos got the same wrong reporting-line baked into every subagent's system prompt. Two tests (`generate_agents_test.go:253,849`) pinned the literal as expected output, which is why `make check` stayed green while the bug shipped. Fix introduces `deriveReportsToTargets` reusing `deriveAntiResponsibilities`'s existing `c.From == roleName && c.Type == "reports_to"` walk (`generate_agents.go:308`), and `renderReportsToLine` mirroring `subagent_start.go:864`'s `resolveParentLine` shape. Zero outgoing edges drop the line (matches the same file's other empty-section behavior at `:566`); multiple edges join via `joinWithOxford`; a target role with no occupying member or a failed identity load warns to stderr with both endpoints (`edge from %q to %q: ...`) and skips, mirroring `deriveAntiResponsibilities`'s own `roles.Load` handling at `:327-331`. Every stale generated agent file self-heals on the next `SessionStart` — no migration step (`generate_agents.go:164-168` writes only on content diff). See `docs/design-issue-457-reports-to.md` and `docs/audit-hardcoded-team-strings.md`.

## [4.13.0] - 2026-08-09

### Added

- **`ethos doctor` detects stale git hook content.** `internal/doctor.CheckHookCurrency` compares a repo's installed seal/trailer hook section, byte-for-byte after line-terminator normalization, against what the running `ethos` binary would install today from `hooks.PreCommit`/`hooks.CommitMsg` — no version stamp, no persisted manifest, just a direct compare against the same `go:embed` source `internal/enable` already chains in. `RunAll` gains two new unconditional "Seal hook currency"/"Trailer hook currency" results (PASS on nothing-installed or current, FAIL on a fingerprint mismatch or truncated section, WARN on drift), independent of the `enabled` marker and of the existing `CheckSealHook` presence/active check. Closes a real gap: PR #415 (`5b80bff`) replaced `commit-msg.sh`'s buggy reverse-sort session-resolution fallback with a call to `ethos hook commit-trailers`, but `punt-kit`'s installed hook was found nine days later still running the pre-#415 script verbatim — well-formed, correctly fingerprinted, and actively producing trailers, so nothing in `doctor` flagged it. `internal/githook` gains two new exported functions backing the check: `ExpectedSection` (the canonical section bytes for a tag, exported from the former `sectionBytes`) and `InstalledSection` (the on-disk section for a tag, factored out of `stripSection`'s existing scan so `stripSection` becomes find-then-delete and `InstalledSection` becomes find-then-keep — one scanner, two callers). The four hook tag/ident constants move from `internal/enable`'s unexported `sealTag`/`sealIdent`/`trailerTag`/`trailerIdent` to exported `hooks.SealTag`/`SealIdent`/`TrailerTag`/`TrailerIdent`, so `doctor` and `enable` share one copy instead of drifting (the `ethos-2ol1` shape of bug). See `docs/design-hook-drift-detection.md`.

### Fixed

- **Delegation lifecycle and attribution (ethos-14r7, ethos-5jsf).** `internal/hook.dispatchTierB` (the `MISSION_ID`-env dispatch path) now re-checks the mission's status the same way `readActiveMissionForDispatch`'s `staleBindingReason` already does for the active-mission sidecar — once right after loading the contract, and again immediately before writing the delegation skeleton while holding the mission and delegation locks, closing the TOCTOU window against a concurrent close. A `MISSION_ID` naming a closed, failed, escalated, or abandoned mission now falls through to Tier A (spawn allowed, no delegation written) instead of filing a post-close record under a mission whose results are already in — the mechanism behind two of the three stuck-open delegation records Bugbot/Copilot found on PR #358's freeze (`d-2026-07-22-043`, `d-044`, both created after their mission's `closed_at`). `mission.Store.Close` now takes a new `AcquireMissionLockExclusive` around its delegation sweep (when the mission has a repo-tree footprint), waiting for any in-flight `dispatchTierB` to finish before the sweep enumerates `delegations/`. The MCP `mission create` method (`handleCreateMission`) now rebinds the session's active-mission sidecar the moment a fresh mission is minted, mirroring the CLI's `bindDispatchedMission` — closing the third stuck-open record's mechanism (`d-040`, filed under the previous mission because the sidecar had not yet been rebound) on the MCP surface. See `docs/design-delegation-lifecycle.md`.

### Security

- **Stopped tracking the leaked quarry capture, `.punt-labs/quarry/captures/session-c7e50ab0.md`.** A raw quarry session-transcript capture — runtime dev-tool state, not source — was committed and pushed to this public repo's `origin/main` via release commits c5764fb (#359) and 7759dd5 (#418, pkit-kcps). `.gitignore` gains `.punt-labs/quarry/captures/`, matching the same rule already in `punt-labs/{biff,lux}`'s `.gitignore`, and the file is `git rm --cached` in this commit. **This does not purge the leak**: `git rm --cached` only stops future tracking — the blob itself is still fully present in commits c5764fb and 7759dd5 on public `origin/main` and in any clone or fork made before this fix, exactly like the two other capture files below. `session-c7e50ab0.md` and the two capture files already removed from the tree by #352 (`session-ca0bdb10.md`, `session-f8f75233.md`) are now in the identical recoverable-from-history state, pending the same purge. Content review: `session-c7e50ab0.md` was scanned for GitHub PATs, AWS keys, JWTs, and private-key markers before this was treated as routine repo hygiene rather than a credential-rotation incident — none found; the transcript contains internal operational directives (mission/bead IDs, agent handles), not secrets. Bead `pkit-kcps` tracks the full remediation, including the still-open Phase 3 `git filter-repo` + force-push history purge for all three files — an operator-gated action, out of scope for this PR.

### Removed

- **`ethos team migrate`.** Removed by operator ruling (`ethos-mvum`). The command existed to move Punt Labs' own internal repo fleet off the legacy `.punt-labs/ethos/` submodule pattern onto the bundle layout -- a real, one-time need that did not warrant a permanent, `--apply`-flagged CLI surface. It shipped a P0 (`git submodule deinit -f` silently destroyed untracked mission records, `ethos-0s2i`) and a P2 (no warning that it restructures the repo, `ethos-fblk`), both closed won't-fix. No replacement command exists: the legacy submodule pattern keeps working unchanged, since the resolver already falls back to two-layer behavior (repo-local → global) whenever `active_bundle` is unset (DES-051). See DESIGN.md's DES-051 reversal note.

## [4.12.0] - 2026-08-07

### Added

- **Mission staleness signal and `Store.ForceReleaseWriteSet`.** Fixes ethos-9x07 (P1): a mission with an overly broad `write_set` and no visible activity for six days blocked all new mission creation touching the same tree in a real, concurrent-repo incident, and the leader had no way to check whether it was safe to `mission abandon` (delegations may exist) or get unblocked at all. `mission.Staleness` computes a mission's true last-activity age from the event log, not just `updated_at` (which `AppendReflection` never touches). `Store.ForceReleaseWriteSet`, modeled on `Store.Abandon`, is a leader-invoked, audited operation that marks a mission's `write_set`/`extract_into` claim released from admission control (`WriteSetReleasedAt`) without clearing the fields themselves, touching its status, or fabricating a verdict -- staleness stays a judgment input, never an automatic gate, per this project's write-sets-are-a-convention design (`prfaq.tex`). This PR ships the store-level mechanism and its tests; the CLI (`ethos mission force-release-write-set`) and MCP surface land in a follow-on. See `docs/mission-force-release-write-set.md`.

### Fixed

- **Handle-overlap advisory no longer fires on non-intersecting write_sets.** `ethos mission create`'s advisory warning (ethos-z69l) fired whenever a worker/evaluator handle appeared on any other open mission, even when the two missions' `write_set`s shared no files -- a false positive (ethos-swoh). It now also checks that the two missions' `write_set`/`extract_into` declarations actually intersect (`internal/mission.WriteSetsConflict`, reusing the existing segment-prefix admission-control rules) before warning.

## [4.11.0] - 2026-08-06

### Added

- **`ethos mission abandon <id> --reason <text>`.** Retires a mission that was created but never had a worker spawned against it (zero delegations, zero results for any round) — a real problem tonight: a stale open mission with a broad `write_set` permanently blocks any new mission whose `write_set` overlaps it, and `ethos mission close` correctly refuses without a result artifact, leaving no legitimate recovery path. Abandon is a new, separately-gated command, not a bypass of `close` — it fails closed (refuses, does not silently skip the check) when run outside a repo checkout, since the delegation gate can't be evaluated without a resolved repo root. See `docs/mission-abandon.md`.
- **DES-069: verifier spawns deny in-repo MCP write tools; every MCP grant is classified.** `internal/hook/pretooluse.go` now denies `ethos identity` calls with `method=create` and the z-spec `check`/`model_check`/`test`/`animate` tools outright in verifier spawns (`ETHOS_VERIFIER_ALLOWLIST` set), before any allowlist path check — a deny rather than a path map, so it needs no knowledge of the target path and cannot fail open. `cmd/validate-content` now requires every `mcp__` tool granted in any role's `tools:` list to be classified as read-only, writes-outside-repo, or writes-in-repo; an unclassified grant fails `make check`. `write_set` remains a worker-side contract term, not a mechanical gate — documented in `docs/workflow.md` and `CLAUDE.md`. See `docs/mcp-write-set-gap.md` and DESIGN.md's DES-069.
- **`ethos seed` deploys three review-checklist agents.** A new
  `internal/seed/sidecar/agents/` category deploys `code-reviewer`,
  `silent-failure-hunter`, and `invariant-completeness-reviewer` to a
  repo's `.claude/agents/` (DES-070) — personaless, structured-output
  Claude Code subagents for local review, ported near-verbatim from the
  `pr-review-toolkit` plugin's two agents plus the invariant-completeness
  checker this repo already wrote ad hoc. They deploy only when `ethos
  seed` runs inside a repo (a repo-local `.claude/agents/` destination,
  not the global `~/.punt-labs/ethos/` root) and are tracked in the seed
  manifest like every other seeded category, so a hand-edited agent
  scope survives the next `ethos seed`. `ethos doctor`'s orphaned-agent
  check no longer flags them — they carry no team membership by design.

## [4.10.0] - 2026-08-02

### Added

- **Specialist sub-agents get scoped MCP tool access.** Every specialist role now grants the inbound MCP set — quarry memory + search (`find`/`remember`/`show`/`ingest`/`use`/`status`/`list`), biff `plan`/`read_messages`, and ethos `identity`/`session` (the documentation-only `tech-writer` role omits `identity` — with no Bash, the MCP tool would be its only route to ethos-mediated identity creation) — so a dispatched specialist can use its own agent-scoped memory, set its plan, and resolve its session-bound identity in its own session rather than only via the Bash CLI. The formal-methods roles (`z-specialist`, `b-specialist`) additionally get the z-spec toolchain. Outbound and coordination tools (biff write/wall, beadle, GitHub, mission dispatch, lux) stay leader-only, withheld from every specialist role.

### Fixed

- **Generated specialist agents now state which tools are actually theirs.**
  Each generated `.claude/agents/<handle>.md` carries a short note that only the
  tools in its `tools:` list are callable, and that it should ignore the MCP
  server usage instructions Claude Code injects for every connected server
  (github, vox, and others) regardless of an agent's grants. This counters a
  harness behavior — server instructions are keyed to *connected servers*, not
  the per-agent tool allowlist — where a scoped specialist reads guidance for
  tools it cannot call. The agent-definition docs (`agent-definitions.md`,
  `agent-identity-spec.tex`) were corrected to match the generator's actual
  body-assembly output.

- **Gitignore coverage for `.punt-labs` machine-local files is semantic,
  canonical, and fail-closed (`ethos-8s2z`).** `ethos enable`, `setup`, and
  `vendor --apply` now decide whether machine-local files are ignored with `git
  check-ignore` rather than an exact string match, so a repo already carrying
  the canonical `.punt-labs/**/*.local.*` rule is recognized and the narrow
  per-file rule is never re-appended (previously `setup`/`vendor` could re-add
  it and dirty the tree). Coverage is fail-closed: it probes a **set** of
  representative paths — including a non-ethos subtree and a non-`.yaml`
  variant — and treats the tree as covered only when **every** probe is ignored,
  so the legacy narrow `.punt-labs/ethos/**/*.local.yaml` rule that earlier
  releases advised no longer masks an unignored `vox` or `beadle` secret. A
  match counts only when its ignoring source travels with the repo — a
  `.git/info/exclude` or `core.excludesFile` entry is rejected — so a per-clone
  exclude cannot suppress writing the committed rule. `enable`, `setup`,
  `vendor`, and `doctor` share one exported `LocalIgnoreRule` constant, so the
  rule `doctor` advises and the rule the write path emits cannot drift apart,
  and `doctor`'s tracked-secret scan now covers the whole `.punt-labs/**/*.local.*`
  tree — a committed `vox` or `beadle` `.local` secret FAILs `doctor` by name,
  not just an ethos one. The same fail-closed probe-set check now also guards
  the DES-058 live-zone rule (`.punt-labs/**/local/**`): a probe set that
  includes the top-level zone means a repo whose `.gitignore` covered only
  nested tool subtrees (`.punt-labs/*/local/**`) now gets the canonical
  `.punt-labs/**/local/**` written, where before the live audit/mission files
  under `.punt-labs/local/` stayed stageable. The repo `.gitignore` carries a
  single canonical `.punt-labs/**/*.local.*` rule covering every tool subtree's
  `.local.*` secrets and config, alongside `.punt-labs/**/local/**` for the
  DES-058 live zone.

## [4.9.0] - 2026-07-31

### Added

- **Self-standing repos: repo-authoritative resolution, `ethos vendor`, and
  the ext `.local` split (DES-057, ethos-ni0y).** A repo that vendored a
  partial identity set was not self-standing: the global fallback quietly
  supplied whatever the repo lacked, so the gaps were invisible and a fresh
  checkout without `~/.punt-labs/ethos/` would resolve differently. Three
  pieces close that, shipped together.

  `resolution: layered | repo-only` in `.punt-labs/ethos.yaml`, a sibling of
  `active_bundle`. Unset means `layered` — byte-identical to before. Under
  `repo-only` the global layer leaves every read (identity lookup, the
  attribute chain, roles, teams, and extensions) and writes route to the repo
  layer, because a write to global that no read can see is worse than a
  refusal. A reference the repo does not hold becomes a hard error naming
  every miss at once and the file each one should occupy, rather than a
  warning nobody prints. `whoami` exits non-zero and says which setting
  suppressed the fallback; agent generation fails the affected agent;
  `ethos doctor` is the authoritative completeness gate; session-start
  degrades to the human identity so a live session is never bricked.

- **`ethos vendor [handle...]`** snapshots a complete, resolvable identity set
  into `.punt-labs/ethos/`. It follows references to a fixed point, including
  the teams an identity belongs to and *those* teams' other members — the edge
  that pulls in people reachable no other way, and without which a vendored
  team names members the set does not contain. Because that edge pulls the
  connected component of the team graph, vendoring one identity in a dense org
  can vendor most of the roster, so the command plans by default, reports the
  blast radius, and writes only under `--apply`. It refuses (non-zero) to copy
  an extension key whose *name* reads as a credential — values are never
  inspected — with a per-key `--allow-ext-key` override and no blanket force.
  A `.vendor.yaml` manifest records what was copied, which is what makes an
  omitted extension detectable at all. Flags: `--team --all --to --prune
  --dry-run/--apply --json --allow-ext-key`. `ethos export` is unchanged; the
  two do different jobs. Also available as the `vendor` MCP tool.

- **`<handle>.ext/<namespace>.local.yaml`**, an optional companion to each
  extension namespace for secret or machine-specific values, mirroring
  `.envrc`/`.envrc.local`. Reads return base overlaid with `.local`; writes
  target one file, so `ethos ext set` cannot fold a `.local` value into the
  committable half, and `ethos ext set --local` writes the companion. Vendor
  always skips `.local` by name. `ethos vendor` and `ethos setup` add the
  gitignore rule, and `ethos doctor` fails if a `*.local.yaml` is already
  git-tracked — gitignore does not untrack. This is a git-exclusion mechanism,
  not a vault: the merged view still reaches the model at runtime.

### Fixed

- **Five mission and audit-lifecycle correctness fixes (`ethos-qy7k`,
  `ethos-7vo3`, `ethos-pobi`, `ethos-t2lb`, `ethos-u4kq`).**

  - Result submission and the cross-mission write-set overlap check now honor
    the glob semantics a `write_set` entry declares — a contract claiming
    `docs/**` accepts a result naming a file under `docs/`, and two open
    missions whose globs overlap (`docs/**` and `docs/a.md`) now correctly
    conflict at admission instead of both being admitted. A write-set entry
    made only of glob metacharacters (`**`, `*`, `?`) is rejected, since it
    would claim the whole tree. The PreToolUse verifier allowlist, built from
    the same write-set, honors globs too — and a target carrying a `..` segment
    is contained by nothing, so a glob entry can no longer authorize a write
    outside the repo (`ethos-qy7k`).
  - `mission create` and `mission dispatch` bind the session to the mission
    they just named, so an in-session `Agent()` spawn files its delegation
    record under that mission rather than a stale `mission claim` binding; a
    rebind is reported on stderr, and a spawn against a mission that has since
    closed warns and runs untracked. A dispatch binding files delegations but
    does **not** stamp commit trailers — those require an explicit `mission
    claim` — so dispatching work to a worker no longer tags the leader's own
    later commits (`ethos-7vo3`).
  - The commit-msg hook stamps the `Mission`/`Delegation` trailers of the
    session that is committing, resolved through `ETHOS_SESSION` or the Claude
    process tree, instead of the most recently dated session on the machine.
    An unresolvable session gets no trailer (`ethos-pobi`).
  - `mission pipeline instantiate --var` values holding several paths expand
    into distinct `write_set` entries, each admission-checked on its own;
    `dispatch --write-set` and `--extract-into` likewise split on commas **or**
    whitespace (not commas only), and any value that splits prints the
    resulting entries to stderr (`ethos-t2lb`).
  - Identity resolution refuses an ambiguous match instead of returning an
    arbitrary one: two identities sharing an email or GitHub handle now produce
    `ambiguous identity: N matches …` naming every candidate (`ethos-u4kq`).

- **Pre-commit audit seal no longer reports sealed mission-log lines as lost
  (`ethos-q6e2`).** The vacuum cross-check warned "unsealed mission-log lines
  were lost" whenever a mission's live log was absent, without consulting the
  sealed watermark. The live zone is per-checkout by design while sealed chunks
  are git-tracked and travel, so every checkout that had not written the log —
  a worktree, a fresh clone, a second machine — reported loss for every mission
  a long-lived session had ever touched, on every commit. **No audit data was
  ever lost:** every warned mission's live tail sat at or below its sealed
  watermark, and the lines were already committed in `.punt-labs/ethos/`. A
  sealed chunk, or a frozen pre-DES-058 `log.jsonl`, is now taken as proof the
  lines survived; the genuine-loss case — a mission the session is bound to
  that sealed nothing and has no live file — still warns. The session roster now
  records the checkout that wrote it, so the live probe follows the recorded
  writer rather than whichever checkout is committing; a checkout that deleted
  the writer is now distinguishable from one that never wrote there, making the
  guard strictly stronger. `ethos session purge` used the same predicate and
  could mint a permanent flagged loss tombstone for a session that lost nothing;
  it no longer can.

- **Four mission/hook friction defects (ethos-jawp, ethos-72wj, ethos-qvbh,
  ethos-c0yp).**

  - *Commit-msg trailers tagged unrelated commits (ethos-jawp).* The
    `commit-msg` hook keyed its `Mission:`/`Delegation:` trailers off the
    delegation-binding sidecar, which was never cleared, so a stale binding
    from an earlier session tagged unrelated T4 commits. The fallback now
    gates on the active-mission sidecar (`mission claim` writes it; `mission
    release` and terminal transitions clear it), and a new
    `ClearDelegationBinding` runs on release and close so bindings stop
    accumulating. The delegation is tagged only when its binding names the
    active mission. `mission close` clears the active-mission sidecar too, on
    every terminal status — otherwise a close without an explicit `mission
    release` left the trailer gate open on the closed mission. Each sidecar is
    cleared only when it names the mission that closed, so a claim on another
    open mission survives. Session discovery in the hook reads one path per
    line instead of word-splitting `find` output, so a `$HOME` containing a
    space no longer loses the sidecar, and both sidecar lines are stripped of
    whitespace so a CRLF or hand-edited file still matches. The clear is
    advisory and never fails a close, but it now prints one stderr line per
    genuine failure — an unresolvable session, an unreadable sidecar — because
    each of those leaves the trailer gate open on a closed mission. The
    ordinary "nothing to clear" states stay silent. Both close surfaces do
    this: the sidecar logic lives in `mission.ClearMissionBindings` next to the
    sidecar readers, and the MCP close method calls it too. Closing via MCP
    previously skipped the cleanup entirely, so the friction the CLI fix
    removed was still live on the other surface. On the MCP path the close has
    already happened, so a cleanup failure comes back as a `warnings` array on
    the successful result rather than turning the call into an error — one
    entry per cause, matching the log and show payloads. `formatMissionClose`
    renders it under a `Warnings:` header; it previously emitted a bare
    summary line with no context, so a warning on the close result would have
    reached no rendered surface at all.

  - *Stub agent install no longer shadows the generator (ethos-72wj).*
    `InstallAgentDefinitions` unconditionally copied legacy stubs from
    `.punt-labs/ethos/agents/` over `.claude/agents/` — the copy-from-agents
    path DES-026 rejected — double-writing and leaving a sticky stub for any
    handle the generator owns. It now consults `GeneratedAgentHandles`
    (agent-kind team members minus the main agent) and skips those stubs;
    non-generated stubs still copy. The install fails closed when that
    ownership lookup errors: a nil owned-set means "copy every stub", so
    falling through would have restored the clobber on exactly the path where
    ownership is unknown. It installs nothing and says so instead — the
    generator writes the authoritative files, and no stub beats a stub
    shadowing a generated one. A nil set from a *successful* lookup is
    unchanged and still copies everything: it means the generator owns nothing.
    The repo's committed `.claude/agents/` data churn and the
    commit-vs-gitignore version-skew question are tracked separately, pending
    an operator decision.

  - *Reflection `mission:` field and `advance` recommendation (ethos-qvbh).*
    Result required a validated `mission:` field but Reflection rejected it —
    an asymmetry between the two sibling artifacts. Reflection now requires a
    pattern-validated `mission:`, cross-checked against the target mission on
    both the append and read paths (symmetric with Result; the strict
    `KnownFields` decoder is unchanged). The reflection `recommendation` enum
    also accepts `advance` — a non-terminal synonym of `continue` that echoes
    the `ethos mission advance` verb. Reflections written before the field
    existed have no `mission:` key, so the read path back-fills a blank field
    from the containing mission directory; an explicit mismatch is still a hard
    error, and the submission path still requires the field.

  - *`inputs.bead` deprecation warning scoped to user submission
    (ethos-c0yp).* The warning was a decode side-effect, so it fired for every
    mission the write-set conflict scan loaded — including an unrelated legacy
    closed mission — printing on every `create`/`dispatch`. It now fires only
    where the user submits a contract (`mission create`, MCP create, `mission
    lint`); `dispatch` and pipeline instantiate build `Inputs{Ticket}` and
    never warn. The `bead`→`ticket` aliasing, both-set rejection, and
    marshal-emits-`ticket` behavior are unchanged.

- **Delegation records are path-redacted at write time (ethos-ersr,
  ethos-n4np).** The Tier B skeleton writer put `prompt.md` and `record.yaml`
  on disk with `$HOME` and the repo root intact. The mission tree is
  git-tracked and routinely pushed to a public repo, so thirteen committed
  prompts named the operator's home directory and machine layout. The
  substitution the audit lines already applied (`$HOME` → `~`, `<repoRoot>` →
  `<repo>`) now runs on the prompt body, every operator-supplied record field,
  and a delegation's close reason. It runs inside `WriteDelegationSkeleton`
  rather than at the dispatch call site, so no future caller can write an
  unredacted prompt by skipping a step. Resolving `$HOME` is a precondition,
  not a best effort: a home directory ethos cannot name is one it cannot
  redact, so the write is refused and the PreToolUse dispatch turns that into
  a spawn refusal rather than completing the write unredacted.

- **Audit lines redact message content and addresses, not just paths
  (ethos-ggtu).** Redaction rewrote `$HOME` and the repo root and nothing
  else, so a full outbound email body plus its recipient, and a recipient
  address inside a `CronCreate` prompt, passed through into the sealed
  git-tracked record and were pushed to a public repo. Two name-based passes
  now run at the write path. Content-composing tools reduce to a keep-list —
  `send_email` and `reply_message` keep their subject and nothing else; the
  contact tools (`add_contact`, `remove_contact`), which compose nothing but
  carry a person's name and address, keep nothing at all — so a `cc` or
  `reply_to` added to a tool later is redacted the day it appears rather than
  the day someone remembers to extend a list. A recipient-shaped field is
  reduced whole once its value contains an address, so a display name does not
  survive beside a redacted one. Prompt-bearing fields — including a
  `find_contact` query — get an address sweep; structured fields such as a
  `file_path` or a Bash `command`, and agent-name recipients that carry no
  address (a biff `to`, a `SendMessage` `recipient`), are untouched, so a line
  with nothing to redact keeps the bytes it had before. Both passes run *before* `tool_input_hash`, so the hash
  is over the stored form and the DES-052 cross-machine collision check still
  holds. A line that lost content carries `redacted: true`, matching the
  marker the hand-redacted lines already use.

- **SubagentStart binds the frozen-evaluator gate by `(mission_id, role)`,
  not by an evaluator-handle scan (ethos-z69l).** The gate matched the
  spawning subagent against the evaluator handle of *any* open mission, so a
  handle that was worker on one open mission and evaluator on another got
  bound as the other mission's frozen verifier whenever it was spawned — even
  when it was dispatched (carrying its own `MISSION_ID`) to *work* its own
  mission. The misbound spawn then enforced the wrong mission's write-set and
  refused every file in its actual write-set. The hook now reads the spawn's
  declared `MISSION_ID` and applies the gate only when that one mission is
  open and names the subagent as its evaluator; a spawn serving the declared
  mission in any other role takes the normal persona path. DES-033 is
  preserved: a genuine verifier spawn on a drifted pinned hash still refuses.
  `ethos mission create` now also prints a non-fatal advisory when a new
  contract's worker/evaluator handle overlaps an open mission's handles,
  naming the colliding mission and handles so the collision is visible before
  a spawn can misbind.
- **Isolated-worktree sub-agents now run `make check` against their own
  worktree, not the main checkout (ethos-n4tk).** The generated PostToolUse
  `Write|Edit` hook ran `make check` in `$CLAUDE_PROJECT_DIR`, which always
  names the main repo. A sub-agent spawned with `isolation=worktree` edits
  files in its own linked worktree, so the gate ran blind to those edits and
  blocked on unrelated failures in the main tree. When the edited file path is
  known, the hook now resolves the repo root from the file
  (`git -C <dir> rev-parse --show-toplevel`) and runs `make check` there;
  it falls back to `$CLAUDE_PROJECT_DIR` only when git cannot resolve a root
  or no file path is available.

## [4.8.0] - 2026-07-26

### Added

- **`ethos identity|role|team schema` — the field reference for each typed
  entity.** Each entity group gains a `schema` subcommand. The default output
  is a human table (`FIELD`, `REQUIRED`, `TYPE`, `DESCRIPTION`); `--json` emits
  a JSON Schema (draft 2020-12) suitable for a validator or an editor's schema
  store. A new `internal/schema` package is the single source: field names and
  required-ness are read live from the Go structs by reflection, and the
  registry overlays only descriptions, enums, type labels, and patterns. The
  CLI tables, the MCP `inputSchema`, and the seeded READMEs all render from it.
  Each entity's `--help` now points at its schema subcommand. See DES-066.

### Fixed

- **Adopt golangci-lint as the Go lint gate (Go Report Card successor).**
  `goreportcard.com` is sunset as of 2026-07-01; golangci-lint bundles the
  checks it ran (gofmt, govet, ineffassign, misspell, gocyclo) plus
  staticcheck/unused, with pinned analyzer versions so local and CI agree.
  Added `.golangci.yml` (conservative set: gofmt, govet, staticcheck, unused —
  the set the tree passes clean; errcheck/ineffassign/misspell/gocyclo deferred
  to a follow-up cleanup), wired `golangci-lint run` into `make check` and the
  CI workflow (pinned to v2.12.2), and gofmt-cleaned the 21 drifted `.go`
  files. Removed the retired Go Report Card badge from the README.
- **The role and team MCP `create` tools no longer silently drop input.**
  `role create` read only `name`, `responsibilities`, and `permissions`,
  discarding `model`, `tools`, `safety_constraints`, and `output_format` even
  when a caller sent them; it now reads all seven fields and validates `model`.
  `team create` never read `collaborations` — they arrived only via
  `add_collab`; `create` now accepts a `collaborations` array (and `add_collab`
  is retained). Each tool's `inputSchema` is generated from the schema
  registry, so it can no longer advertise a field its handler ignores. The
  seeded per-category READMEs (identities, roles, and a new teams README) carry
  a fields table checked against the registry by `validate-content`, so a stale
  table fails CI. See DES-066.

## [4.7.0] - 2026-07-26

### Added

- **`ethos seed` upgrades shipped content on re-seed while preserving local
  edits.** Seed now records an install manifest
  (`~/.punt-labs/ethos/.seed-manifest.json`) of the content hash it wrote for
  each file. A later seed upgrades a file the release has revved when the file
  is unchanged since seed last wrote it, leaves a file you have edited untouched
  (reported as `skipped (local edit)`), and reports files already current as
  `unchanged`. Previously any existing file was skipped, so a released
  improvement never reached a returning user. `ethos seed --force` still
  overwrites every file with the shipped content — now the way to discard a
  local edit. The installer runs plain `ethos seed` (no `--force`) and surfaces
  the `--force` hint when it skips a locally edited file. See DES-065.

## [4.6.0] - 2026-07-25

### Added

- **`ETHOS_LOCAL_BINARY` — install a local binary instead of downloading.**
  `install.sh` honors `ETHOS_LOCAL_BINARY=/path/to/binary` to install a
  working-tree or pre-built binary instead of fetching from the GitHub release —
  for offline/air-gapped installs and for testing a local `install.sh`. Guarded
  and fail-loud: an unreadable or empty path aborts the install.

### Fixed

- **A fresh install no longer greets new users with a red identity FAIL.**
  On a machine with no ethos identity yet (e.g. git not configured), `ethos
  doctor` reported `Human identity FAIL — no match` and the installer printed a
  circular "fix the issues, then run doctor". The human-identity check now has a
  distinct **WARN** state: a not-set-up repo (zero identities) shows
  "no identity yet — run `ethos setup`" and does not fail the run, while a real
  misconfiguration (identities present but none match) still FAILs loudly.
- **`ethos doctor` no longer FAILs a legitimately teams-only repo.** The
  identity-dir check falls back to the global identities store, but only when a
  repo-local team exists — a repo missing its identities with no repo-local team
  (e.g. an uninitialized submodule checkout) still FAILs loudly.

### Changed

- **Default team shape is now human = CEO, claude = COO.** Every bundle
  (`foundation`, `gstack`), the `sprint` seed team, `ethos setup`, and
  `ethos team activate` now produce an org where the human is CEO (apex),
  `claude` is COO, and every specialist reports to the COO — replacing the
  previous shape where all specialists reported to the architect. `ethos setup`
  binds the CEO seat to the human and the COO seat to `claude`; `ethos team
  activate` does the same when run by a human, and skips the rebind with a
  warning (leaving the human's `ethos setup` leadership intact) when run by an
  agent.

## [4.5.0] - 2026-07-25

### Added

- **`install.sh --no-plugin` (CLI-only install).** Installs the ethos CLI —
  binary, PATH, identity dir, seed, per-repo `enable`, health check — and skips
  only the Claude Code marketplace/plugin steps. For non-Claude harnesses
  (Codex, a plain terminal) and for Claude Code users whose enterprise policy
  blocks plugin installation. Pass it through the piped installer with
  `curl … | sh -s -- --no-plugin`, or set `ETHOS_NO_PLUGIN=1` for
  argument-hostile contexts. On skip, the installer prints a CLI-only success
  message (no "restart Claude Code" line) and points to `ethos setup` and
  `ethos session start`. An unknown flag is a usage error (exit 2). Design in
  DES-063 / `docs/install-cli-only.md`; codified as the punt-kit
  `install-cli-only` standard.

### Fixed

- **`ethos mission dispatch --criteria` no longer comma-shreds prose criteria.**
  `--criteria` was a single comma-separated value, so a criterion written in
  prose ("Design the flag, add tests, and update docs") was split into fragments
  in the stored contract. It is now a **repeatable** flag — pass `--criteria`
  once per criterion, commas preserved — matching how `--file` contracts author
  success criteria. `--write-set`/`--extract-into` keep comma semantics.
  Empty/whitespace-only criteria are now rejected by `Contract.Validate` (closing
  the same hole on the `--file` and MCP paths, not just the flag).
- **`ethos enable` now gitignores the DES-058 live zone and mission locks.**
  enable never ensured the consumer repo's `.gitignore` covered ethos's runtime
  write zones, so a live session's `.punt-labs/local/ethos/sessions/*.audit.jsonl`
  and `*.lock` were trackable — they got committed into release PRs and deadlocked
  `git checkout`/`pull` while a session was live (blocking releases org-wide).
  enable now idempotently adds `.punt-labs/**/local/**` and
  `.punt-labs/ethos/missions/**/*.lock`, creating `.gitignore` if absent, and
  warns (with the `git rm --cached` remedy) when such files are already tracked.

## [4.4.1] - 2026-07-24

### Changed

- **Documentation: worktree-aware store resolution.** `DESIGN.md` gains
  DES-062 (store root vs checkout root, the `ETHOS_REPO_ROOT` override, and
  the bundle-config-is-shared ruling), and the architecture and
  filesystem-integration docs describe the git-common-dir resolution that
  lets a linked worktree reach the main checkout's store. Documents behavior
  shipped in 4.4.0; no code change (bead `ethos-yofr`).

## [4.4.0] - 2026-07-24

### Added

- **`ethos setup` captures email and GitHub handle.** The interactive
  wizard now prompts for email (after handle) and an optional GitHub
  handle; the same `email` and `github` keys are accepted in `--file`.
  Both are persisted on the created human identity. The email prompt
  defaults to `git config user.email` (bead `ethos-2q0n`).
- **`ETHOS_REPO_ROOT` override** forces the repo store location when
  automatic resolution is wrong or absent, reaching every store call
  site (bead `ethos-yofr`).

### Fixed

- **`ethos setup` created identities with no email, leaving them
  unresolvable by git identity** — `ethos whoami` and `ethos session
  start` failed for a freshly set-up user on a clean machine, because
  identity resolution matches `git config user.email` against the
  identity's email field and setup never wrote one. Setup now defaults
  the email to `git config user.email`, and hard-fails with an
  actionable remedy (writing nothing) when no email can be resolved,
  rather than silently persisting an unresolvable identity (bead
  `ethos-2q0n`).
- **Store resolution fell back to the global store inside git worktrees,
  silently.** From a linked worktree (the org-standard agent-isolation
  mechanism), `.git` is a file so store resolution returned the worktree
  cwd — whose `.punt-labs/ethos/` is empty or absent — and identity and
  mission stores silently used `~/.punt-labs/ethos` instead. Missions
  created in a worktree were invisible to the main checkout and vice
  versa; `mission create` hit unresolved-attribute warnings for talents
  that existed in the repo store. Store resolution now follows the git
  common dir to the repo that owns the store (per-checkout state —
  enable/disable markers, audit chunks — correctly stays worktree-local),
  and a genuine fall back to the global store warns loudly instead of
  proceeding silently (bead `ethos-yofr`).

## [4.3.0] - 2026-07-24

### Added

- **Harness-neutral sessions: `ethos session start` and `ethos session end`.**
  A session can now be opened from any harness — Codex, a plain terminal,
  or a script — not only inside Claude Code. `ethos session start` mints an
  opaque session ID and prints an eval-able export line, so
  `eval "$(ethos session start)"` sets `ETHOS_SESSION` in the calling shell;
  `--persona <handle>` additionally exports `ETHOS_AGENT_ID` and folds the
  first `iam` into the same call. Start is idempotent: a live `ETHOS_SESSION`
  is reported and re-attached, not re-minted. `ethos session end` tears the
  session down. Inside Claude Code the SessionStart hook still creates the
  session for you, unchanged. Full design in `docs/harness-sessions.md`
  (bead `ethos-leh7`).
- **One session-resolution chain across every consumer.** Session lookup now
  follows a single documented order everywhere: `--session` flag >
  `ETHOS_SESSION` env > the Claude process-tree walk > an actionable error
  naming `ethos session start`. `iam`, `session`, `whoami`, and the mission
  commands all resolve through it, and the MCP server honors the same chain
  and the same `ETHOS_AGENT_ID` agent key — so a session declared on the CLI
  and one seen over MCP agree. `whoami` reflects a persona declared by `iam`
  under any harness, falling back to git/OS identity only when no session
  resolves.

### Fixed

- **`ethos iam` can now bootstrap a session outside Claude Code.** Previously
  a roster was created only by the SessionStart hook, which fires only inside
  Claude Code, so `iam` from Codex or a plain terminal failed with "no
  session found" and no way forward. `ethos session start` creates the
  roster the chain needs; the failure now names that remedy.
- **A stale `ETHOS_SESSION` can no longer stage a phantom mission binding.**
  State-writing consumers (`iam`, `mission claim`/`release`) verify that an
  env-sourced session ID names a real roster before acting; a leftover export
  pointing at a deleted session fails with a clear error instead of binding
  work to a session that is gone.
- **`ethos session end` no longer severs a live Claude session's discovery
  pointer.** Teardown removes the process-tree current-pointer only when it
  actually names the session being ended, so ending a stale or explicitly
  named session from inside a live Claude Code session leaves that live
  session's discovery channel intact.
- **`ethos session start`/`end` refuse to act on a corrupt roster instead of
  destroying it.** A roster file that exists but cannot be parsed is a crash
  artifact that most likely holds unsealed audit lines; start and end now
  refuse it with a remedy (`ethos session purge` / `ethos audit quarantine`)
  rather than silently minting over or deleting it.
- **Best-effort session attribution no longer admits a dead session ID.**
  Identity and audit-attribution reads that consult `ETHOS_SESSION` now warn
  on a roster that exists but is unreadable, rather than treating a stale or
  corrupt session ID as valid context.
- **Fresh-machine setup no longer produces identities with unresolvable
  attributes.** `ethos seed` now deploys personalities and writing-styles
  to the global layer — including the conventional attributes `ethos setup`
  references (`principal-engineer`, `concise-quantified`, `engineering`) —
  and global identities now resolve attribute content through the active
  bundle per the three-layer DES-051 chain. Previously a seeded-then-set-up
  machine emitted "not found" warnings for the default agent and the human
  identity. Full design in `docs/setup-consistency.md` (bead `ethos-5zwn`).
- **Attribute resolution no longer silently falls through on read errors.**
  A layer file that exists but cannot be read (e.g. replaced by a directory,
  permission-denied) now surfaces a warning naming the attribute and the
  layer, instead of being treated as absent and masked by a lower layer.
- **Interrupted bundle activation can no longer strand a missing team key.**
  Activation writes `active_bundle` and `team` together; a crash between the
  two no longer leaves a repo with an active bundle but no team.
- **A kill during `ethos seed` can no longer leave a permanently-blessed
  truncated file.** Non-force seed writes are atomic; a 0-byte file left by
  an interrupted run is repaired on the next seed with a notice, rather than
  being treated as a valid existing file and skipped forever.

### Changed

- **`ethos setup` hard-validates the identities it writes and fails before
  `ethos seed` has run.** Instead of silently writing a dangling reference,
  it exits with an actionable error naming the missing attribute and telling
  you to run `ethos seed` first.
- **`ethos team activate` on an already-active bundle repairs a divergent
  team key.** Re-running activation is now an explicit convergence step: it
  rewrites a `team` value that disagrees with the active bundle.
- **`ethos setup` never overwrites a deliberately different team key.** When
  the repo config already names a team that differs from the bundle, setup
  warns and leaves it, rather than guessing and clobbering it.
- **`ethos session end` is idempotent (`rm -f` semantics).** Ending a session
  that is already gone is a no-op with a note, not an error, so a trap
  handler or rc-cleanup teardown with a stale `ETHOS_SESSION` exits cleanly.
  The env var outlives the roster it named, so `ethos session` after an end
  may report that session as not found until the export is cleared — run
  `ethos session` to see exactly which session is in effect.

## [4.2.0] - 2026-07-22

### Added

- **`ethos enable` / `ethos disable` — turn ethos on and off in a repo**
  (per the org tool-enable-disable standard). `enable` deposits the vendored
  agent guide `.punt-labs/ethos/CLAUDE.md`, writes the `.punt-labs/ethos/enabled`
  marker, adds the `@.punt-labs/ethos/CLAUDE.md` import line to the repo
  `CLAUDE.md`, and chains the `ETHOS DES-058 SEAL` and `ETHOS DES-054 TRAILER`
  sections into the `pre-commit` and `commit-msg` git hooks. It is idempotent
  (re-running is the upgrade path) and prints a "run `ethos setup`" hint when
  the repo has no identity config. `disable` reverses it non-destructively —
  removes the import line, deletes the marker, unchains both hooks — but leaves
  the vendored guide and all config and audit data on disk, dormant. `disable`
  refuses when a sibling worktree is still enabled (the git hooks are shared
  across worktrees); pass `--force` to unchain anyway. It runs no final seal:
  any unsealed audit lines stay in the gitignored local zone and seal on a
  later re-enable. The hook-chaining logic (marker sections, coexistence with a
  host hook, worktree/`core.hooksPath` resolution) now lives in the binary
  rather than the installer. Full design in `docs/enable-disable.md`.

### Changed

- **`install.sh` is machine-scope only and delegates per-repo enablement to
  `ethos enable`.** The installer installs the binary, registers the plugin,
  and seeds global content; when run inside a work tree it calls `ethos enable`
  for that repo and fails loudly if it cannot, rather than chaining hooks
  itself. This removes the duplicated shell/Go hook-chaining implementations.
- **The embedded git hooks gate on the enabled marker.** `pre-commit` and
  `commit-msg` do no commit-time work unless `.punt-labs/ethos/enabled` exists,
  so a dormant or never-enabled repo's hook is inert (while still preserving a
  host hook's failing fall-through).
- **`ethos doctor`'s seal-hook check keys on the enabled marker.** It reports
  on the seal only when the repo is enabled: a never-enabled or disabled repo
  PASSes; an enabled repo with the seal missing or inactive FAILs; a repo with
  the hook chained but no marker (mid-migration or after manual surgery) WARNs.

## [4.1.1] - 2026-07-21

### Fixed

- **DES-058 seal hook now installs on machines that already have a
  pre-commit hook (ethos-2ol1).** `install.sh` warned and skipped when
  `.git/hooks/pre-commit` already existed. On every org machine beads owns
  that hook, so the seal — the live audit write path's primary trigger —
  silently never installed, and nothing surfaced the gap. The installer now
  chains: a foreign hook gets a marker-delimited `ETHOS DES-058 SEAL` section
  appended (mirroring the beads-integration marker pattern) that runs the
  seal after the host content falls through; a fresh slot still gets the
  standalone hook; our own section is stripped and re-appended in place so
  re-install is idempotent and the hand-appended v4.1.0 interim section
  upgrades without duplication. The commit-msg trailer hook (DES-054)
  carried the identical no-clobber flaw and gets the same chaining. `ethos
  doctor` gains a check that the current repo's pre-commit hook carries an
  active seal invocation, reporting missing or stale with the remedy to
  re-run `install.sh`. Installer and doctor both resolve the hooks directory
  via git's own `git rev-parse --git-path hooks`, so they always agree on where
  the seal lives — the common `.git/hooks` inside a worktree (not the dead
  per-worktree path), and the `core.hooksPath` directory when one is
  configured; installing into a tracked `core.hooksPath` file (husky) warns
  explicitly rather than dirtying the tree silently. The chained section
  preserves the host hook's fall-through exit status, so chaining never
  silently disables a foreign hook that signals failure by fall-through (only a
  seal failure overrides). Fresh installs write the marker form, and the
  installer overwrites a hook only when it is positively identified as ours by
  its header line (checked on line 2, so a `cat`-appended hybrid is chained
  into, not clobbered) — a foreign hook that merely mentions the seal is
  chained into, not clobbered. The installer also warns on `exec`/comment-
  trailing tails that would bypass the section (an `exec` fd-redirection is not
  flagged), updates a symlinked hook through its target (aborting if the target
  cannot be resolved), aborts on a truncated section (BEGIN with no END) rather
  than deleting host content, refuses to chain into a non-shell host
  (Python/Node/binary — it would break the host), and aborts loudly if it
  cannot write a temp file. The doctor check requires an `audit seal`
  invocation in command position on a non-comment line of an executable
  shell hook, so a commented-out call, a string-literal mention, or a seal
  stranded in a non-shell hook is no longer a false PASS.

## [4.1.0] - 2026-07-21

### Fixed

- **DES-058 fail-loud hardening.** A quarantine marker whose name is valid
  but whose content is garbage now reads as absent, so its `.corrupt`
  stays an uncovered orphan and the seal fails closed (exit 2) instead of
  silently dropping the marker's verified watermark and gap. The
  unsealed-record guard (`ethos audit seal` vacuum cross-check and
  `ethos session purge`) now spans the mission namespace too, so a session
  that sealed a mission chunk and lost its mission live log no longer purges
  or commits silently. `ethos audit quarantine` never overwrites an existing
  `.corrupt`: fresh damage is retired under a content-hashed
  `.corrupt-<hash>` name, and the idempotent no-op content-verifies chunks at
  marker-covered names, retiring fresh corruption as recorded evidence. A
  brand-new sealed session directory is dated by the session start (roster,
  then purge tombstone, then the live file's first-line date) rather than the
  wall clock. The `.gitignore` now carries the canonical
  `.punt-labs/**/local/**` line so the machine-local live zone stops dirtying
  the tree it exists to keep clean.

### Added

- **DES-058 (phase 1): live audit write path and `ethos audit seal`.**
  The PreToolUse audit append now targets the machine-local, gitignored
  live file `<repo>/.punt-labs/local/ethos/sessions/<session-id>.audit.jsonl`
  instead of the tracked tree, so a repo with a live session keeps a clean
  `git status`. Every appended line carries a strictly-monotonic
  per-session timestamp (`ts = max(now, last_ts + 1ns)`) allocated under a
  per-session flock that now lives beside the live file; a torn
  (non-newline-terminated) tail is truncated on reopen. The new
  `ethos audit seal [--dry-run] [--verbose]` verb copies each session's
  live lines past the sealed watermark into a new immutable chunk
  `audit-<first>-<last>.jsonl` (19-digit zero-padded Unix-nanosecond
  names) under the session's dated sealed directory via temp + rename,
  sweeps stale temps, and unconditionally `git add`s every untracked chunk
  (orphan recovery). It fails closed (exit 2, DES-055 shape) on an I/O
  error, a malformed chunk name, a corrupt sealed chunk (does not parse
  whole, or last ts ≠ its filename `<last>`), or a git-add failure; it is a
  no-op exit 0 with a one-line stderr notice in a gitlink-mounted repo, and
  a silent exit 0 when nothing is pending. A `pre-commit` hook (installed by
  `install.sh` beside the `commit-msg` hook) runs the seal before the index
  snapshot, so sealed chunks land in the same commit as the work. Every
  audit reader — `ethos audit show` and the Tier B precondition evaluator —
  now returns the union of sealed chunks and the live tail past the
  watermark, deduped on `(session, ts)` for post-discipline lines with the
  frozen legacy `audit.jsonl` passed through undeduped and read as the
  session's oldest chunk. Lock relocation is DES-058 phase 2.
- **DES-058 (phase 1): mission event log joins the live/seal path.**
  Mission event appends now target the per-(mission, session) live log
  `<repo>/.punt-labs/local/ethos/missions/<id>/<session-id>.log.jsonl`
  with a strictly-monotonic timestamp (routed when the CLI knows the
  current session; sessionless callers keep the legacy tracked-log path).
  Each session seals into `log-<session-id>-<first>-<last>.jsonl` chunks;
  `ethos mission log` reads the union of every session's chunks and live
  tails plus the frozen `log.jsonl`. `ethos mission close` seals the
  mission tree (the pre-commit `ethos audit seal` is the repo-wide
  backstop and now drains mission-log lines too).
- **DES-058 (phase 1): `ethos audit quarantine <chunk>`.** The sanctioned
  alternative to `git commit --no-verify` when a seal or read fails on a
  corrupt chunk: it retires the chunk to `<name>.jsonl.corrupt`, re-seals
  the recoverable lines from the live file into a content-named chunk,
  writes a deterministic `.quarantine` marker (verified last + unrecovered
  sub-range, no wall clock), and self-stages all three. Crash-resumable by
  artifact state. `ethos audit show` flags each read-time quarantine gap
  and each gitlink-deferred session on stderr.
- **DES-058 (phase 1): purge tombstones + seal vacuum cross-check.**
  `ethos session purge` refuses to strand a session's unsealed audit lines
  unless `--force`, leaving a flagged tombstone; the seal's no-op path
  warns (exit 0) on any flagged tombstone or roster-active session whose
  live file was lost. `ethos session purge --ack <session-id>` retires a
  tombstone under a never-overwrite content-hash sequence.

- **DES-058 (design): live audit write path split from the sealed
  committed record.** The session audit log was both git-tracked and
  appended on every tool call, so any repo with a live session had a
  permanently dirty tree — observed blocking `punt release` preflight.
  The accepted design (docs/audit-seal.md, full entry in DESIGN.md)
  moves live writes to the gitignored `.punt-labs/local/ethos/` zone
  and seals them at pre-commit into immutable, timestamp-named chunk
  files under the tracked tree — tracked files are never modified after
  creation, so branch merges are conflict-free with stock git outside
  quarantine recovery.
  Line identity is a strictly-monotonic per-session timestamp; reads
  union sealed chunks with the live tail.
  Design only — implementation follows in a subsequent release.

- **Code archetypes require a delegated worker.** A new
  `require_delegated_worker` archetype field rejects mission contracts
  where `leader == worker`, so shipped code is always written by a
  distinct, delegated specialist rather than the leader acting as its
  own hands. Enabled on the `implement` and `test` seed archetypes;
  non-code archetypes (design, report, review, investigate) and
  contracts created without a resolved archetype keep the prior
  `leader == worker` allowance (backward compatible). Enforced at
  mission create/dispatch time across the CLI, MCP, and pipeline
  surfaces. **Upgrade note:** the invariant is data-driven from the
  deployed archetype files — re-run `ethos seed --force` after upgrading
  so the on-disk `implement.yaml`/`test.yaml` are overwritten with the
  new field (`ethos seed` without `--force` skips existing files, leaving
  the guard absent/`false` and inactive). The rule is enforced only at
  mission create time, so existing open missions are not retroactively
  invalidated when the field is deployed.

## [4.0.1] - 2026-07-04

### Fixed

- **Generated PostToolUse make-check hook now surfaces failures.** The
  agent-file hook that runs `make check` after each Write/Edit routed
  failure output to stdout and exited with make's raw code. Claude Code
  surfaces only stderr for a blocking PostToolUse hook and only exit 2
  hands the block reason back to the model, so a failure appeared as
  "hook returned blocking error … No stderr output" with no detail. All
  three make-check branches now write the truncated output to stderr and
  exit 2 on failure, and stay silent with exit 0 on success, so the
  failure reason is visible and handed back to the agent. Per-edit
  coverage and full make-check frequency are unchanged (ethos-bo84).

## [4.0.0] - 2026-05-25

### Changed

- **Per-repo state relocated from `<repo>/.ethos/` to
  `<repo>/.punt-labs/ethos/`.** Breaking change. Every file ethos
  writes inside a repo now lives under the shared Punt Labs
  cross-tool namespace. Sibling tools (biff, vox, beadle, lux,
  quarry, plus future projects) read ethos state at known paths
  inside `<repo>/.punt-labs/ethos/<artifact>`; the prior split that
  put runtime mission/session/audit state at `<repo>/.ethos/` while
  identity content lived at `<repo>/.punt-labs/ethos/` broke the
  cross-tool contract.
  - Mission contracts, logs, results, reflections, per-mission
    flock, and the mission trace move from `<repo>/.ethos/missions/`
    and `<repo>/.ethos/missions.jsonl` to
    `<repo>/.punt-labs/ethos/missions/` and
    `<repo>/.punt-labs/ethos/missions.jsonl`.
  - Session audit logs move from
    `<repo>/.ethos/sessions/<YYYY-MM-DD>-<id>/audit.jsonl` to
    `<repo>/.punt-labs/ethos/sessions/<YYYY-MM-DD>-<id>/audit.jsonl`.
  - Identity content (`identities/`, `roles/`, `teams/`, `talents/`,
    `personalities/`, `writing-styles/`, `agents/`) already lived
    under `<repo>/.punt-labs/ethos/` and is unchanged; it now sits
    alongside the runtime subtrees in one namespace.
  - Hard cutover. No legacy fallback in code.
- **Two-tree storage activation fixed.** `cmd/ethos/mission.go`
  used `NewStore(root).WithRepoRoot(...)` which set `s.repoRoot`
  but did not flip `s.twoTreeStorage`. As a result every CLI
  `ethos mission create` wrote contracts to
  `~/.punt-labs/ethos/missions/<id>.yaml` (the legacy global tree)
  even when the user was inside a repo. Switched to
  `NewStoreWithRoots(repoRoot, globalRoot)`. Verified end-to-end:
  contract.yaml + log.jsonl land at
  `<repo>/.punt-labs/ethos/missions/<id>/` on a fresh create.
- **Submodule mount at `.punt-labs/ethos/` dismantled (Punt Labs
  internal).** The `punt-labs/team` submodule was vendored into
  this repo as regular tracked files. Other ethos users have never
  used this submodule pattern; for them the move is a no-op (their
  `<repo>/.punt-labs/ethos/` was already a regular directory).
  Edits to identities/roles/talents/teams in this repo become
  per-repo from this release onward; the prior shared-registry
  sync via submodule is gone.

### Added

- **`ethos mission claim <id>` / `ethos mission release`** — bind
  the current Claude Code session to a mission for Tier B dispatch.
  Writes a session-scoped active-mission sidecar that the PreToolUse
  hook reads when `MISSION_ID` env is unset. Every subsequent
  `Agent()` call dispatches as Tier B under the claimed mission:
  delegation skeleton on disk, `MISSION_ID` + `DELEGATION_ID` in
  the spawned worker's env, full contract binding.
- **`ethos find missions`** — query the closed-mission index with
  `--since DATE`, `--worker HANDLE`, `--status STATUS`, `--format
  json|table|paths`. Reads `missions.jsonl` via `bufio.Scanner`.
- **`ethos ui`** — localhost web viewer for traceability data.
  Dashboard (mission list with counts), mission detail (contract +
  delegations + results + event log + aggregated audit trail),
  delegation detail (record + prompt + per-delegation audit trail),
  code browse with ethos blame (agent links on lines with
  `Mission:`/`Delegation:` trailers, GitHub commit links on all
  others, bead-ID fallback for pre-trailer commits). Dark theme,
  Go templates via `go:embed`, Tailwind CDN. `ethos ui [--port N]`.
- **Delegation skeleton populated from tool input.** `agent_type`
  read from `tool_input.subagent_type` (was empty because
  `os.Getenv("CLAUDE_AGENT_TYPE")` is unset in the leader session).
  `prompt.md` written from `tool_input.prompt` as a sibling to
  `record.yaml`.
- **Delegation verdict close.** `Store.Close` walks
  `delegations/<id>/record.yaml` under the mission and stamps
  open skeletons with the mission's verdict + `closed_at`.
- **Delegation-binding sidecar.** PreToolUse Tier B dispatch writes
  `<globalRoot>/sessions/<session-id>/delegation-binding` with
  `delegation_id`, `mission_id`, `parent_session` (three newline-
  separated values in a plain-text file). The PostToolUse
  audit writer reads it as a fallback when `DELEGATION_ID` env is
  empty (Claude Code's `additional_env` doesn't persist into hook
  script subprocesses). Every subagent audit entry now carries
  `delegation_id` + `contract_id`.
- **Audit PII path redaction.** `redactAbsolutePaths` rewrites
  `$HOME/X` → `~/X` and `<repoRoot>/X` → `<repo>/X` in
  `tool_input`, `tool_input_preview`, and the canonical-JSON input
  used to compute `tool_input_hash`. Hash is now machine-independent.
- **`Mission:` / `Delegation:` git trailers.** `commit-msg.sh`
  reads the delegation-binding sidecar to append trailers on
  subagent commits. Closes the blame chain: `git blame` → commit →
  trailer → mission → delegation → prompt → audit trail.
- **Symlink rejection** across all mission contract loaders,
  delegation skeleton writers, lock paths, and write targets.
  `rejectSymlink` centralized in `paths.go`; uniform `Lstat` +
  `ModeSymlink` check before every open.
- **Agent file-extension matcher detects project type.**
  `projectFilePatterns(repoRoot)` checks for `go.mod` (Go patterns),
  `pyproject.toml`/`setup.py` (Python patterns), or neither (generic
  fallback). Fixes the bug where SessionStart regenerated Python
  agent files with Go-specific globs.
- **PreToolUse hook wired into plugin.** `hooks/pre-tool-use.sh` +
  `PreToolUse` entry in `hooks/hooks.json`. The entire Tier A/B
  dispatch surface was unreachable from Claude Code before this.
- **Traceability documentation.** `docs/traceability-data-assets.md`
  (14 artifacts across 6 scope tiers) and
  `docs/traceability-use-cases.md` (10 forensic/compliance scenarios
  with query paths and gap analysis).

### Fixed

- **`withCreateLock` flock collision when repoRoot resolves to the
  same tree as globalRoot.** Added a path-equality check that skips
  the second acquire when the absolute lock paths match. Also checks
  `filepath.Abs` errors instead of discarding them.
- **PreToolUse JSON schema.** Was emitting `{"decision":"allow"}`;
  Claude Code requires `{"hookSpecificOutput":{"hookEventName":
  "PreToolUse","permissionDecision":"allow"}}`. Every tool call
  produced a visible "Hook JSON output validation failed" error.
  Rewrote to use `hookSpecificOutput` wrapper with
  `permissionDecision` (allow/deny) and `additionalEnv` (camelCase).
- **Browse handler path traversal.** `strings.HasPrefix` without
  trailing separator allowed `/browse/../ethos-private/...` to
  escape the repo boundary. Fixed: abs-normalize `repoRoot` in
  `NewServer`, check with trailing separator. Mission/delegation
  IDs from URLs sanitized via `filepath.Base()`.
- **`commit-msg.sh` stale sidecar.** `find` returned arbitrary
  file order; a stale delegation-binding from an old session could
  silently tag commits with the wrong delegation. Fixed: reverse-
  sort session dirs by date prefix.
- **Silent error paths.** `buildAuditEntry` silently dropped
  `tierBGlobalRoot` errors; `closeDelegationSkeletons` silently
  skipped unloadable delegations. Both now log to stderr.
- **`bufio.Scanner` 64KB limit** in `ethos find missions`. Bumped
  to 1MB so mission JSONL lines with large prompts don't silently
  truncate the result set.

## [3.12.0] - 2026-05-23

### Added

- **DES-054 phase 3 — preconditions, migration, queries, commit-msg trailers.**
  Final phase of the audited delegation initiative. Closes the
  observability + governance loop that phases 1 and 2 set up.
  - **Tier B inheritance dispatch** (`internal/hook/pretooluse_inherit.go`)
    — when MISSION_ID is unset but PARENT_DELEGATION_ID is set,
    walks the parent_delegation chain. The first ancestor whose
    `Contract.Delegations[i].SpawnPattern` matches the new spawn's
    agent_type AND `InheritsContract=true` lends its missionID to
    the child. Walk bounded by `ResolveMaxDelegationDepth`.
    Inheritance is non-blocking — every walk error falls through
    to Tier A with a stderr warning.
  - **Precondition evaluator** (`internal/hook/preconditions.go`)
    — `EvaluatePreconditions` runs against the effective Tier B
    contract before non-Read tool calls. Two predicate forms:
    implicit (target file_path must have been Read in this
    session) and explicit (`RequireRead` entries with
    `${inputs.X}` substitution). `Contract.StrictPreconditions`
    (default true) controls fail-mode on unevaluable predicates.
  - **`ethos audit migrate`** (`cmd/ethos/audit.go`) — one-time
    relocation of legacy global audit logs into the DES-054 v5
    repo-tree layout. Five named edge cases: no-op,
    idempotent, partial-failure-safe, read-only fallback,
    cross-repo-safe.
  - **`ethos mission migrate --to-repo`** (`cmd/ethos/mission.go`)
    — atomic per-mission relocation from `~/.punt-labs/ethos/missions/`
    to `<repo>/.ethos/missions/<id>/`. Cross-repo policy mirrors
    audit migrate.
  - **`ethos audit show --delegation <id>`** (`cmd/ethos/audit.go`)
    — cross-session forensic view. Walks the repo-tree session
    audit logs (with legacy fallback) and filters by
    delegation_id. `--format=json|text`.
  - **`hooks/commit-msg.sh`** — appends `Mission: <id>` and
    `Delegation: <id>` git trailers when MISSION_ID +
    DELEGATION_ID env are set. Idempotent. `install.sh`
    installs it as the repo's commit-msg hook.
  - **`spawn_pattern` admission-time validation** — `Contract.Validate`
    now compiles each `DelegationTemplate.SpawnPattern` as an
    anchored regex via `MatchSpawnPattern`. Malformed patterns
    are rejected at create time rather than match time. Closes
    the doc/reality gap that Bugbot/Copilot kept flagging.

  **Cross-tool verification.** The new `Mission:` / `Delegation:`
  git trailers and the per-delegation audit query do not break
  any existing consumer:

  | Tool | Integration today | Status |
  |------|------------------|--------|
  | vox (audio) | None | no-op |
  | beadle (email) | None | no-op |
  | biff (messaging) | None | no-op |
  | prfaq-dev | None | no-op |
  | feature-dev | None | no-op |
  | beads | None | no-op |

  Each tool will gain trailer-consumer support in its own PR;
  this changelog entry only records that the phase 3 changes
  introduce no regression against them.

- **DES-054 phase 1 — audited delegation foundations.** Three
  storage-layer changes that the phase 2 hook dispatch and phase 3
  migration commands will build on. No behaviour change for existing
  callers; every new mechanism is opt-in or backward-compatible.
  - `auditEntry` enrichment in `internal/hook/`: gains
    `parent_session`, `agent_id`, `agent_type`, `delegation_id`,
    `parent_delegation`, `contract_id`, the full `tool_input` map, and
    `tool_input_hash` (sha256 of canonical-JSON). The 200-char
    `tool_input_preview` is retained for grep convenience. All new
    fields are `omitempty` so v3.11.0 JSONL lines decode cleanly
    under v3.12.0. Per-line `f.Sync()` and a partial-line-tolerant
    reader implement DES-054 invariant I10-audit-atomic.
  - `mission.NewStoreWithRoots(repoRoot, globalRoot)`: activates the
    DES-054 two-tree storage layout. New missions land in
    `<repoRoot>/.ethos/missions/<mission-id>/{contract,log,results,reflections}.{yaml,jsonl}`;
    reads fall back to the legacy `<globalRoot>/missions/<id>.yaml`
    shape with repo-wins dedup on `List`. `NewStore(root)` preserved
    as a thin wrapper for backward compatibility — every existing
    caller compiles unchanged.
  - `mission.NewID(namespace, now) (id, release, error)`: rollback
    API replaces the prior `(root, now) (id, error)` signature.
    Counter file moves to the DES-054 sibling per-namespace per-date
    shape `~/.punt-labs/ethos/counters/<namespace>-YYYY-MM-DD`
    (each a single integer, flock-guarded). `NamespaceMissions` and
    `NamespaceDelegations` are now distinct counter files; new
    namespaces add sibling files without touching existing ones
    (invariant I9-counter). `release(false)` decrements; `release(true)`
    commits; idempotent if a concurrent allocator has already advanced
    past the rolled-back value.
- **`ethos mission dispatch --extract-into`** — DES-052's asymmetric
  new-file axis now reaches the dispatch one-liner. Optional and
  additive: existing dispatch one-liners work unchanged. Comma-
  separated relative directories flow through to `Contract.ExtractInto`
  under the same per-entry rules as `write_set` plus rule 17
  (file-shaped entries rejected).
- **AGENTS.md alignment with DES-052** — mission contract YAML example
  carries `extract_into` alongside `write_set` with annotations
  distinguishing modify-existing from create-new, the dispatch example
  shows `--extract-into`, a new paragraph names the asymmetric
  semantics and points at DES-052, and the archetypes section names
  `extract_into_constraints` with a pointer to the DESIGN.md table.
- **AGENTS.md storage layout — DES-054 phase 1 addendum** — new table
  documents the per-mission and per-session directory layouts, the
  legacy fallback paths, and the sibling counter file pattern under
  `~/.punt-labs/ethos/counters/`.
- **DES-054 phase 2 — PreToolUse-on-Agent dispatch + advice + flocks.**
  Adds the runtime layer the phase 1 storage foundation was built for.
  Bare `Agent(...)` calls now produce an audit trail and an optional
  stderr advisory; `mission dispatch` Agent calls produce a
  contract-bound delegation record. Phase 2 invariants follow.
  - **Tier A advice** — when an Agent tool call fires without
    `MISSION_ID` env, `HandlePreToolUse` writes a single-line advisory
    to stderr (literal pinned by test against `DESIGN.md`). Suppression
    via `ETHOS_QUIET_ADVICE=1` or a non-empty `PARENT_SESSION_ID`
    (nested ad-hoc spawn). The advisory is informational and the Tier
    A path returns allow; Tier B dispatch (next bullet) can return
    block on malformed `MISSION_ID`, lock-acquire failure, ID
    allocation error, depth refusal, or config resolution error.
  - **Tier B dispatch** — when `MISSION_ID` is set,
    `pretooluse_dispatch.dispatchTierB` resolves the mission via
    `mission.Store.Load`, allocates a delegation_id via `mission.NewID`
    on `NamespaceDelegations`, acquires the per-mission shared flock
    (`AcquireMissionLock`, `LOCK_SH`) and the per-delegation exclusive
    flock (`AcquireDelegationLock`, `LOCK_EX`), writes the delegation
    skeleton atomically (tempfile + `os.Rename`), and emits the hook
    response env block (`MISSION_ID`, `DELEGATION_ID`,
    `PARENT_SESSION_ID`, `MISSION_ARTIFACTS_DIR`). Release order is
    LIFO via `defer`.
  - **`mission.WriteDelegationSkeleton` / `CloseDelegationSkeleton`** —
    atomic open and close of a Tier B delegation record at
    `<repo>/.ethos/missions/<id>/delegations/<NN>/record.yaml`.
    `CloseDelegationSkeleton` validates the verdict against
    `DelegationVerdict{Pass,Fail,Error,Aborted}` before the rewrite.
  - **`max_delegation_depth` refusal** —
    `pretooluse_dispatch.enforceDelegationDepth` walks the
    `parent_delegation` chain via `mission.DelegationDepth` (cycle
    detection bounded by `MaxDelegationDepthDefault+1`). When the new
    depth would exceed the limit from `resolve.ResolveMaxDelegationDepth`
    (default 16, configurable via `max_delegation_depth` in
    `.punt-labs/ethos.yaml`), the just-written skeleton is closed with
    `verdict=aborted` and the hook response sets `decision=block`
    with a reason naming the limit (`PreToolUseResult.Continue` is
    `omitempty` so the field is absent on the wire; consumers decode
    the absent field as `false`). No env propagation on refusal.
  - **Hash-gate refusal sentinel cleanup** — when `SubagentStart`'s
    DES-033 evaluator-hash check refuses a Tier B verifier spawn AFTER
    the skeleton has been written, the refusal path now closes the
    skeleton with `verdict=aborted` via the new
    `closeSkeletonOnHashRefusal` helper. No orphaned skeletons.
  - **Session-flock unification** — `cmd/ethos/hook.go` now wraps the
    audit-log writer in `session.Store.WithSessionLock`, eliminating
    the prior two-lock acquisition order (roster + audit log share one
    flock per session). `cmd/ethos/hook.go` also gains a
    deadline-aware stdin drain because the Claude Code hook protocol
    leaves the pipe open without EOF — `io.ReadAll` would hang.
  - **`mission.Contract.Delegations []DelegationTemplate`** — new
    field for the Tier B inheritance dispatch rule (not wired in
    phase 2; the schema lands now so phase 3 can consume it without
    a contract format break).
  - **`resolve.RepoConfig.MaxDelegationDepth`** — repo-local
    override; `0` means "use default", negative values surface as a
    diagnostic error rather than silently flipping to the default.
- **`extract_into` axis on the mission Contract** (DES-052) — a
  separate `extract_into: []string` field authorizes new-file
  creation under listed directories without authorizing
  modification of existing files in those directories. Per-entry
  validation rejects file-shaped entries; the PreToolUse hook
  honours `ETHOS_VERIFIER_EXTRACT_INTO` so verifier spawns may
  Write/Edit non-existing paths under any listed directory while
  existing-file Write/Edit still requires a `write_set` match.
  Cross-mission admission control extends to a closed six-rule
  form over `{ws-file, ws-dir, ei-dir}`. See DES-052 in DESIGN.md
  for the full design.

## [3.10.0] - 2026-05-11

## [3.9.0] - 2026-04-16

### Added

- **`ethos setup`** -- interactive wizard that creates human + agent
  identities and, when run in a git repo, writes repo config, activates
  a team bundle, and generates agent files. Replaces the 12-step manual
  setup path.
  Flags: `--solo` (identity only), `--bundle <name>` (default foundation),
  `--file <path>` (non-interactive), `--json`.
- **Foundation bundle** -- general-purpose 4-agent team (architect,
  implementer, reviewer, security) for any codebase. Ships embedded
  alongside gstack. Uses global seed pipelines (standard, quick, product).
- **Onboarding design docs** -- `docs/prfaq-onboarding.md` (Working
  Backwards) and `docs/onboarding.md` (full CLI and bundle specification).

### Changed

- Quick Start reduced from 12 steps to 2: `curl ... | sh` then
  `ethos setup`.

## [3.8.0] - 2026-04-15

## [3.7.0] - 2026-04-15

### Added

- **Team bundle activation** (Phase 6.1, DES-051) -- switchable starter
  teams. `ethos team available/activate/active/deactivate` for managing
  which team is active. Three-layer resolution: repo-local -> active
  bundle -> global. Gstack starter team ships embedded and deploys on
  `ethos seed`.
- **`ethos team migrate`** -- detects legacy `.punt-labs/ethos/` submodule
  and converts to the new bundles layout. Dry-run default; `--apply`
  to execute.
- **`ethos team add-bundle <git-url>`** -- add a user-authored bundle
  via git submodule (repo-local) or git clone (global).
- **Gstack starter team bundle** -- 6 agents (architect, implementer,
  reviewer, qa, security, product) + 5 pipelines (gstack-plan, ship,
  design, debug, review) + 2 talents + 6 personalities + 6 writing
  styles. Self-contained. Ships embedded in ethos.

### Changed

- `internal/seed/seed.go` deploys `bundles/` subdirs to
  `<destRoot>/bundles/<name>/`.
- 5 `gstack-*.yaml` pipeline templates moved from the top-level
  sidecar into the gstack bundle.

### Deprecated

- Submodule at `.punt-labs/ethos/` is the legacy layout. Use
  `ethos team migrate` to move to bundles. The legacy path continues
  to work without changes. Follow-up bead
  `ethos-gstack-submodule-cleanup` tracks removing gstack content
  from the `punt-labs/team` submodule after the release ships.

## [3.6.0] - 2026-04-14

### Added

- **`ethos mission dispatch`** -- create a mission contract from CLI flags
  in one step. Required: `--worker`, `--evaluator`, `--write-set`, `--criteria`.
  Optional: `--context`, `--ticket`, `--type`, `--budget`. Leader resolved
  from repo config `agent:` field, falls back to `claude` if unset.
- **`ethos doctor` orphaned agent check** -- flags `.claude/agents/*.md`
  files whose handle is not a member of any team.
- **`inputs.trigger` schema** -- new Trigger struct (type, message\_id,
  from, subject) on Contract.Inputs for email-triggered missions.
- **Gstack starter team** -- 6 agents (architect, implementer, reviewer,
  qa, security, product) with personalities from gstack's builder
  philosophy. 5 pipeline templates (gstack-plan, gstack-ship,
  gstack-design, gstack-debug, gstack-review). 3 new archetypes
  (investigate, audit, orchestrate).

### Fixed

- **Resilient conflict scan** -- `checkWriteSetConflicts` now skips
  unloadable missions with a warning instead of blocking all creates.
- **Agent regeneration diff summary** -- `GenerateAgentFiles` emits net
  line-count delta when updating existing agent files.
- **`inputs.bead` deprecation warning** -- fires once per process via
  sync.Once (was N times for N old missions).

## [3.5.0] - 2026-04-14

### Added

- **Automatic mission traceability** -- `ethos mission close` now appends
  a summary JSONL line to `<repo>/.ethos/missions.jsonl`. One line per
  closed mission with id, timestamps, leader/worker/evaluator, ticket,
  write_set, success_criteria, rounds, verdict, and files_changed. The
  file is append-only and intended to be committed, so closed missions
  appear in the repo's git history. Non-fatal: a trace write failure
  prints a warning but does not roll back the close.

## [3.4.0] - 2026-04-14

### Added

- **Built-in pipelines are directly runnable** -- the 8 built-in pipeline
  templates (quick, standard, full, product, formal, docs, coe, coverage)
  now ship with `{feature}` and `{target}` variable conventions and
  sensible `write_set` / `success_criteria` / `context` defaults. Running
  `ethos mission pipeline instantiate <name> --var feature=X --var target=Y`
  produces valid mission contracts without needing to copy and customize
  the template.
- **`ethos mission pipeline instantiate`** -- generate N mission contracts
  from a pipeline template. `--var key=value` for template expansion,
  `--leader`/`--evaluator`/`--worker` flags, `--id` to override the
  auto-generated pipeline ID, `--dry-run` to preview without creating.
  Closes the gap between pipeline templates (v3.3.0) and executable
  pipeline-driven sprints.
- **Contract `pipeline` and `depends_on` fields** -- missions that
  belong to a pipeline carry its ID and reference upstream stage
  mission IDs. Enables filtered listing and dependency ordering.
- **`ethos mission list --pipeline <id>`** -- filter missions by
  pipeline membership; results returned in topological order (stages
  after their `depends_on` dependencies).

### Changed

- **Contract field `inputs.bead` renamed to `inputs.ticket`** for
  tracker-agnostic language. `inputs.bead` is accepted as a deprecated
  alias during the transition -- loading an old contract with `bead:`
  logs a deprecation warning to stderr and populates `ticket`. Setting
  both `ticket:` and `bead:` in the same contract is rejected. Event
  logs written going forward use `ticket`; old event-log entries with
  `bead` keys still render correctly.
- **README** -- rewritten for approachability. Three-gap intro (identity,
  delegation, integration), shorter quick start, linked guides for team
  setup and archetypes/pipelines.
- **New guide**: `docs/archetypes-and-pipelines.md` -- user-facing how-to
  covering built-in archetypes and pipelines, customization, and the
  pipeline selection heuristic.

### Fixed

- **Archetype constraints enforced** -- `allow_empty_write_set` now permits
  empty write-sets for report/inbox archetypes (was unconditionally rejected).
  `write_set_constraints` glob patterns now validated against every write-set
  entry at contract creation. `required_fields` checked at creation time.
- **PostToolUse hook** propagates `make check` exit code instead of
  masking it behind `head`. POSIX-sh compatible (no pipefail).

## [3.3.0] - 2026-04-13

### Added

- **5 new pipeline templates** -- product (PR/FAQ before engineering), formal
  (Z-Spec before implementation), docs (documentation-only), coe (cause of
  error investigation), coverage (targeted test improvement).
- **Pipeline decision tree** -- H10 lint heuristic rewritten from size-based to
  nature-based selection. Checks context keywords and write_set patterns before
  falling back to size.

### Changed

- **standard pipeline** gains `document` stage (5 stages, was 4)
- **full pipeline** gains `prfaq`, `spec`, `coverage`, `document` stages (9
  stages, was 6)

## [3.2.0] - 2026-04-12

### Added

- **Mission archetypes** — typed subtypes for missions. 7 archetypes shipped
  as seed content (design, implement, test, review + inbox, task, report). Each
  has budget defaults, write-set constraints, and required fields. Extensible
  via YAML files.
- **Mission pipelines** — chained typed stages as workflow. 3 sprint templates
  (quick, standard, full). `ethos mission pipeline list/show` with `--json`.
- **Design mission archetype** in mission `SKILL.md` with cross-repo
  collaboration via biff.
- **3 design mission lint heuristics** (H7-H9): cross-repo context,
  before/after criteria, evaluator domain.
- **Pipeline selector lint** (H10): suggests quick/standard/full based on
  contract characteristics.
- **Contract `Type` field** — missions declare their archetype, defaults to
  "implement".

### Docs

- Ethos-biff integration design (`docs/ethos-biff-integration.md`)
- Mission archetypes design (`docs/mission-archetypes.md`)
- Mission pipelines design (`docs/mission-pipelines.md`)

## [3.1.0] - 2026-04-12

### Added

- **`ethos mission lint`** — advisory pre-delegation linter with 6
  heuristic checks (adjacent test file, CHANGELOG gap, README in
  criteria, inverted test gap, inputs.files not in write_set, placeholder
  evaluator). Exits 0 with or without warnings. Supports `--json`.
- **Walked-diff for verifier isolation** — `WalkWriteSet` resolves
  static write_set paths to concrete files on disk. Verifier isolation
  block now includes a "Concrete files on disk" section.
- **PreToolUse file allowlist enforcement** — hook handler blocks
  verifier Read/Write/Edit/Glob/Grep calls against paths outside the
  mission write_set. Communicated via `ETHOS_VERIFIER_ALLOWLIST` env var.
- **L4 behavioral test infrastructure** — three-layer test harness
  (deterministic, LLM-judged, adversarial) with 8 scenarios. Daily CI
  via `.github/workflows/behavioral.yml`.
- **L1-L3 test infrastructure** — content validation CI binary, CLI
  subprocess tests, MCP integration tests via stdio client.
- **`-coverprofile` in `make test`** and CI coverage summary step.

### Changed

- **All CLI handlers use RunE** (DES-042) — handlers return errors
  instead of calling `os.Exit`. `silentError` type for already-reported
  failures. `writeJSON` alongside `printJSON`.
- **`validate-content` added to CI test workflow** — was in `make check`
  locally but missing from GitHub Actions.

### Fixed

- **ext commands resolve repo-local identities** (DES-044) — `ext
  set/get/del/list` now use layered identity store. Extensions still
  write to global `.ext/` directory.

## [3.0.0] - 2026-04-10

### Docs

- **AGENTS.md audit fixes (`ethos-gpc`)** — corrected wrong `whoami`
  CLI example (should be `iam`), added missing `mission` tool to MCP
  table (9 tools -> 10), added hidden-command shortcut note, fixed
  MCP server naming in AGENTS.md (`self` vs `ethos`).
- **Phase 4 status block drift fixed (`ethos-zve`)** — Three stale
  "Designed, not yet implemented" / "not yet active" references in
  `docs/agent-identity-spec.tex` and `docs/agent-definitions.md`
  are updated to reflect that Phase 4 role-based hooks shipped in
  `ethos-9ai.2` (PR #190) and were updated by `ethos-b5g` (PR #195).
  The spec's §Phase 4 now reads "Shipped --- Unreleased, PR #190"
  with a sentence describing the `PostToolUse` hook for
  write-enabled roles; §Phase 5 no longer claims role-based hooks
  are inactive. The `agent-definitions.md` frontmatter table row
  for `hooks` changes from "Manual / future: Role-based" to
  "Generated from `role.tools`". Same-class fix: the stale `head -60`
  reference in the historical `ethos-9ai.2` changelog entry qualifier
  is updated to `head -n 60` to match the current command.
  Identified by silent-failure hunter M2 during `ethos-b5g` round 1
  and deferred out of that scope to keep b5g focused.
- **`DES-038`: worktree isolation investigation (`ethos-56a`)** —
  Documents the investigation that closed `ethos-56a` after 8+
  failed worker rounds misused `isolation: worktree`. The flag
  creates a worktree on a new `worktree-agent-<id>` branch
  (scratch-and-merge isolation), NOT on the leader's current
  feature branch (same-branch isolation). The COO's protocol now
  defaults OFF for single-worker feature delivery and reserves
  the flag for exploratory/parallel-fan-out/snapshot work only.
  No code changes — ethos has no worktree-creation logic to
  modify; the Claude Code behavior is working as designed.
- **Phase 2.6 completion status corrected (`ethos-gpc`)** — README,
  roadmap, and architecture.tex claimed Phase 2 fully shipped or
  omitted the Phase B–C remainder. Phase 2.5 (`/mission` skill
  Phase A, PR #186) shipped; Phase 2.6 (`/mission` Phase B–C:
  conflict detection and dry-run) remains planned. All three
  documents now reflect this.

### Changed

- **Mission escalate workflow documented in CLI help (`ethos-cqt`,
  `ethos-2qz`)** — `ethos mission result --help` now shows an escalate
  example with empty `files_changed` and populated `open_questions` for
  mid-round scope issues. `ethos mission create --help` documents the
  write_set-as-envelope convention: `inputs.files` is the read-context
  list, `write_set` is the permission envelope. `ethos mission --help`
  links to the escalate path. README mission tutorial includes a note.
- **Mission write commands echo on success (`ethos-30c`)** — The
  five mission write subcommands (`create`, `result`, `reflect`,
  `advance`, `close`) previously exited with status 0 and zero
  stdout, forcing every scripting caller to chase a follow-up
  `ethos mission show` or `list` to verify the operation landed.
  Each command now emits a one-line `verb: <id> k=v...` summary
  on stdout in text mode (JSON mode is unchanged): `created: <id>
  worker=... evaluator=...`, `result: <id> round=N verdict=...`,
  `reflected: <id> round=N rec=...`, `advanced: <id> round N -> M`,
  `closed: <id> round=N verdict=... status=...`. The `verb: <id>` prefix is grep-able
  and the `k=v` tail mirrors the `summarizeEventDetails` audit-log
  shape so the CLI echo and the event log read alike. Surfaced
  during the Phase 3 mission-primitive dogfood on PR #199 (`ethos-vjp`).
- **`FormatLocalTime` renders year and timezone (`ethos-vjp`)** —
  `hook.FormatLocalTime` now formats timestamps as
  `2006-01-02 15:04 MST` (year, month, day, 24h time, zone
  abbreviation when available; numeric offset such as `+0530`
  otherwise) instead of `Mon Jan _2 15:04`
  (weekday, month, day, 24h time, no year, no zone). Mission logs
  are a post-mortem tool;
  two operators in different timezones now identify the same event
  without ambiguity. Every call site picks up the new shape:
  `mission show`, `mission list`, `mission log`, and `session`
  output. The invalid-timestamp fallback (return raw string) and
  empty-string behavior are preserved.
- **Writer-role `output_format` templates aligned with
  `mission.Result` strict schema (`ethos-r6o`)** — the
  `implementer.yaml` and `test-engineer.yaml` sidecar role templates
  previously described an informal `RESULT: <task-id>` block with a
  `worker:` field, inline `+N -M` files_changed strings, and inline
  `pass | fail` evidence strings. Phase 3.1 landed the mission
  contract primitive (7274f0b) and Phase 3.x will wire the mission
  result submit path through `mission.DecodeResultStrict` +
  `Result.Validate()`; a worker who copy-pasted the old template into
  a `.results.yaml` file would have hit `KnownFields(true)` errors
  for `worker`, type errors for inline-string `files_changed`, and
  missing-required errors for `mission`, `round`, and `author`
  (`created_at` is optional — `Result.Validate()` parses it when
  set and `Store.AppendResult` default-fills it when empty). Both
  templates are now raw YAML bodies whose keys and
  value types match `mission.Result` exactly — `mission`, `round`,
  `created_at`, `author`, `verdict`, `confidence`, `files_changed`
  (list of `{path, added, removed}` maps), `evidence` (list of
  `{name, status}` maps), optional `open_questions`. Placeholder
  values are concrete enough to parse: a real mission ID
  (`m-2026-04-09-001`), a real RFC3339 timestamp, a valid verdict
  enum, a numeric confidence, and relative file paths that pass
  `validateWriteSetEntry`. A two-line instructional comment at the
  top of each body (`# Fill in the placeholder values below, then
  submit as your mission result.` plus a strict-decoder caveat)
  preserves the "fill me in" cue without breaking YAML parsing —
  comments are accepted (and silently dropped) by
  `DecodeResultStrict`. A new
  `internal/seed/output_format_schema_test.go` round-trip test loads
  each template through the embedded `Roles` FS, runs the body
  through `DecodeResultStrict` + `Validate`, and asserts both pass;
  a negative case injects `worker: test` into the implementer body
  and asserts strict decode rejects it with a message naming the
  unknown field. The tripwire is CI-enforced: a future edit that
  reverts to `worker:` or any other unknown key fails here with a
  clear diagnostic instead of shipping to workers and failing at
  submit time. Reviewer-style roles (`reviewer`, `architect`,
  `security-reviewer`) and `researcher` are deliberately out of
  scope — their FINDINGS and RESEARCH output shapes describe
  different workflows with different verdict enums
  (`{approve, iterate, reject}`) and different sub-field layouts;
  aligning them with `Result` would semantically distort them. The
  generator (`internal/hook/generate_agents.go`) is untouched — the
  existing `TrimSpace` guard at `buildAgentFile:386-390` renders the
  new raw-YAML body verbatim under the generator-owned
  `## Output Format` heading. No agent in the engineering team
  currently uses either role, so the null-effect verification shows
  zero md5 changes across `.claude/agents/*.md` after SessionStart
  regeneration; the template change lands invisibly until a future
  team member adopts `implementer` or `test-engineer` as their role.
  Round 2 of `ethos-r6o` closes four same-class drift findings from
  the pre-alignment Result shape. (1) `docs/ETHOS-ROADMAP.md` §3.6
  shipped a canonical Result example using the old `lines_added` /
  `lines_removed` / `test:` / `duration_ms:` field names under a
  top-level `result:` wrapper; the example is rewritten to match the
  real `mission.Result` shape (`added`/`removed`, `name`/`status`,
  flat top-level keys) with distinct placeholder values so a reader
  copying from the roadmap produces YAML that `DecodeResultStrict`
  accepts. (2) `internal/role/store_test.go`'s
  `TestStore_OutputFormatRoundTrip` carried a `RESULT: <task-id>`
  block with a `worker:` field as its body; replaced with opaque
  multi-line text that exercises YAML encoding fidelity (colons,
  indentation, code fences, pipes) without implying any canonical
  schema, since the store does not parse OutputFormat. (3) The
  negative-case assertion in
  `internal/seed/output_format_schema_test.go` was
  `strings.Contains(msg, "worker") || strings.Contains(msg, "field")`
  — the `"field"` disjunct was wide enough that any unrelated
  missing-required error would satisfy it; tightened to
  `strings.Contains(msg, "field worker not found")`, the exact
  yaml.v3 strict-decode format already asserted by three other tests
  in `internal/mission/`. (4) Both `implementer.yaml` and
  `test-engineer.yaml` shipped `open_questions: ["omit this key
  entirely if you have no unresolved questions"]` — instructional
  text that parses as a valid entry; a worker who submitted the
  template verbatim would ship the instruction as a real open
  question. The `open_questions` key is removed from both template
  bodies (`omitempty` on the struct makes its absence valid) and
  the guidance is folded into the leading YAML comment block.

- **Role-based `PostToolUse` hook command changed from `tail -20`
  to `head -n 60`** (`ethos-b5g`) — the 9ai.2 hook ran
  `(cd "$CLAUDE_PROJECT_DIR" && make check) 2>&1 | tail -20`
  (originally-shipped form, superseded by this entry) after every
  Write or Edit by a write-enabled role. `make check` is a sequence
  of quiet-on-success stages (go vet, staticcheck, shellcheck,
  markdownlint, then non-verbose `go test -race -count=1`), and
  every stage is silent until something fails. Go compile errors
  short-circuit the sequence at the top in 5-30 lines; a failing
  lint or test stage also surfaces at the top because every
  preceding stage was silent. `tail -20` caught the compile-error
  case (broken-build output is <20 lines) but missed the first
  failing test — non-verbose `go test` still prints one line per
  package on success before the failing package's `--- FAIL:`
  block, and with 13 packages the FAIL block can land past the
  20-line tail window. `head -n 60` catches both cases: compile
  errors at the top and the first-failing-stage output within 60
  lines. The command now reads
  `(cd "$CLAUDE_PROJECT_DIR" && make check) 2>&1 | head -n 60`
  — `-n 60` is the POSIX-canonical form; the BSD legacy shortcut
  `-60` is avoided to match the POSIX-sh pin on the rest of the
  command. Hook stays advisory, not blocking — the pipe to `head`
  still masks the exit code, so Claude Code does not gate the next
  Write on a broken build. This is the intentional shape: blocking
  the next Write would create user-hostile friction during
  refactors where intermediate states are knowingly broken, and
  Claude Code has no `--skip-hook` escape hatch. The canonical
  example and language in `docs/agent-identity-spec.tex`
  §Role-Based Hooks are updated in sync: "behavioral enforcement"
  softens to "visible enforcement" and a POSIX-sh pin note
  documents that the command runs under `/bin/sh` and must avoid
  bashisms like `set -o pipefail` and process substitution.
  Write-enabled agent files (bwk, mdm, adb, rmh) regenerate with
  the new command on the next SessionStart; review-only agent
  files (djb) are unchanged because they have no hooks block.
  **No user action required — regeneration is automatic on the
  next SessionStart.**
- **`ethos resolve-agent` now exits 1 on config read/parse errors**
  (`ethos-dc0`) — previously exited 0 with the error on stderr, which
  made the exit code meaningless for shell scripts gating on it.
  Post-fix, a malformed `.punt-labs/ethos.yaml` or a permission error
  produces a non-zero exit. Scripts that invoke `ethos resolve-agent`
  in a pipeline under `set -e` should either use `|| true` to preserve
  the old fail-open behavior (matching `hooks/session-start.sh`) or
  check the exit code explicitly.
- **`mission show --json` and MCP `mission show` payload shape**
  (Phase 3.6 round 3, `ethos-07m.10`) — both surfaces now serialize
  a new `mission.ShowPayload` struct that embeds `*Contract` and adds
  sibling `results` (always an array, never `null`) and optional
  `warnings` (omitempty) fields. This replaces the round-2 hand-rolled
  `map[string]any` that silently dropped the Contract's `session` and
  `repo` fields and unconditionally emitted every `omitempty`-tagged
  field on open missions. Any consumer decoding directly into
  `mission.Contract` still works — the embedded pointer serializes
  the Contract fields identically, and `omitempty` is honored. A
  consumer that was decoding the round-2 map into a custom struct
  with an enumerated field list will now see `session`, `repo`, and
  the omitted empty fields correctly. The new `warnings` field
  surfaces corrupt sibling-file failures that previously returned
  `"results": []` indistinguishable from "no result submitted", so
  scripted MCP callers gain a signal the CLI-only stderr channel did
  not carry. The `mission show` hook formatter
  (`internal/hook/format_output.go`) now renders a `Results:` section
  (and an empty-state `(none)` marker) and a `Warnings:` section when
  non-empty — previously the agent-facing MCP rendering dropped the
  results field entirely. Round 3 also makes the `mission show` CLI
  empty-state render `Results: (none)` so an operator running `show`
  on a fresh mission sees the section exists and is empty; adds a
  paragraph to `ethos mission close --help` documenting the result
  gate and the remediation path; and unifies the error-wrapper style
  in `validateFileChange` and Contract `validate` so both read
  `field: <cause>`. Round 4 (mdm finding N1) removes a stale early
  `return` in `runMissionShow` so a corrupt `.results.yaml` still
  renders the Results header and `(none)` marker on stdout — an
  operator piping `ethos mission show <id> 2>/dev/null | less` no
  longer loses the section entirely, and the stderr warning still
  carries the load failure. Round 5 (Copilot finding) closes the
  on-disk trust symmetry gap in `decodeResultsFile`: the write path
  (`AppendResult`) has always refused a result whose self-declared
  `mission` field disagrees with the target mission, but until now
  the read path did not. An attacker with local write access to
  `~/.punt-labs/ethos/missions/<id>.results.yaml` could hand-edit
  the file to contain a forged result claiming a different mission,
  and the close gate would accept it as long as the round number
  matched. The decoder now rejects any `results[i].mission` that
  does not equal the target, naming both IDs in the error —
  symmetric with the Phase 3.1 round-3 `KnownFields(true)` fix.
  Round 6 (Bugbot finding) closes the parallel miss of the round-4
  Results fix on the Reflections side of `runMissionShow`: a corrupt
  `.reflections.yaml` now still renders the `Reflections:` header
  and `(none)` marker on stdout, with the load failure on stderr,
  matching the symmetric Results behavior. `printReflections` on
  empty input now emits the section header and `(none)` marker
  instead of returning silently — parallel to the round-3 E1 fix
  for `printResults`.

### Added

- **SessionStart working context (`ethos-gcq.1`)** — `HandleSessionStart`
  now emits a `## Working Context` section with git branch, uncommitted
  change count and file paths (capped at 20), and unpushed commit count.
  Advisory only — returns empty on non-git directories or git failures.
- **Role-based safety constraints (`ethos-gcq.2`)** — Roles can declare
  `safety_constraints` (tool + message pairs) that appear as a
  `## Safety Constraints` section in generated agent files.
- **Session audit logging (`ethos-gcq.3`)** — PostToolUse hook appends
  one JSONL line per tool invocation to a per-session audit log at
  `~/.punt-labs/ethos/sessions/<id>.audit.jsonl`.
- **`ethos mission result --verify` cross-checks declared counts
  against `git diff --numstat` (`ethos-2e4`)** — adds an optional
  `--verify` flag (with a companion `--base` flag that defaults to
  `main`) to `ethos mission result` that runs
  `git diff --numstat <base>..HEAD` before the result lands and
  rejects the submission when any declared `files_changed` entry is
  absent from the diff or carries counts that disagree with git's
  numstat output; the error names the path and both count pairs.
  A path present in the diff but not declared in `files_changed`
  emits a warning to stderr and does not reject — workers may
  legitimately omit auto-generated files from their accounting. The
  flag is off by default; existing `mission result` behavior is
  byte-for-byte unchanged when `--verify` is not set. The verify
  code path lives in `cmd/ethos/mission.go` (CLI surface), not in
  `internal/mission/`, because the mission package is the trust
  boundary for persisted artifacts and git is a consumer-side
  convenience. Surfaced during Phase 3 dogfood on PR #199.
- **`Role.OutputFormat` field for structured agent handoff
  (`ethos-9ai.3`)** — `internal/role/role.go` gains an optional
  `OutputFormat string` field with YAML tag `output_format,omitempty`
  and matching JSON tag. When set, `internal/hook/generate_agents.go`
  emits a new `## Output Format` section as the LAST block of the
  generated `.claude/agents/<handle>.md` body — after the `Talents:`
  line, after `## What You Don't Do`, after every other section. The
  role provides only the body; the generator owns the heading. Empty
  field omits the section entirely (no empty heading, no trailing
  blank line). The field is free-form markdown with no validation —
  same trust boundary as `responsibilities` and the other string
  fields, since role YAML is git-tracked and human-reviewed. All six
  starter sidecar roles in `internal/seed/sidecar/roles/*.yaml` ship
  with templates tailored to their category: writer roles
  (`implementer`, `test-engineer`) get a `RESULT`-shaped template
  with `files_changed` and `evidence`; review roles (`reviewer`,
  `architect`, `security-reviewer`) get a `FINDINGS`-shaped template
  with `severity` and `location`; the `researcher` role gets a
  `RESEARCH`-shaped template with `sources` and `options`. The
  schema change is purely additive — existing role YAML without the
  field loads identically to before. To add `output_format` to a
  custom role, edit the role YAML directly and set the field using a
  YAML literal block scalar (`output_format: |`); see
  `internal/seed/sidecar/roles/implementer.yaml` for an example. The
  Punt Labs team roles in `.punt-labs/ethos/roles/*.yaml` deliberately
  do NOT set the field in this bead (a follow-up against
  `punt-labs/team` will populate them), so this PR is null-effect on
  the five Punt Labs team agent files regenerated by the session-start
  hook in this repo; users who run `ethos seed` and regenerate agents
  from the sidecar roles will see the new section.

- **Generated agent files include a `PostToolUse` hook that runs
  `make check` after every Write or Edit (`ethos-9ai.2`)** —
  `internal/hook/generate_agents.go` injects a `hooks:` block in the
  frontmatter of every generated `.claude/agents/<handle>.md` whose
  role `tools` list contains `Write` or `Edit`. The block is fixed
  shape with no per-role customization: a single `PostToolUse` entry
  matching `Write|Edit` and running the command
  `(cd "$CLAUDE_PROJECT_DIR" && make check) 2>&1 | tail -20` (the
  originally-shipped form; superseded by `ethos-b5g` which changed
  the window to `head -n 60` — see the `### Changed` section above). The
  command pins cwd to the project root via `$CLAUDE_PROJECT_DIR`
  (exposed to hook commands by Claude Code) so `make check` never
  fails with "No rule to make target" when the sub-agent has cd'd
  into a subdirectory. Claude Code loads the block when it spawns
  the sub-agent, so vet/lint/test failures surface at the point of
  the write instead of three rounds later. Review-only roles whose
  tools list excludes both `Write` and `Edit` (e.g., the
  `security-engineer` role used by djb with `Read, Grep, Glob, Bash`)
  emit no `hooks:` block at all — their tool restrictions already
  prevent the matcher from firing. Detection is exact-string
  membership: no case folding, no substring matching, no inference
  from related names like `MultiEdit` or `WriteFile`. The hooks block
  sits between the existing `skills:` block and the closing `---`
  delimiter. No schema change — `Role` gains no new field; the
  existing `tools` list is the signal.

- **Generated agent files include a `## What You Don't Do` section
  derived from `reports_to` edges in the team graph (`ethos-9ai.1`)** —
  for each `reports_to` edge from an agent's role to a target role,
  the target's `responsibilities` are listed under "What You Don't Do" with
  parenthetical attribution: `- release management (coo)`. The
  preamble names the reporting target(s) with Oxford comma joining:
  `You report to coo.`, `You report to coo and ceo.`, or
  `You report to coo, ceo, and cto.`. Roles with no `reports_to` edges
  get no section. Responsibility strings are normalized (whitespace
  trimmed, embedded newlines collapsed, empty entries skipped). Missing
  target roles and non-`reports_to` edges from the agent's role log a
  stderr warning at generation time. Only `reports_to` is honored;
  `collaborates_with` and `delegates_to` are future work. This round
  also tightens blank-line discipline in the generated body — every
  `##` heading now has a blank line below it, and every list has a
  blank line between its last bullet and the following `Talents:` line.

- **Generated agent files now include a `skills:` block listing
  `baseline-ops` in frontmatter (`ethos-9ai.4`)** —
  `internal/hook/generate_agents.go` unconditionally emits a
  `skills:` block with `baseline-ops` as the sole entry, placed
  after the optional `model:` line and before the closing `---`
  delimiter:

  ```yaml
  skills:
    - baseline-ops
  ```

  When Claude Code spawns a sub-agent from one of these files, it
  reads the frontmatter and loads
  `~/.claude/skills/baseline-ops/SKILL.md` (deployed by `ethos seed`
  since `ethos-l9d`) into the sub-agent's context, so every generated
  sub-agent inherits operational discipline — dedicated tool usage,
  verification after changes, no commits, scope discipline, security
  basics, progress tracking, concise output — without the project
  author having to remember to add the skill manually to each agent
  file. The injection is unconditional: no opt-out, no per-role
  override, no configuration. A future bead can add per-role skill
  lists to the `Role` struct if a use case emerges, but the MVP is
  the unconditional default.
- **`/mission` skill MVP (Phase A, `ethos-9ai.5`)** — a new
  `~/.claude/skills/mission/SKILL.md` is deployed by `ethos seed`
  alongside the existing `baseline-ops/SKILL.md`. The skill teaches
  Claude how to scaffold a Phase 3 mission contract from
  conversation context, register it via `ethos mission create
  --file <path>`, and spawn the worker with `Agent(subagent_type,
  prompt, run_in_background=true)`. Every field in the scaffolded
  YAML maps to the typed `mission.Contract` schema (DES-031); the
  skill walks through the six-step flow (resolve worker, scaffold
  YAML, pick evaluator, create, spawn, track) and includes a
  marquee worked example. This closes the last gap in Phase 3:
  the runtime (write-set admission, frozen evaluator, bounded
  rounds, result artifacts, event log) was enforced at the store
  boundary, but there was no user-facing interface to drive it.
  `docs/mission-skill-design.md` is rewritten to match the
  Phase 3 schema (the prior version predated Phase 3.1 and
  described a freeform contract format that never shipped).
  Phases B (slash command) and C (write-set conflict detection,
  bead integration) remain PLANNED.

- **Phase 3.7: append-only mission event log reader API**
  (`ethos-07m.11`, rounds 1–3) — a public `Store.LoadEvents(missionID)`
  method, a new `ethos mission log <id>` CLI subcommand, and a new
  MCP `mission log` method expose the JSONL event audit trail every
  Phase 3.1+ writer has been quietly appending to. The reader is
  additive: the writer (`appendEvent`, `appendEventLocked`, every
  existing caller) is unchanged. `LoadEvents` returns `([]Event,
  []string, error)` — events in on-disk order, warnings naming any
  unparseable line numbers, error for unrecoverable I/O failures.
  One corrupt line does not erase the log: each line is decoded
  independently with `DisallowUnknownFields` (trust-boundary
  symmetric with the reflection and result loaders), and a failing
  line produces a warning while the rest of the file still decodes.
  Round 2 hardening (four reviewers, 4 HIGH + 5 MEDIUM + 4 LOW):
  the line scanner uses `bufio.Reader.ReadString` instead of
  `bufio.Scanner` so a single line larger than any fixed cap no
  longer silently truncates the tail of the log (H1); warnings are
  sanitized at source via a new `sanitizeWarning` helper so an
  attacker with local write access cannot forward terminal control
  sequences through decode-error strings to operator terminals or
  MCP consumers (H2); a non-RFC3339 `ts` is rejected at decode time
  with a warning rather than silently dropped at `--since` filter
  time, closing a count mismatch between the same audit trail read
  with and without `--since` (H3); `LoadEvents` adds an
  `os.Stat(contractPath)` existence check before any log read so a
  bogus mission ID errors symmetrically with `LoadReflections` and
  `LoadResults` (H4); the log file is stat-checked before read and
  rejected if larger than 16 MiB or if a directory sits at the
  expected path (M3, M4); the CLI `printEventLog` now emits a
  leading `-` bullet prefix matching the MCP walker and sibling
  subcommands (M1); warnings render as an in-band `Warnings:`
  footer on stdout in human mode so an operator piping the output
  to a file still sees damage (M2); the long `--help` text
  documents the wrapped `{"events": [...], "warnings": [...]}`
  JSON shape and the empty-`--event` semantics (M5, L4); the
  `--since` error carries a human-readable RFC3339 hint without
  leaking the Go time reference layout (L1); the symlink test is
  renamed to flag the known weakness and cross-references bead
  `ethos-jjm` for the follow-up that hardens all four loaders
  together (L3); and the two `parseEventTypes`/`parseEventTypeList`
  helpers carry cross-reference comments pinning the intentional
  13-line duplication (K1). Two new equivalence classes (27
  oversized-line, 28 unparseable-ts) join the round 1 26-class
  test table. Missing file and empty file both still return
  `[]Event{}, nil, nil`, matching `LoadResults` convention. The
  CLI subcommand accepts
  `--json` for a `mission.LogPayload` wire shape (events slice plus
  omitempty warnings), `--event <type,list>` for event-type
  filtering, and `--since <RFC3339>` for time filtering; both
  filters are AND-composed. Unknown event type strings are
  accepted (event types are forward-compatible — future phases may
  add `worker_spawned`, `round_started`, etc. without a reader
  change). The new DES-020 `formatMissionLog` walker in
  `internal/hook/format_output.go` renders the events list for the
  MCP hook surface with one bullet per event plus a Warnings
  section on partial decode. Mission identity is enforced via the
  file path (the `Event` schema has no top-level mission_id field —
  `logPath` runs the ID through `filepath.Base` as defense in
  depth); a caller-supplied `mission` key inside the free-form
  `Details` map is opaque payload, not identity, so the reader
  preserves it untouched. There is no public writer path: DES-031
  round 3 unexported the writer as a deadlock footgun, and 3.7
  does not re-introduce one. Round 3 review-cycle polish (1 MEDIUM +
  4 LOW findings carried from round 2's own fix work): the
  `runMissionLog` godoc (`cmd/ethos/mission.go`) no longer claims
  warnings go to stderr — the comment now matches the M2 fix that
  routes them to the stdout footer (R3-M1); `FilterEvents` converts
  its silent `continue` on an unparseable in-memory ts into a loud
  error (`event N has unparseable ts "..."`) so a future caller
  constructing `Event` values directly and bypassing the decoder
  gets a programmatic signal instead of a shorter-than-expected
  result slice (R3-M2); `LoadEvents` opens the log file once and
  reads through `io.LimitReader(f, maxLogSize+1)` with a post-read
  length check for the overflow byte, closing the TOCTOU window
  where a concurrent writer could grow the file past the 16 MiB
  cap between the old `os.Stat` and `os.ReadFile` pair (R3-L1);
  `LoadEvents` now rejects a malformed `missionID` at the API
  boundary via `missionIDPattern.MatchString` before any stat or
  open, so raw attacker-controlled bytes never reach a downstream
  `*fs.PathError` string that the CLI or MCP walker forwards to
  operator terminals (R3-L2) — this aligns the reader with
  `Store.Create` and the other sibling write APIs and tightens
  `TestLoadEvents_TraversalIDCannotEscape` to assert the new
  upfront refusal rather than the old collapse-and-succeed path;
  and the reader-error wrap inside `decodeEventLog` now routes the
  error string through `sanitizeWarning` as belt-and-suspenders
  for the file-handle reader introduced by R3-L1 (R3-L3). Three
  new round 3 tests:
  `TestFilterEvents_InMemoryBadTSReturnsError`,
  `TestLoadEvents_RejectsMalformedMissionID`, and
  `TestLoadEvents_GrowsPastCapDuringRead`. Round 4 (two Bugbot
  findings on PR #184, both LOW): `FilterEvents` now collapses a
  non-nil-but-empty `typeSet` back to `nil` after trimming the
  caller's `types` slice, so a whitespace-only filter input (e.g.
  `[]string{"  "}` or `[]string{"", "\t"}`) behaves as "no type
  filter" — matching the godoc's "empty types slice or nil means
  all types" contract instead of silently dropping every event
  (B1, sibling to the round 3 R3-M2 silent-drop closure);
  `formatMissionLog` in `internal/hook/format_output.go` renames
  its inner `summary` variable to `detailSummary` so it no longer
  shadows the outer panel-title `summary`, removing a maintenance
  tripwire for any future reader (B2). One new test,
  `TestFilterEvents_WhitespaceOnlyTypesActsAsNoFilter`, covers
  three whitespace-only input variants plus the empty-slice
  regression. Round 5 (Copilot finding, LOW, defensive): the
  non-EOF read-error path in `decodeEventLog` now derives the
  attempted line number from whether `bufio.Reader.ReadString`
  handed back a partial line along with the error. Before the fix,
  a partial-line + non-EOF error unconditionally reported
  `line lineNo+1: reading: ...`, but `lineNo` had already been
  bumped above for that same partial line — off by one on the
  exact byte the reader stumbled over. This is dead code against
  the production `bytes.NewReader` path (which only returns
  `io.EOF`), but a future caller wiring a file-backed reader would
  have seen mis-attributed post-mortem warnings. The helper
  `decodeEventLogFromReader(io.Reader)` is split out from
  `decodeEventLog([]byte)` so a test-only `scriptedReader` can
  inject the non-EOF branch; the byte-slice entry point keeps its
  empty-input fast path. One new test,
  `TestDecodeEventLog_NonEOFReadErrorReportsAttemptedLine`, pins
  both the partial-line case (load-bearing) and the empty-line
  regression. Round 6 (two Copilot findings on PR #184, both
  trivial): the `runMissionLog` comment that explained the round 2
  M2 stdout-footer fix no longer reads `silent-failure silent-
  failure-hunter` — the duplicated phrase collapsed the noun
  (`silent failure`) into the reviewer agent name
  (`silent-failure-hunter`) and broke reading flow (C1); and the
  `ethos-07m.11` bead description in `.beads/issues.jsonl` no
  longer claims the log path ends in `.log` with an aspirational
  event list (`worker_spawned`, `round_started`, `round_ended`,
  `reflection_recorded`, `evaluator_spawned`, `evaluator_finished`,
  `mission_closed`) that DES-037 and the Phase 3.1 writer
  explicitly deferred — it now names the actual `.jsonl` sibling
  file and the actual emitted event set (`create`, `update`,
  `close`, `reflect`, `verify`, `result`) phase by phase, and
  credits Phase 3.7 with the reader API rather than the CLI alone
  (C2). No code changes beyond the comment edit; no test changes.
- **Structured result artifacts and close gate** (Phase 3.6,
  `ethos-07m.10`) — worker output is no longer prose. A new
  `mission.Result` type in `internal/mission/result.go` pins a
  closed schema (`mission`, `round`, `verdict`, `confidence`,
  `files_changed`, `evidence`, `open_questions`, `prose`) with
  strict `KnownFields(true)` decoding, full validation (verdict
  enum, confidence in `[0.0, 1.0]` excluding NaN, evidence
  non-empty, path containment, control-character rejection), and
  append-only sibling storage at `<id>.results.yaml`. `Store.Close`
  now gates every terminal transition (`closed`, `failed`,
  `escalated`) on a valid result artifact for the mission's current
  round; the refusal message names the mission, the round, and the
  submission command, and the close event in the JSONL log records
  the satisfying result's `round` and `verdict` so auditors can
  reconstruct the gate decision without scanning back. The gate
  lives at the store boundary so CLI and MCP fire it identically —
  there is no override flag. New CLI subcommands `ethos mission
  result <id> --file <path>` (write) and `ethos mission results
  <id>` (read) and new MCP methods `mission result` and `mission
  results` mirror the existing reflect/reflections surfaces; `ethos
  mission show` and the MCP `mission show` method carry the result
  log in their output payload so the operator sees the verdict
  without `cat`-ing the sibling YAML. `files_changed` paths are
  cross-checked against the contract's `write_set` via a new
  asymmetric segment-prefix helper `pathContainedBy` — a result
  cannot claim a parent directory of a write_set file entry, and
  the same equivalence class of malformed paths (absolute,
  traversal, control characters, drive letters, root claims,
  parent-prefix) is rejected at both admission and result
  submission. Author fields are normalized via `strings.TrimSpace`
  in `AppendResult` and `AppendReflection` so whitespace does not
  pollute the audit trail or event log. `Store.List` is taught
  about the new `.results.yaml` sibling in `isContractFile`,
  closing the Phase 3.4 round-2 regression surface for the new
  file. The Phase 3.1–3.5 primitives are untouched: schema,
  conflict check, frozen-evaluator hash, round-advance gate, and
  verifier isolation are all preserved. To recover from the
  close-gate refusal, submit a result via `ethos mission result
  <id> --file <path>` (or the MCP `mission result` method); to
  recover from a files_changed-containment refusal, edit the
  result YAML so every declared path lives under an entry of the
  mission's `write_set`, or update the contract via a new mission
  if the write_set needs widening.
- **Verifier isolation** (Phase 3.5, `ethos-07m.9`) — two new runtime
  gates layered on top of the Phase 3.1–3.4 primitives. At
  `Store.Create`, the contract is refused if `worker` and
  `evaluator.handle` resolve to the same handle, OR if a wired
  `RoleLister` reports that the worker and evaluator share a
  team-scoped role binding (`team/role`) or a role slug after
  canonicalization. Both refusal modes name both handles, the
  conflicting binding(s), and the recovery path. The role-overlap
  check is opt-in via the new `Store.WithRoleLister` method; the CLI
  and MCP wire it from the same live identity, role, and team stores
  the frozen-evaluator hash uses. At `SubagentStart`, when the
  spawning subagent matches the evaluator handle of any open mission,
  the hook REPLACES the normal persona/extension injection with a
  Phase 3.5 isolation block: the mission contract YAML
  byte-for-byte from disk, the success criteria pinned at launch,
  and a file allowlist derived from the mission's `write_set` plus
  the contract file path. The isolation block carries an explicit
  directive that the verifier must NOT read the worker's scratch
  state, the parent transcript, or any file outside the allowlist.
  Non-verifier spawns and spawns whose only matching missions are
  closed are unchanged — the isolation gate fires only for open
  missions whose evaluator handle matches the spawning agent. The
  Phase 3.1/3.2/3.3/3.4 primitives are untouched: schema, conflict
  check, frozen-evaluator hash, round-advance gate, and reflection
  storage are all preserved exactly. To recover from a role-overlap
  refusal, either name a different evaluator handle or rebind one
  of the two identities to a different role via
  `ethos team add-member` (the gate compares `team/role` bindings
  after canonicalization). To recover from a worker-equals-evaluator
  refusal, assign a distinct reviewer.
- **Bounded rounds with mandatory reflection** (Phase 3.4,
  `ethos-07m.8`) — `Contract` gains a `current_round` field, and a
  new `Reflection` type plus the `Store.AdvanceRound` gate make
  `Budget.Rounds` enforceable. Reflections are typed (round, author,
  converging, signals, recommendation enum, reason) and append-only:
  `Store.AppendReflection` refuses duplicate rounds, refuses
  reflections whose round does not match the contract's
  `current_round`, and refuses reflections on closed missions. The
  round-advance gate refuses to bump `current_round` when (a) the
  current round has no reflection on disk, (b) the reflection
  recommends `stop` or `escalate` (the leader's `reason` is surfaced
  verbatim), or (c) advancing would exceed `Budget.Rounds`.
  Reflections live alongside the contract in a sibling
  `<id>.reflections.yaml` file so the contract itself stays pure.
  Three new `mission` subcommands wire this to operators —
  `ethos mission reflect <id> --file <path>` to record a reflection,
  `ethos mission advance <id>` to bump the round, and
  `ethos mission reflections <id>` to dump the round-by-round log.
  The `mission` MCP tool gains matching `reflect`, `advance`, and
  `reflections` methods, each with a formatter in
  `internal/hook/format_output.go` (DES-020). The new
  `round_advanced` and `reflect` events are appended to the
  per-mission JSONL log so the round lifecycle is auditable. The
  Phase 3.1/3.2/3.3 primitives are untouched: existing `Validate`
  rules still hold, the cross-mission write_set conflict scan still
  runs, and the frozen-evaluator hash and verifier-spawn gate are
  unchanged. To unblock a `stop`/`escalate` refusal or a
  budget-exhausted refusal, close the mission via
  `ethos mission close <id>` (optionally `--status failed` or
  `--status escalated`) and create a replacement contract with a
  revised scope or budget.
- **Frozen evaluator with content hash pinning** (Phase 3.3,
  `ethos-07m.7`) — `Store.ApplyServerFields` now resolves the
  evaluator handle through the live identity, role, and team stores
  and pins a sha256 of the resolved content (DES-033) into
  `Contract.Evaluator.Hash`. The hash covers personality, writing
  style, talents (in declaration order), and every (team, role)
  assignment for the evaluator (sorted lexicographically). Resolution
  failure is fatal: a mission whose evaluator cannot be loaded fails
  create with no on-disk artifacts. The SubagentStart hook
  (`HandleSubagentStartWithDeps`) recomputes the hash on every
  verifier spawn and refuses spawns whose pinned hash disagrees with
  the current content. The mismatch error aggregates every drifted
  open mission into a single multi-line block, showing the pinned
  and current rollup hash prefixes alongside a per-section breakdown
  (personality, writing_style, each talent, each role) so the
  operator can see which source file they edited. To recover from a
  drift failure, revert the edit to the evaluator's identity content
  or close and relaunch the mission(s) with the new content. Pre-3.3
  missions with empty `Evaluator.Hash` are allowed through with a
  stderr warning so the upgrade path remains clean.
  Closed/failed/escalated missions are out of the gate's purview.
  New `internal/mission/hash.go` defines the deterministic hash
  function, the `IdentityLoader`/`RoleLister` interfaces, and the
  `EvaluatorHashBreakdown` struct returned by
  `ComputeEvaluatorHashBreakdown`; `NewLiveHashSources` adapts the
  live stores. CLI and MCP create paths build the same `HashSources`
  so contracts launched from either surface produce identical hashes.
- **Write-set admission control** (Phase 3.2, `ethos-07m.6`) —
  `Store.Create` rejects a new mission whose `write_set` overlaps any
  currently-open mission's `write_set`. Overlap is segment-prefix on
  cleaned paths: `internal/foo` blocks `internal/foo/bar.go` but
  `internal/foo` does NOT block `internal/foobar`. Closed, failed,
  and escalated missions are out of the registry. A new
  directory-level create lock (`<missionsDir>/.create.lock`)
  serializes the conflict scan and the write so two concurrent
  Creates with disjoint mission IDs cannot both pass the scan and
  both write. The error names every blocking mission by ID, worker,
  and overlapping path — one line per blocker. CLI exit code is 1;
  MCP returns a structured tool error. To unblock, close the named
  mission or re-scope the new contract's write_set to disjoint paths.
- `mission` subcommand for creating, listing, and closing mission
  contracts — the typed delegation artifact that is the foundation
  of Phase 3 workflow primitives (`ethos-07m.5`). Creation is
  file-only (`--file <path>`); strict YAML decode with unknown-field
  rejection. Non-JSON mode is silent on success; `--json` emits the
  persisted contract.
- `mission` MCP tool with methods create, show, list, close. Full
  formatter in `internal/hook/format_output.go` (DES-020) sharing a
  single `text/tabwriter` layout with the CLI so the two surfaces
  cannot drift.
- `internal/mission/` package: Contract schema, filesystem store with
  flock-protected concurrency, shallow-copy Update semantics (failed
  Update leaves the caller's struct untouched), strict KnownFields
  YAML decode on every read path (Load and Close's loadLocked) so
  attacker-dropped fields cannot slip past the on-disk trust
  boundary, daily ID generator with `[1, 999]` counter bounds that
  reject exhaustion and poisoned counter files, append-only JSONL
  event log, and validation enforcing mission ID format, RFC3339
  timestamps, control-character rejection in identity handles and
  write_set entries, path-traversal and null-byte rejection,
  round budget bounds, and required fields. The Evaluator's
  `pinned_at` is server-controlled at create time on every entry
  point (CLI and MCP).
- `internal/mission/filter.go` — shared `StatusMatches` helper used by
  both the CLI and the MCP list handlers.

### Fixed

- **`team.Store.Load` silently accepted structurally-invalid team
  YAML** (`ethos-2z2`) — the loader unmarshaled a team file and
  returned it without calling `Validate`, so a hand-edited team
  with a typo'd `collaboration.from` (e.g. `go-speciallist` instead
  of `go-specialist`) silently matched zero members at derivation
  time and produced no warning. The 9ai.1 round 2 fix added a
  narrow typo check for `collaboration.Type` in the anti-
  responsibility generator, but the symmetric check for typo'd
  `From` values was deferred to this bead because the right fix is
  at the store layer, not the consumer. `team.Validate` is now
  split into `ValidateStructural` (pure function: slug rules,
  member and collaboration invariants — no cross-package lookups)
  and the full `Validate` (calls `ValidateStructural` first, then
  runs the identity and role existence callbacks). `Store.Load`
  calls `ValidateStructural` after `yaml.Unmarshal` and wraps any
  error as `validating team %q: %w`. Every previously-valid team
  YAML still loads unchanged; only files that were silently-
  malformed now fail loudly. The anti-responsibility generator's
  `c.Type != "reports_to"` branch is kept because it still fires
  for valid-but-deferred types (`collaborates_with`, `delegates_to`),
  which are a semantic-level "not handled by MVP" decision — but
  the branch can no longer fire for typo'd or unknown types,
  because `ValidateStructural` rejects those at Load. Three hook
  test fixtures that relied on the silent-accept behavior were
  fixed by adding a dummy team member to fill the previously-
  unfilled collaboration role. **Operational note**: a single
  corrupt team YAML now fails mission-hash computation across all
  evaluators (because `internal/mission/hash.go` walks every team);
  this is fail-closed by design per DES-033 (silent-hash-bypass is
  the worse failure mode) — the remediation is to fix or remove the
  broken team file, not to delete the blocked mission.
- **`GenerateAgentFiles` swallowed `LoadRepoConfig` errors**
  (`ethos-9ai.6`) — the SessionStart hook silently returned nil for
  any non-nil error from `resolve.LoadRepoConfig`, so a malformed
  `.punt-labs/ethos.yaml`, a permission-denied read, or any other
  I/O error produced no signal. `LoadRepoConfig` already distinguishes
  "file not found" (returns `nil, nil`) from real errors, so the
  caller now propagates every non-nil error as
  `fmt.Errorf("generate agents: %w", err)` and the "unconfigured
  repo" case stays silent via the existing `cfg == nil` branch.
- **`GenerateAgentFiles` reported success on partial failure**
  (`ethos-9ai.7`) — the partial-failure check
  `expected > 0 && generated == 0` only caught the total-failure
  case, so a team where 5 of 10 agents failed at mkdir or WriteFile
  returned nil. The check is now `generated < expected` and the
  error message names both counts and the failed members:
  `generated %d of %d expected agent files (failed: bwk, mdm)`.
- **`HandleSessionStart` discarded `GenerateAgentFiles` errors**
  (`ethos-9ai.6`, `ethos-9ai.7`, round 2) — the two fixes above
  closed the bug at the library boundary, but the only production
  caller (`internal/hook/session_start.go`) logged the returned
  error to stderr and continued, so `ethos hook session-start`
  still exited 0 on a broken config and the end-to-end silent-
  failure class stayed open. `HandleSessionStart` now propagates
  the error up as `fmt.Errorf("generating agents: %w", err)`. The
  shell wrapper's `|| true` still means Claude Code session startup
  is fail-open (correct per `cli.md` §Hook Architecture), but
  direct CLI invocation now surfaces a non-zero exit code for
  `ethos doctor` and manual debugging. Known gap: `resolve.ResolveAgent`
  has the same silent-swallow pattern at `internal/resolve/resolve.go:170-174`
  and swallows malformed-config errors before `HandleSessionStart`
  reaches `GenerateAgentFiles`. Filed as `ethos-dc0` for a parallel
  fix.
- **`resolve.ResolveAgent` and `resolve.ResolveTeam` swallowed
  `LoadRepoConfig` errors** (`ethos-dc0`) — the 9ai.6 r2 fix closed the
  silent-swallow class at the `GenerateAgentFiles` → `HandleSessionStart`
  boundary, but a broken `.punt-labs/ethos.yaml` never reached that
  boundary: both resolve functions logged to stderr and returned `""`,
  and `HandleSessionStart`'s `if agentPersona == ""` early-return fell
  back to the human one-liner before the `GenerateAgentFiles` call site
  was executed. Users with a malformed config saw a one-line "Ethos
  session started. Active identity: ..." in the Claude Code session
  and nothing else — the full error chain (`yaml: line ...: did not
  find expected ...`) was hidden on stderr, which Claude Code does not
  surface. Both functions now have signature `(string, error)` and
  return the wrapped error — `"resolve agent: %w"` and
  `"resolve team: %w"` (operation-noun form) — while preserving the
  `("", nil)` contract for the legitimate no-repo (`repoRoot == ""`)
  and not-configured (`cfg == nil`) cases. Callers handle the error
  per their operational role: `HandleSessionStart` fail-closes
  (matches the 9ai.6 r2 C1 pattern, wraps the inner error as
  `"resolving agent: %w"` — gerund outer, operation-noun inner, the
  same distinct-verbs convention 9ai.6 uses for `generate agents`
  vs `generating agents` — and returns up the stack);
  `BuildTeamSection` fail-opens with a stderr log (its documented
  contract is "Returns empty string ... on any load error");
  `runResolveAgent` in `cmd/ethos/main.go` prints to stderr and
  exits 1 so `ethos doctor` and manual debugging surface the
  failure; `CheckDefaultAgent` in `internal/doctor/doctor.go`
  returns `err.Error(), false` as a diagnostic state (no `"error: "`
  prefix — doctor's FAIL status column already signals the failure).
  The shell wrapper's
  `|| true` still keeps Claude Code session startup fail-open at the
  process boundary (per `cli.md` §Hook Architecture); the new
  fail-closed binary behavior is the signal for direct CLI invocation.
  Closes the "known gap" note on the 9ai.6+9ai.7 r2 entry above, and
  the 9ai.6 r2 regression test
  (`TestHandleSessionStart_GenerateAgentsErrorPropagates`) gains a
  companion test (`TestHandleSessionStart_ResolveAgentErrorPropagates`)
  that now exercises the malformed-yaml path the original spec
  intended but had to substitute with a missing-team fixture.

## [2.8.0] - 2026-04-04

### Fixed

- **Linux hook stdin hang (DES-029)** — all 6 hook shell scripts hung silently on Linux because Claude Code spawns hooks via `/bin/sh -c`, making `/dev/stdin` inaccessible to the Go binary. Shell scripts now read stdin with `IFS= read -r -t 1` and forward via `printf | binary` over a fresh pipe. Works on both Linux and macOS.
- **Go stdin fallback for non-pollable fds** — `readWithTimeout` in `internal/hook/stdin.go` uses a single `f.Read` (not `io.ReadAll`) when `SetReadDeadline` fails on Linux inherited pipe fds. Defense-in-depth behind the shell-level fix.

### Added

- **Fake Claude spawn regression test** — `TestShellScript_SessionStart` reproduces Claude Code's exact hook execution path using Node.js `spawn(shell: true)`. Fails if any hook script uses `< /dev/stdin`. CI requires `actions/setup-node`.
- **Subprocess integration tests** — 6 tests spawning the real ethos binary for each hook event (SessionStart, PreCompact, SubagentStart, SubagentStop, SessionEnd, open-pipe hang).
- **Linux process tests** — 14 tests for `/proc` filesystem parsing: comm truncation, spaces/parentheses in comm, version-named binary normalization, symlink behavior.
- **DES-029** — ADR documenting the root cause chain: Node.js `spawn(shell: true)` → `/bin/sh -c` → `/dev/stdin` inaccessible on Linux.
- **DES-030** — ADR documenting the subprocess integration test strategy and why in-process `os.Pipe()` tests gave false confidence.

## [2.7.0] - 2026-04-04

### Added

- **Baseline operational skill** — `internal/seed/sidecar/skills/baseline-ops/SKILL.md` provides operational discipline (tool usage, verification, scope, security) for sub-agents that lose the default system prompt
- **6 starter roles** — implementer, reviewer, researcher, architect, security-reviewer, test-engineer with tools, responsibilities, and model preferences; available in `internal/seed/sidecar/roles/` for teams to reference or copy
- **10 starter talents** — go, python, typescript, security, code-review, testing, cli-design, api-design, documentation, devops; substantial domain expertise (200-800 lines each) available in `internal/seed/sidecar/talents/` for teams to reference or copy
- **`model` field on Role** — roles can specify a preferred Claude model (opus, sonnet, haiku, inherit); `GenerateAgentFiles` includes it in agent frontmatter; validated against allowlist on save and load
- **Agent definitions guide** — `docs/agent-definitions.md` covering separation of concerns, anti-responsibilities, tool restrictions, baseline ops, output contracts, scope enforcement, context hygiene, common anti-patterns
- **Team setup guide** — `docs/team-setup.md` for third-party users creating teams from scratch
- **Mission skill design** — `docs/mission-skill-design.md` specifying the `/mission` structured delegation skill
- **ETHOS-ROADMAP.md** — 5-phase roadmap with 24 work items across batteries included, production agents, workflow, operational excellence, and ecosystem
- **Persona/role/mission three-layer model** — documented in agent-definitions.md and README as the core thesis for effective agents
- DES-027 (Teams/Roles as first-class concepts) and DES-028 (Persona animation) ADRs
- **`ethos seed` command** — deploys embedded starter roles, talents, skills, and READMEs to `~/.punt-labs/ethos/` and `~/.claude/skills/`; uses `go:embed` so content is available on all install paths; `--force` to overwrite existing files
- **Installer auto-seeds** — `install.sh` calls `ethos seed` after plugin install to deploy starter content automatically

### Changed

- **architecture.tex** — full rewrite from v0.3.3 to v2.6.1 (18 sections, 1388 lines covering all 11 packages)
- **AGENTS.md** — added team/role MCP tools, extension session context, rewrote stale Identity Resolution and Storage Layout sections
- **CLAUDE.md** — added 4 missing packages and 4 missing storage rows to architecture tables
- **README.md** — added Setup, Documentation, and three-layer model sections; added extension session context to features
- DES-015 status updated from PROPOSED to SETTLED

### Fixed

- **CHANGELOG.md** — Unreleased link corrected from v0.3.4 to v2.6.1; added 20 missing version comparison links
- **persona-animation.md** — version v2.2.2 corrected to v2.3.0; updated for DES-022
- **agent-teams.md** — version v2.2.2 corrected to v2.3.0; removed stale ps reference
- **agent-identity-spec.tex** — updated to v2.6.1; SubagentStart extension gap documented as shipped; staleness check updated to content comparison
- **Sidecar READMEs** — skills→talents in 3 files; path references updated to slugs

## [2.6.1] - 2026-04-01

### Fixed

- `SubagentStart` hook now injects extension `session_context` (quarry memory, vox voice, etc.) into sub-agent context

## [2.6.0] - 2026-03-29

### Added

- SessionStart hook generates `.claude/agents/<handle>.md` from ethos identity, personality, writing-style, and role data — agent definitions stay in sync with ethos source automatically
- `tools` field on role YAML schema — source of truth for sub-agent tool restrictions

## [2.5.0] - 2026-03-29

### Added

- `repo` and `host` fields on session roster — populated at session creation from git remote and hostname
- `joined` timestamp on each participant — set when joining via `iam` or `join`
- `session list` shows REPO column
- `session show` shows JOINED column and repo/host in header

### Changed

- `session list`: short session IDs (8 chars), human-readable timestamps (`Sun Mar 29 14:22`)
- `session show` replaces `session roster` as canonical verb (`roster` kept as hidden alias)
- `session show`: accepts session ID argument (full or prefix), infers role (root/primary/teammate)
- `session iam`: requires `--session` when no Claude Code process tree found

### Removed

- ACTIVE column from `ethos identity list`, MCP identity list, and hook output — only showed local session state, missed identities active on other hosts

## [2.4.1] - 2026-03-28

## [2.4.0] - 2026-03-28

## [2.3.0] - 2026-03-28

### Fixed

- **Agent team PID discovery**: `FindClaudePID()` failed for agent team teammates because Claude Code's version-named binary (e.g., `~/.local/share/claude/versions/2.1.86`) has a version string as its filename. PID discovery on macOS (`kern.procargs2`) and Linux (`/proc/<pid>/exe`) now normalizes versioned Claude binaries to the `claude` comm. Teammates now get working ethos sessions with full persona injection.

### Changed

- **PreCompact hook**: emit full persona block + team context instead of condensed 4-line summary — personality, writing style, role, team members with responsibilities, and collaboration graph all survive context compaction
- **PreCompact handler**: refactored to accept `PreCompactDeps` struct with identity, session, team, and role stores
- **PreCompact formatting**: deduplicate opening sentence from personality section, strip redundant top-level headings, skip bullet-only/indented content in sentence extraction
- **Team context**: include writing style summary and talent slugs for each team member
- **CLAUDE.md**: added delegation discipline, collaboration model (Agent Teams + Biff), and workflow tiers (T1/T2/T3)

### Added

- `BuildTeamContext` function — assembles team context block with member names, roles, responsibilities, and collaborations
- Repo config `team:` field — links `.punt-labs/ethos.yaml` to a team definition for automatic team context in hooks
- `skipFirstParagraph`, `stripLeadingHeading`, `isNonProse` helpers for clean markdown processing in PreCompact output
- `docs/agent-teams.md` — comprehensive documentation of Claude Code agent teams: process model, communication, task list format, team config, hook behavior, PID discovery, session behavior, and lifecycle

## [2.2.1] - 2026-03-26

### Fixed

- **PreCompact hook schema**: use top-level `systemMessage` instead of unsupported `hookSpecificOutput` for PreCompact events — fixes validation errors during context compaction

## [2.2.0] - 2026-03-26

### Added

- **Repo-level config**: `.punt-labs/ethos.yaml` for repo-specific identity config (agent, team bindings). Decoupled from the team submodule path. Backward-compatible fallback to old `.punt-labs/ethos/config.yaml`
- **Team-by-repo lookup**: `ethos team for-repo [repo]` CLI command and `for_repo` MCP method — query which team works on a given repository
- `FindByRepo` on team Store and LayeredStore
- `RepoName()` helper — parses org/repo from git remote URL
- `LoadRepoConfig` and `ResolveTeam` in resolve package
- **Role** as first-class concept: `internal/role/` package, `ethos role` CLI, `role` MCP tool, LayeredStore
- **Team** as first-class concept: `internal/team/` package, `ethos team` CLI with add-member/remove-member/add-collab, `team` MCP tool with 8 methods, Z-spec invariant enforcement (referential integrity, non-empty teams, no self-collaboration, dangling collab cleanup)

### Fixed

- `attribute.Store.isNotFound` TOCTOU race — replaced redundant `os.Stat` with `errors.Is`
- `team.LayeredStore.Load` redundant `Exists` call — replaced with `ErrNotFound` sentinel
- Referential integrity check on role deletion — cannot delete a role referenced by a team
- Z specification for teams/roles/identities domain (`docs/teams.tex`) — type-checks with fuzz, animates with probcli

## [2.1.0] - 2026-03-25

### Added

- **Persona animation**: SessionStart hook injects full personality, writing style, and talent slugs into session context
- **PreCompact hook**: re-injects condensed persona block before context compression so behavioral instructions survive compaction
- **SubagentStart persona injection**: subagents with matched identities (e.g., bwk, mdm) get their persona injected automatically at spawn
- Shared persona builder (`BuildPersonaBlock`, `BuildCondensedPersona`) for consistent formatting across all hooks
- Attribute resolution warnings logged to stderr in all hook handlers

### Changed

- Agent definitions (bwk.md, mdm.md) no longer need manual `ethos show` instructions — persona is injected by hooks
- CLAUDE.md Go standards section replaced with reference to org-wide `punt-kit/standards/go.md`

## [2.0.0] - 2026-03-25

### Changed

- **Breaking**: Renamed `persona` parameter to `handle` in all ext commands (CLI, MCP, and Go API `IdentityStore` `Ext*` methods) for consistency with other identity commands
- **Breaking**: Removed `voice` field from identity YAML — voice config now lives in `ext/vox` (DES-019). Auto-migration on Load handles existing files.
- Identity resolution is now layered: repo-local (`.punt-labs/ethos/`) → user-global (`~/.punt-labs/ethos/`) (DES-018)
- All CLI commands and MCP tools use layered resolution by default

### Added

- `LayeredStore` — two-layer identity store with repo-local priority
- `IdentityStore` interface — enables layered and concrete stores interchangeably
- `FindRepoEthosRoot()` — discovers `.punt-labs/ethos/` in the current git repo
- Repo-local identity, talent, personality, and writing style files for the ethos team (claude, jfreeman, bwk)
- `bwk` agent identity — Go specialist sub-agent based on Kernighan's principles

## [1.2.0] - 2026-03-23

## [1.1.0] - 2026-03-22

### Changed

- Consolidated `whoami`, `list_identities`, `get_identity`, `create_identity` into single `identity` MCP tool with `method` parameter
- Refactored all 5 hook shell scripts to thin gates per punt-kit/standards/hooks.md (387 → 30 lines)
- Moved hook business logic from shell to Go (`internal/hook/` package)
- Fixed two-channel display for consolidated MCP tools (tool name mismatch)

### Added

- `ethos hook` CLI subcommand group (session-start, session-end, subagent-start, subagent-stop, format-output)
- Non-blocking stdin reader with open-pipe-no-EOF safety (`internal/hook/stdin.go`)
- `make dev` / `make undev` targets for plugin cache symlink during development (DES-015)
- Delete method handlers for talent, personality, writing_style in two-channel display
- Per-tool sentinel directory check in hook shell scripts

## [1.0.0] - 2026-03-21

### Changed

- Renamed `skill` → `talent` system-wide (DES-014): MCP tool, CLI subcommand, identity YAML field, storage directory, all documentation
- Identity YAML field: `skills:` → `talents:` (breaking — update identity files manually)
- Storage directory: `~/.punt-labs/ethos/skills/` → `~/.punt-labs/ethos/talents/`
- CLI: `ethos skill` → `ethos talent`
- MCP tool: `skill` → `talent`
- Command: `/ethos:skill` → `/ethos:talent`

## [0.8.0] - 2026-03-21

### Added

- `/ethos:list-identities`, `/ethos:get-identity`, `/ethos:create-identity` slash commands

### Changed

- All slash commands namespaced under `/ethos:*` (DES-012) — no top-level deployment to `~/.claude/commands/`

### Removed

- Top-level command deployment from session-start hook (DES-013)
- `jq` settings mutation from session-start hook (DES-013)
- Users upgrading from v0.7.0 must manually delete ethos files from `~/.claude/commands/`

## [0.7.0] - 2026-03-21

## [0.6.0] - 2026-03-21

### Added

- `ethos resolve-agent` command — prints the default agent handle from repo config
- `Store.FindBy(field, value)` — lookup identities by `handle`, `email`, or `github` field
- `resolve.Resolve(store, sessionStore)` — 4-step identity resolution chain: iam declaration → git user.name → git email → $USER
- `resolve.ResolveAgent(repoRoot)` — reads agent handle from `.punt-labs/ethos/config.yaml`
- `resolve.GitConfig(key)` — reads git config values via `git config` subprocess
- `ethos doctor` checks: "Human identity", "Default agent", "Duplicate fields"
- Per-repo agent config via `.punt-labs/ethos/config.yaml` `agent:` field
- Native process tree walking: `/proc/<pid>/stat` on Linux, `sysctl kern.proc.pid` on macOS (replaces `ps -eo` subprocess)

### Changed

- `ethos whoami` is now read-only — resolves identity from iam/git/OS instead of reading `~/.punt-labs/ethos/active`
- `ethos list` marks all session participants with `*` (multiple markers possible)
- `ethos create` no longer auto-sets first identity as active
- MCP `whoami` tool uses `resolve.Resolve()` instead of `Store.Active()`
- MCP `list_identities` marks session participants (multiple `"active": true` entries possible)
- MCP `create_identity` no longer auto-activates first identity
- Session start hook resolves human and agent personas separately
- Usage text now writes to stderr (was stdout, caused garbage in shell captures)

### Removed

- `~/.punt-labs/ethos/active` file — human identity comes from git/OS
- `ethos whoami <handle>` write path — no "set active" operation
- `Store.Active()` method
- `Store.SetActive()` method
- `ErrNoActive` sentinel error
- `RepoConfig.Active` field — repos are multi-user, human identity is per-user
- `ps -eo pid=,ppid=,comm=` subprocess for process tree walking
- 13 attribute MCP tools (`create_skill`, `get_skill`, etc.) replaced by 3 (`skill`, `personality`, `writing_style`) with `method` parameter
- 4 ext MCP tools (`ext_get`, `ext_set`, etc.) replaced by 1 (`ext`) with `method` parameter
- 4 session MCP tools (`session_iam`, `session_roster`, etc.) replaced by 1 (`session`) with `method` parameter

### Added (slash commands)

- `/ethos:skill` — create, list, show, delete, add, remove
- `/ethos:personality` — create, list, show, delete, set
- `/ethos:writing-style` — create, list, show, delete, set
- `/ethos:ext` — get, set, del, list
- `delete` method on all attribute tools (was not exposed via MCP)

## [0.5.0] - 2026-03-20

### Added

- First-class attribute management: `ethos skill`, `ethos personality`, `ethos writing-style` subcommands with create/list/show/add/remove/set
- `internal/attribute` package — generic CRUD for named markdown files with path containment
- Identity attributes (`writing_style`, `personality`, `skills`) now reference markdown files by slug instead of inline strings
- `Store.Load()` resolves attribute content by default; `Reference(true)` option returns slugs only
- `Store.Update()` for read-modify-write on existing identities
- `Identity.Warnings` field for missing attribute file diagnostics
- `Store.ValidateRefs()` rejects Save when referenced attribute files are missing
- Interactive `ethos create` wizard with pick-from-list and create-new sub-flow for attributes
- 13 new MCP tools: `create_skill`, `get_skill`, `list_skills`, `create_personality`, `get_personality`, `list_personalities`, `create_writing_style`, `get_writing_style`, `list_writing_styles`, `set_personality`, `set_writing_style`, `add_skill`, `remove_skill`
- `reference` parameter on `get_identity` and `whoami` MCP tools
- Installer creates `skills/`, `personalities/`, `writing-styles/` directories

### Changed

- `ethos show` displays resolved attribute content with slug headers
- `ethos show --reference` returns slugs only
- `ethos list` uses reference mode (no attribute file reads)
- `ethos create` interactive prompts replaced with attribute picker wizard

## [0.4.0] - 2026-03-19

### Added

- Architecture specification (`docs/architecture.tex`) — LaTeX document covering package map, identity model, extension system, session roster, resolution chain, MCP tool surface, design invariants, and security boundaries
- `scripts/release-plugin.sh` and `scripts/restore-dev-plugin.sh` per plugins standard
- Homebrew formula: `brew install punt-labs/tap/ethos`

### Changed

- Plugin name on main is now `ethos-dev` (prod name `ethos` set at release time)
- Release tags no longer include `-dev` command files

## [0.3.4] - 2026-03-19

### Fixed

- All hooks rewritten to match biff's proven patterns (DES-009)
- SessionStart: removed `INPUT=$(cat)` stdin read that blocked indefinitely (Claude Code doesn't close pipe promptly)
- Subagent/SessionEnd hooks: replaced `INPUT=$(cat)` with `read -r -t 1` (non-blocking with 1s timeout)
- PostToolUse: kept `INPUT=$(cat)` (pipe closes for this event), removed `set -euo pipefail` for graceful degradation, switched to `jq` for JSON output
- hooks.json: removed empty `"matcher": ""` from all non-PostToolUse hooks
- All hooks: added kill switch, `exit 0`, `hookEventName` in output, `PLUGIN_ROOT` from `dirname` not env var

## [0.3.3] - 2026-03-19

### Fixed

- Removed `set -u` from subagent-start, subagent-stop, session-end, and suppress-output hooks (same bug as session-start fix in v0.3.2)

## [0.3.2] - 2026-03-19

### Fixed

- Installer downloads pre-built release binary instead of `go install` (fixes `ethos dev` version display)
- SessionStart hook: removed `set -u` and bash arrays that crash on bash < 4.4 (fixes `SessionStart:startup hook error`)

## [0.3.1] - 2026-03-19

### Fixed

- Installer now force-updates marketplace before plugin install (prevents stale version)
- Installer verifies installed plugin version matches expected version with mismatch warning

## [0.3.0] - 2026-03-19

### Added

- `/session` and `/iam` slash commands with `-dev` variants for plugin parity
- MCP tool permission auto-allow in SessionStart hook (matches biff pattern)
- Persistent PATH setup in installer — appends `~/.local/bin` to shell profile

### Changed

- Refactored `main()` command dispatch from switch to map (cyclomatic complexity 22 → 10)
- Extracted `voiceValue()`, `joinSkills()`, `showExtensions()` from `runShow()` (complexity 16 → 6)
- Applied `gofmt -s` to `identity_test.go`
- SessionStart hook detects dev mode and skips top-level command deployment when running as `ethos-dev`

### Fixed

- `ethos doctor` no longer fails on fresh install when no active identity exists (PASS with guidance instead of FAIL)
- `whoami.md` command: `allowed-tools` corrected from bare string to array
- PostToolUse suppress hook now returns meaningful per-tool summaries instead of generic "Done."

## [0.2.0] - 2026-03-19

### Added

- `ethos uninstall` command — removes Claude Code plugin; `--purge` removes binary and all identity data with confirmation
- Release and Go Report Card badges in README

### Changed

- Installer rewritten with SSH fallback, marketplace check-before-register, uninstall-before-install, post-install verification, temp dir cleanup trap, and conditional doctor success message
- Replaced personal identity data in docs and tests with Firefly characters (Mal Reynolds, River Tam)
- `warn()` and `fail()` in install.sh now output to stderr

## [0.1.0] - 2026-03-18

### Added

- Session roster for multi-participant identity awareness (DES-007)
  - `internal/session/` package with `Store` (flock-based concurrency), `Roster`, and `Participant` types
  - `internal/process/` package for process tree walking (find topmost Claude ancestor PID)
  - `ethos iam <persona>` command to declare persona in current session
  - `ethos session` commands: `create`, `join`, `leave`, `purge`, and default roster display
  - MCP tools: `session_iam`, `session_roster`, `session_join`, `session_leave`
  - Hooks: `SubagentStart`, `SubagentStop`, `SessionEnd` lifecycle hooks
  - PID-keyed current session files for session ID propagation to non-hook callers
  - Extended `SessionStart` hook to create session roster with root + primary participants
- Initial project scaffolding — Go module, CLI entry point, Makefile, CI workflows
- Identity YAML schema with channel bindings (voice, email, GitHub, agent)
- `ethos version` and `ethos doctor` admin commands
- `ethos create` — interactive and declarative (`--file`/`-f`) identity creation
- `ethos whoami`, `ethos list`, `ethos show` — identity management commands
- MCP server (`ethos serve`) with 4 tools: `whoami`, `list_identities`, `get_identity`, `create_identity`
- `install.sh` — POSIX installer (build from source, plugin registration, doctor)
- GitHub branch protection ruleset with zero bypass actors
- Dependabot, secret scanning, and push protection enabled
- `--json` global flag for machine-readable output on `whoami`, `list`, `show`, `doctor`, `version`
- Subcommand-level `--help`/`-h` with per-command usage text
- `--` separator support in global flag parsing
- 49 tests across 4 packages (84-96% coverage on internal/ packages)

### Fixed

- `show` now displays writing_style, personality, and skills fields
- `show` collapses multi-line YAML values to single-line display
- `show` handles empty VoiceID without trailing slash
- Duplicate identity error no longer references non-existent `edit` command
- Home directory resolution returns errors instead of empty string on `$HOME` failure
- `doctor` distinguishes permission errors from missing directory
- `voice_id` requires `voice_provider` across all creation paths (CLI, MCP, file)
- Malformed identity files produce stderr warnings instead of silent skips
- `Store.Save` uses `O_EXCL` for atomic create (no TOCTOU race)

### Changed

- Consolidated duplicate `Identity` struct into `internal/identity/` with `Store` type
- Extracted MCP handlers from `cmd/ethos/serve.go` to `internal/mcp/tools.go`
- `cmd/ethos/serve.go` reduced from 223 to 25 lines
- `Voice` is a pointer type for proper JSON/YAML omitempty semantics
- Handle regex tightened to disallow trailing hyphens
- `Validate()` expanded with handle format and voice validation
- MCP handlers receive `Store` via injection (no `os.Exit` in handler context)
- ShellCheck added to CI and `make lint`

[Unreleased]: https://github.com/punt-labs/ethos/compare/v4.22.1...HEAD
[5.3.2]: https://github.com/punt-labs/ethos/compare/v5.3.1...v5.3.2
[5.3.1]: https://github.com/punt-labs/ethos/compare/v5.2.4...v5.3.1
[5.3.0]: https://github.com/punt-labs/ethos/compare/v5.2.4...v5.3.0
[5.2.3]: https://github.com/punt-labs/ethos/compare/v5.2.2...v5.2.3
[4.22.1]: https://github.com/punt-labs/ethos/compare/v4.22.0...v4.22.1
[4.22.0]: https://github.com/punt-labs/ethos/compare/v4.21.0...v4.22.0
[4.21.0]: https://github.com/punt-labs/ethos/compare/v4.20.4...v4.21.0
[4.20.4]: https://github.com/punt-labs/ethos/compare/v4.20.3...v4.20.4
[4.20.3]: https://github.com/punt-labs/ethos/compare/v4.20.2...v4.20.3
[4.20.2]: https://github.com/punt-labs/ethos/compare/v4.20.1...v4.20.2
[4.20.1]: https://github.com/punt-labs/ethos/compare/v4.20.0...v4.20.1
[4.20.0]: https://github.com/punt-labs/ethos/compare/v4.19.1...v4.20.0
[4.19.1]: https://github.com/punt-labs/ethos/compare/v4.19.0...v4.19.1
[4.19.0]: https://github.com/punt-labs/ethos/compare/v4.18.0...v4.19.0
[4.18.0]: https://github.com/punt-labs/ethos/compare/v4.17.0...v4.18.0
[4.17.0]: https://github.com/punt-labs/ethos/compare/v4.16.1...v4.17.0
[4.16.1]: https://github.com/punt-labs/ethos/compare/v4.15.0...v4.16.1
[4.15.0]: https://github.com/punt-labs/ethos/compare/v4.14.0...v4.15.0
[4.14.0]: https://github.com/punt-labs/ethos/compare/v4.13.1...v4.14.0
[4.13.1]: https://github.com/punt-labs/ethos/compare/v4.13.0...v4.13.1
[4.13.0]: https://github.com/punt-labs/ethos/compare/v4.12.0...v4.13.0
[4.12.0]: https://github.com/punt-labs/ethos/compare/v4.11.0...v4.12.0
[4.11.0]: https://github.com/punt-labs/ethos/compare/v4.10.0...v4.11.0
[3.6.0]: https://github.com/punt-labs/ethos/compare/v3.5.0...v3.6.0
[3.5.0]: https://github.com/punt-labs/ethos/compare/v3.4.0...v3.5.0
[3.4.0]: https://github.com/punt-labs/ethos/compare/v3.3.0...v3.4.0
[3.3.0]: https://github.com/punt-labs/ethos/compare/v3.2.0...v3.3.0
[3.2.0]: https://github.com/punt-labs/ethos/compare/v3.1.0...v3.2.0
[3.1.0]: https://github.com/punt-labs/ethos/compare/v3.0.0...v3.1.0
[3.0.0]: https://github.com/punt-labs/ethos/compare/v2.8.0...v3.0.0
[2.8.0]: https://github.com/punt-labs/ethos/compare/v2.7.0...v2.8.0
[2.7.0]: https://github.com/punt-labs/ethos/compare/v2.6.1...v2.7.0
[2.6.1]: https://github.com/punt-labs/ethos/compare/v2.6.0...v2.6.1
[2.6.0]: https://github.com/punt-labs/ethos/compare/v2.5.0...v2.6.0
[2.5.0]: https://github.com/punt-labs/ethos/compare/v2.4.1...v2.5.0
[2.4.1]: https://github.com/punt-labs/ethos/compare/v2.4.0...v2.4.1
[2.4.0]: https://github.com/punt-labs/ethos/compare/v2.3.0...v2.4.0
[2.3.0]: https://github.com/punt-labs/ethos/compare/v2.2.1...v2.3.0
[2.2.1]: https://github.com/punt-labs/ethos/compare/v2.2.0...v2.2.1
[2.2.0]: https://github.com/punt-labs/ethos/compare/v2.1.0...v2.2.0
[2.1.0]: https://github.com/punt-labs/ethos/compare/v2.0.0...v2.1.0
[2.0.0]: https://github.com/punt-labs/ethos/compare/v1.2.0...v2.0.0
[1.2.0]: https://github.com/punt-labs/ethos/compare/v1.1.0...v1.2.0
[1.1.0]: https://github.com/punt-labs/ethos/compare/v1.0.0...v1.1.0
[1.0.0]: https://github.com/punt-labs/ethos/compare/v0.8.0...v1.0.0
[0.8.0]: https://github.com/punt-labs/ethos/compare/v0.7.0...v0.8.0
[0.7.0]: https://github.com/punt-labs/ethos/compare/v0.6.0...v0.7.0
[0.6.0]: https://github.com/punt-labs/ethos/compare/v0.5.0...v0.6.0
[0.5.0]: https://github.com/punt-labs/ethos/compare/v0.4.0...v0.5.0
[0.4.0]: https://github.com/punt-labs/ethos/compare/v0.3.4...v0.4.0
[0.3.4]: https://github.com/punt-labs/ethos/compare/v0.3.3...v0.3.4
[0.3.3]: https://github.com/punt-labs/ethos/compare/v0.3.2...v0.3.3
[0.3.2]: https://github.com/punt-labs/ethos/compare/v0.3.1...v0.3.2
[0.3.1]: https://github.com/punt-labs/ethos/compare/v0.3.0...v0.3.1
[0.3.0]: https://github.com/punt-labs/ethos/compare/v0.2.0...v0.3.0
[0.2.0]: https://github.com/punt-labs/ethos/compare/v0.1.0...v0.2.0
[0.1.0]: https://github.com/punt-labs/ethos/releases/tag/v0.1.0
