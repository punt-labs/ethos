# Project-defined agent checks: edit, commit and handoff stages

**Status**: SETTLED as DES-085. Linear PL-1275. Supersedes PR #642.

The implementation covers strict check sets, layered references, argv
execution, glob selection and advisory/block feedback at edit, commit and
SubagentStop handoff, with exec, make, go, uv and npm adapters. Mission-result
integration is the next slice. Shell execution,
cache/coalescing, concurrency tuning, audit metrics and doctor/init commands
below describe later work, not shipped behavior. Generated commands stay
unchanged when a check set changes: policy is loaded at hook execution time.

Read first: punt-kit `standards/hooks.md` §6–7 (observation vs mutation hooks,
fail-open vs fail-closed), DES-055 (exit 2 blocks), DES-073 (identity skills
in generated frontmatter), DES-079 and DES-084 (store root S, checkout C),
DES-083 (thin shims: the binary owns policy), `internal/hook/generate_agents.go`
(`buildAgentFile`), `internal/role/role.go`,
`internal/identity/identity.go`, `internal/schema/registry.go`,
`cmd/ethos/hook_precommit.go`, `internal/hook/subagent_stop.go`.

## 1. Problem

Every generated agent with Write or Edit gets a `PostToolUse` hook that runs
the full `make check` after each matching edit, in the repo that holds the
edited file. In ethos that run takes about 708 s on an 8-core VM (`make test`
634 s, lint 45 s). That is longer than the 600 s Claude Code watchdog, and it
blocks with exit 2. PL-1275 records five defects:

1. **Cost.** The full gate runs per edit.
2. **Trust.** An absolute path in another repo runs that repo's Makefile.
3. **Multi-file changes are blocked.** A change that is red until its third
   edit is blocked at its first. TDD's intentionally failing test is blocked
   too.
4. **`make` is hardcoded.** The hook assumes every repo has a useful
   `make check`.
5. **No configuration.** A repo or role can neither change the hook nor turn
   it off.

The hook also violates punt-kit hooks.md: `PostToolUse Edit|Write` is an
observation hook ("inject relevant standards", fail-open). This one is a
mutation hook that fails closed, although the edit has already happened.

Operator decisions (Jim, 2026-11-21) that this design takes as fixed:

- Keep frequent feedback on edits.
- The project configures edit, commit and handoff checks through the ethos
  agent identity schema.
- Commands and file scope are defined by the project. Nothing is hardcoded,
  `make` included.
- Each check is either advisory or blocking.
- A TDD project must be able to leave a test failing on purpose at edit time.
- The design provides build-system plugin points. The Punt OO Ratchet is the
  worked example of a commit-stage check.

## 2. Model

A **check** is one command with a file scope, a stage, a failure mode and a
time limit. A **check set** is a named, slug-addressed attribute holding
checks. It sits beside talents, personalities and writing styles:
`.punt-labs/ethos/checks/<slug>.yaml`, resolved through the same three layers
(repo, active bundle, global; DES-051).

The agent identity schema references a check set:

| Field | Entity | Meaning |
|---|---|---|
| `checks: <slug>` | role | Default check set for every identity that holds the role |
| `checks: <slug>` or `checks: none` | identity | Per-agent override; `none` opts out |
| `checks: <slug>` | `.punt-labs/ethos.yaml` | Project default for roles that name none |

Resolution, first match wins: identity, then role, then project default, then
§7's compatibility default. The handle of the resolved set and its content
digest are recorded in the generated agent's frontmatter comment. That lets
`ethos doctor` detect a stale agent file, as DES-083 does for hook sections.

Why a referenced attribute and not inline YAML on the role? One project runs
the same checks for many roles. The identity and role files stay small. The
existing layered store, `ethos validate` and the schema registry handle a new
attribute kind without new machinery.

### Stages

| Stage | Trigger | Files in scope | Can block? | Failure of ethos itself |
|---|---|---|---|---|
| `edit` | Claude `PostToolUse` on `Write\|Edit`; OpenCode `tool.execute.after` | The edited file | Advisory by default; blocking only with `on_fail: block` | Fail-open, with an advisory naming the error |
| `commit` | `ethos hook pre-commit` (existing DES-083 shim) | Staged paths in the committing index | Yes | Fail-closed (exit 2), the same as seal |
| `handoff` | `SubagentStop` for a generated agent; `ethos mission result` for a mission worker | Paths the agent wrote this session (audit log), or `all` | Yes, through the hooks.md decision-block pattern | Fail-closed, with the `stop_hook_active` re-entry guard |

**Edit stage.** Fits hooks.md as written: an observation hook that injects
the check output as context. A blocking edit check is allowed, because some
projects want gofmt to stop the next tool call. Hooks.md would then need an
amendment: "an edit-stage check the project marks blocking may block, and
must finish within its budget". The amendment goes to punt-kit in its own PR.
Ethos ships with advisory as the default, so a project that sets nothing
complies with hooks.md as it stands today.

**Commit and handoff stages.** These are mutation gates, so failing closed is
correct. The full project gate (`make check` in ethos) belongs in one of
them, not in `edit`.

## 3. Schema

```yaml
# .punt-labs/ethos/checks/go-default.yaml
name: go-default
description: Go formatting and vet on edit; full gate at handoff.
checks:
  - name: gofmt
    stage: edit
    files: ["**/*.go"]
    run: ["gofmt", "-l", "{file}"]
    fail_on_output: true        # gofmt -l exits 0 and lists unformatted files
    on_fail: block              # cheap, deterministic, never red on purpose
    timeout: 5s
  - name: vet
    stage: edit
    files: ["**/*.go"]
    run: ["go", "vet", "{package_dir}"]
    on_fail: advisory
    timeout: 20s
  - name: unit-tests
    stage: edit
    files: ["**/*.go"]
    run: ["go", "test", "-count=1", "{package_dir}"]
    on_fail: advisory           # TDD: a red test reports, never blocks
    timeout: 30s
  - name: shellcheck
    stage: edit
    files: ["**/*.sh"]
    run: ["shellcheck", "{file}"]
    on_fail: advisory
  - name: gate
    stage: handoff
    files: all
    adapter: make
    target: check
    on_fail: block
    timeout: 20m
```

```yaml
# .punt-labs/ethos/checks/python-oo.yaml — the Punt OO Ratchet at commit
name: python-oo
checks:
  - name: ruff
    stage: edit
    files: ["**/*.py"]
    run: ["uv", "run", "ruff", "check", "{file}"]
    on_fail: advisory
  - name: oo-ratchet
    stage: commit
    files: ["**/*.py"]
    run: ["uv", "run", "oo-ratchet", "oo", "{files}"]
    on_fail: block
    timeout: 120s
  - name: oo-coupling
    stage: commit
    files: ["**/*.py"]
    run: ["uv", "run", "oo-ratchet", "coupling", "{files}"]
    on_fail: block
```

The ratchet's baseline rewrite (`make update-oo`) is not run by the check.
Hooks never change the index; the agent runs it and stages the result, as
python.md requires.

Role and identity references:

```yaml
# roles/go-specialist.yaml
name: go-specialist
checks: go-default

# identities/bwk.yaml — opt this agent out
checks: none
```

### Fields

| Field | Type | Default | Rule |
|---|---|---|---|
| `name` | slug | required | Unique within the set |
| `stage` | enum `edit\|commit\|handoff` | required | |
| `files` | list of glob, or `all` | required | Doublestar globs relative to checkout C. `all` is invalid at `edit` |
| `exclude` | list of glob | `[".tmp/**", ".punt-labs/local/**"]` | Always added to, never replaced |
| `run` | argv list | required for explicit or implicit `exec` | Executed without a shell; forbidden for other adapters |
| `adapter` | string | none | §4 |
| `on_fail` | `advisory\|block` | `advisory` at edit, `block` elsewhere | |
| `on_unavailable` | `block\|advise\|skip` | follows `on_fail` | Handoff only. Applies when the gate cannot run, so it has no verdict. A rejected snapshot sidecar follows `on_fail` |
| `fail_on_output` | bool | false | Non-empty stdout counts as a failure |
| `timeout` | duration | 10s edit, 120s commit, 10m handoff | Capped by the stage budget (§6) |
| `cwd` | `root\|package_dir\|file_dir` | `root` | |

Placeholders: `{file}` (one path, so the check runs once per edited file),
`{files}` (all matched paths, one argv element each), `{package_dir}` (the
directory holding `{file}`, de-duplicated) and `{root}` (C). Each placeholder
is substituted as whole argv elements, never spliced into a string. A
filename with spaces or `$(...)` stays literal. That is the defect class
Qodo found in #642.

## 4. Build-system plugin points

`adapter` names a Go type behind one interface:

```go
type Adapter interface {
    Argv(Check) ([]string, error)
    Probe(Check, string) error // invocation cwd; filesystem-only
}
```

Built-in adapters:

| Adapter | Fields | Command | Probe |
|---|---|---|---|
| `exec` (implicit when `run` is set) | `run` | `run` with placeholders filled | `exec.LookPath(run[0])` |
| `make` | `target`, optional `vars` | `make <target> NAME=value…` (sorted) | `Makefile`, `makefile` or `GNUmakefile` present |
| `go` | `go: vet\|test\|build` | `go <verb> {package_dir}` at root cwd; `.` at directory cwd; `./...` for `all` | `go.mod` present |
| `uv` | `uv: <tool args>` | `uv run <args>` | `pyproject.toml` present |
| `npm` | `script` | `npm run <script> -- {file}` at edit, `-- {files}` at later stages; no `--` for `all` | `package.json` with the named string script |

These adapters are shipped. An omitted or empty adapter means `exec`, which
requires `run`. Every other adapter forbids `run` and requires its own field;
fields belonging to a different adapter are errors. `Check.Argv()` computes
effective argv without writing it into `Run`, preserving YAML/JSON and vendor
round trips. Whole-element placeholder validation applies to effective argv.
An npm script name is literal: braces and a leading `-` are rejected.

Unlike the original table, make never receives `FILE=<path>`: edited paths
containing `$` would be expanded by make, the #642 defect class. Targets match
`[A-Za-z0-9_][A-Za-z0-9_.:/-]*`; variable names match
`[A-Za-z_][A-Za-z0-9_]*`, and values are literal strings without dollars or
placeholders. Probing only checks marker files in the actual invocation cwd;
it never invokes `make -n`, `make -p`, or a recipe, and does not promise that a
target exists. A missing marker, invalid package JSON or absent npm script is
a named check failure under `on_fail`, not a silent skip. Executable lookup and
command failures use the same feedback path.

Adding an adapter is a Go change plus a registry entry. A project that needs
something else uses `exec`. The design rejects loading third-party adapters
at runtime (§9).

## 5. Generated behavior

The generated hook stops carrying policy in shell, applying DES-083's rule:

```yaml
hooks:
  PostToolUse:
    - matcher: "Write|Edit"
      hooks:
        - type: command
          command: "if [ -f \"$HOME/.punt-hooks-kill\" ]; then exit 0; fi; /bin/bash -c 'IFS= read -r -d \"\" -t 10 p; printf %s \"$p\" | ethos hook post-edit --agent \"$1\"; true' _ 'bwk' || true"
          timeout: 70          # edit-stage budget + 10 s
```

The bounded Bash read avoids DES-029's inherited-stdin hazard without
requiring a plugin-root environment variable in project agent hooks. The kill
switch exits before reading input; the handle is shell-quoted. After EOF or a
10-second deadline, `printf` forwards the payload over a fresh pipe. Bash 3.2
may discard partial input on timeout; this advisory hook remains fail-open.
Empty or malformed input remains fail-open and the hook timeout is unchanged.

An agent whose resolved set has no edit checks gets no `hooks:` block.
`ethos hook post-edit`:

1. Reads `tool_input.file_path` with the existing bounded reader.
2. Applies the root scope (§8). A path out of scope ends the hook with exit 0
   and no output.
3. Loads the agent's resolved check set from the single validated snapshot.
   It never reads a policy file from the edited file's own repo.
4. Selects the edit checks whose `files` match and `exclude` does not. Runs
   them in parallel, with a concurrency limit of `GOMAXPROCS/2`.
5. Skips a check whose last pass covered the same file content hash
   (`.punt-labs/local/ethos/checks/cache/`). Kills a running check for the
   same agent and file when a newer edit arrives (coalescing).
6. Output:
   - All pass: exit 0, nothing printed.
   - Advisory failure: exit 0, with
     `{"hookSpecificOutput":{"hookEventName":"PostToolUse","additionalContext":"<check>: <last 40 lines>"}}`.
   - Blocking failure: `{"decision":"block","reason":"<check>: <last 40 lines>"}`.
   - Ethos error (bad config, panic, timeout of ethos itself): an advisory
     naming the error, exit 0. This is fail-open.
   - A check timing out is reported as that check's failure, using its
     `on_fail` mode.

The commit stage is added to `ethos hook pre-commit`, after the seal and
provenance steps. It needs no new shim. It runs for every commit, human or
agent, with the project default set, or the committing session's resolved
set when one is found. Exit 2 blocks the commit and prints the failing
check's tail.

Unconfigured handoffs remain non-blocking when audit or file discovery fails.
Policies selected only in another linked worktree of the same store still count;
file-discovery failures block when such a handoff policy applies.

Commit checks read files on disk. Before any check runs, every staged path matched
by a commit check must have no unstaged changes against the actual committing
index, including `GIT_INDEX_FILE`. Otherwise the stage blocks with exit 2,
regardless of `on_fail`, listing every offending file and asking the user to stage
or stash its changes (`git add` / `git stash --keep-index`). Unmatched paths are
unaffected; `files: all` counts every staged path as matched. With no commit checks,
this preflight performs no Git query. Index-snapshot execution is a later slice.

The handoff stage runs in `ethos hook subagent-stop`; `ethos mission result`
integration is deferred to the next slice. The binary and plugin wrapper honor
`~/.punt-hooks-kill` before reading input or storage, skipping the whole hook,
including roster leave. Otherwise roster leave happens before checks, including
when they block.
The payload's agent type/handle
selects policy. Existing audit union readers select that agent's Write/Edit
paths from the session; if no usable paths are available, selection falls back
to staged, unstaged and untracked files only in linked worktrees, never in the
store's main checkout. Fallback also requires that no other agent ID, including
the main thread's empty ID, has a Write/Edit path under that root in the session
audit. Roots come from this agent's accepted paths, or the session checkout when
there are none; Bash commands are not parsed to discover additional roots.
Otherwise the root keeps an empty file list: glob checks skip it, but
`files: all` checks still run. Same-store linked worktrees
run independently with their own matching paths, cwd and `{root}`, while policy
is resolved separately for each attributed checkout. For vanished attributed paths, handoff
uses Git rename detection against HEAD with a copied temporary index below the
canonical store's untracked `.punt-labs/local/ethos/tmp/` (not ambient `TMPDIR`) and
intent-to-add entries for untracked files. Only exact-content (`R100`) renames
count as attribution. Similarity alone, including edits since HEAD, is insufficient
and produces advisory feedback instead. A discovered target must still exist
under the same accepted root and must not be another agent's known path. This
covers unstaged `mv` and staged `git mv` without changing the real index or
widening dirty-tree fallback. Lookup failures are advisory and non-blocking;
outright deletions remain omitted. Known deletions, rejected targets and lookup
failures do not activate dirty-tree fallback. Historical paths absent from Git
retain the existing exclusive-linked-worktree fallback. The temporary candidate directory is removed
on success and failure. Untracked discovery accepts at most 512 paths and 64 KiB
of path output. Enumeration, intent-to-add and diff each have a one-second Git
budget; exhaustion skips inference with advice. Checkout attribution is retained through the
nearest existing physical ancestor, including missing parent directories. A path
whose root is indeterminate disables dirty-tree fallback without blocking the
stop; attributed files and `files: all` checks still run. With selected handoff
checks, an unreadable audit fails closed rather than silently narrowing the scope.

A provably read-only stop skips every handoff check, `files: all` and sandboxed
checks included. SubagentStart records on the agent's roster entry, when any
worktree's policy has handoff checks: the resolved handoff checks, each branch's
and the stash's commit, and for every worktree its HEAD and one digest per
changed, untracked or assume-unchanged/skip-worktree non-ignored path, covering
its status (rename sources included) and content, or the state of a nested
repository or submodule. A worktree whose directory is missing is skipped. One
that cannot be read is named in the record. Every roster join replaces the
record, so a later `ethos iam` by the agent clears it. Ethos's own
`.punt-labs/local/`, `.punt-labs/ethos/sessions/`, `.punt-labs/ethos/missions/`
and `.punt-labs/ethos/missions.jsonl` are excluded, since ethos writes them
while a read-only agent reports.

The stop lists the changed paths of each worktree: those whose digest differs,
those `git diff` reports between an old and a new HEAD, and those of commits
that no recorded branch or HEAD held. It then lists commits that only a branch
or the stash holds, under the session checkout, and names those branches. A
path that another subagent wrote with Write or Edit since the agent joined is
dropped only if that subagent has the same handoff policy, and it is still
running or its last delivered stop recorded the same
digest. A path the agent wrote too, a path from commits no worktree holds and a
call with no readable time are kept, and a call in the agent's start second
counts as earlier. A killed subagent never stops, so its changes are left to it
while the roster lists it. A path with no known author is kept, so it may be
reported to more than one agent. A deleted path selects a
check but is not passed to it; a check that applies only through deletions runs
on the whole project.

The stop skips only when no path remains, the session audit has no Write, Edit,
MultiEdit or NotebookEdit entry that is the agent's own or unattributed and not
older than its join, and the policy is unchanged. Each worktree with paths is
gated on its own, so the manual command names it. An unchanged session checkout
is then left out, however dirty. The main session's entries are unattributed.

A stop removes the roster entry, and a resumed agent stops again without a new
start. Each stop therefore leaves its own record under
`.punt-labs/local/ethos/handoff-said/` for the next one. A blocked stop, or one
whose response was not written, leaves the earlier record, so the changes it
reported are still compared.

Recording is limited to five seconds at the start and again at the stop. When
there is no usable start record, a worktree cannot be read or a comparison step
fails, the stop says so with a redacted reason, at every such stop and whatever
the `files` patterns. It then gates the session checkout, audited edits and any
worktree it could compare, and records what it sees for the next stop.

The record does not see ignored files, changes outside the repository, commits
that no worktree, branch or stash still holds, or a change to a sandboxed
check's system and runtime inputs. A worktree that appears or vanishes clean at
a commit already on a branch is no change.

A deferral (the gate could not run) is said once per session and agent for the
same content of the worktree it names: a stop with no change since says
nothing, and a further edit or commit there is reported again. A return to
content already reported is not. A block is remembered apart from a message,
so a deferral first given as a message is given again once it blocks. A worktree that cannot be fingerprinted in
time is reported at every stop. It is remembered only after the response is
written, and a blocking deferral shown as a notice under `stop_hook_active` is
not remembered. A failure from a
check that ran is reported every time. The record of what was said is kept
under `.punt-labs/local/ethos/handoff-said/`. Writing there deletes records
older than seven days; one that cannot be deleted never stops the hook.

A blocking failure or broken policy returns
`{"decision":"block","reason":...}` with exit zero. On `stop_hook_active`
the hook allows the stop and sends the failure to stderr instead. Advisory
failures always use stderr. The plugin declares a SubagentStop timeout of
1800 seconds, matching the 30-minute handoff stage cap instead of relying on
the harness's default 600-second timeout. The binary enforces its budgets.

Commit/handoff checks run sequentially under a shared stage deadline. At
`cwd: root`, `{files}` expands to all matching paths and `{package_dir}` to
their deduplicated root-relative directories. A directory cwd runs once per
matching directory, with that directory's matching files. `files: all` runs
even with no paths, from the root in that case. There are no marker defaults
at these stages. The kill switch skips input, storage resolution/repair, roster
leave, commit sealing, provenance verification, and checks. SubagentStop succeeds
silently. Pre-commit makes a read-only query of the actual committing index and
refuses with exit 2 if it contains `.punt-labs/local/` paths or cannot be read.
It names each private path with `git rm --cached -f -r --` guidance, which removes
only the index entry and keeps the file on disk, including edits made after
staging. It works before the first commit as well as with an existing HEAD.
A safe index succeeds silently. No index,
ignore file, or other storage is changed under the kill switch. Commit file
discovery and commands preserve the actual
committing index while scrubbing other Git selectors and tracing variables.

OpenCode generation (`.opencode/agents`) uses the same subcommand from its
`tool.execute.after` plugin hook, so the two harnesses share one policy.

## 6. Runtime budgets

| Stage | Default per check | Stage cap (validation error above) | Hook `timeout` field |
|---|---|---|---|
| edit | 10 s | 60 s total wall time | cap + 10 s |
| commit | 120 s | 15 min | not applicable (git) |
| handoff | 10 min | 30 min | 1800 s (30 min) |

The edit cap is far below the 600 s watchdog. Ethos records each check's
duration in the local audit trace. `ethos doctor` WARNs when the p95 of an
edit check over the last 50 runs exceeds half its timeout.

## 7. Defaults, migration and compatibility

- **No configuration at all.** Jim chose advisory defaults immediately, with
  no blocking compatibility release. The defaults shipped in #643 remain:
  `go.mod` selects gofmt and package vet for Go edits; `pyproject.toml` selects
  ruff (or uv run ruff) for Python; shell edits select shellcheck. Missing
  tools are skipped silently. There is no implicit `make check`.
- **Configured policies.** Identity, then the generator-bound role, then repo
  config selects a check-set slug. `none` at any level stops inheritance.
  An unresolved handle uses the repo setting, then the advisory defaults.
  Repository policy comes from the edited checkout at edit, the committing
  checkout at commit, and each attributed root at handoff. Its `checks:` reference
  and repository registry stay together; absent a local reference, both fall back
  to the canonical store root S. Explicit `none` disables repository inheritance.
  Identity/role references and their registries remain canonical. Missing or
  invalid selected sets are errors, not a reason to use another checkout's set.
  Vendor preview/apply and content validation use the same repository selection;
  vendor refuses conflicting project and identity/role definitions of one slug.
  Preview and apply also refuse to replace a different project check file at the
  default canonical destination, naming both paths. An explicit `--to` destination
  authorizes the selected snapshot without changing checkout policy resolution.
  Every configured check chooses `advisory` or `block`; edit defaults to
  advisory. A block is exit-zero PostToolUse decision feedback, never exit 2.
- **`ethos checks init`.** Writes a starter set from marker files:
  - `go.mod`: gofmt (block) and vet (advisory) at edit; `make check` at
    handoff when a Makefile defines `check`.
  - `pyproject.toml`: ruff at edit; the OO ratchet at commit when
    `punt-oo-ratchet` is a dev dependency.
  - Neither: shellcheck and a YAML parse.
  It prints the file and never overwrites one.
- **Old binary, new agent file.** `ethos hook post-edit` is a new
  subcommand. A pre-DES-085 binary rejects it, or at v4.8.0 and earlier
  prints help and exits 0. Edit is fail-open, so both outcomes just mean no
  feedback. Doctor's existing "Hook binary" row FAILs the version mismatch.
  Under DES-083's rule, a later change adds a new subcommand name, never a
  new flag.
- **New binary, old agent file.** The inline shell keeps working until
  SessionStart regenerates the file; regeneration is already automatic.
- **PR #642.** Superseded, not merged. Its Makefile target and generated shell
  are not used. A future make adapter remains separate work.

## 8. Security and root scope

- **Policy source.** Check sets are read only from the snapshot of the
  session's checkout C (repo layer), the active bundle and the global layer.
  Those files are git-tracked and human-reviewed, the same trust boundary
  roles have today. Nothing is read from the repo that holds the edited file.
- **Allowed roots.** An edited path is in scope only when its resolved real
  path is under C, or under a linked worktree whose git common directory is S
  (the established resolver; DES-079). Everything else is out of scope and
  silent, including other checkouts, `$HOME` and symlinks that escape C.
  This closes PL-1275 defect 2.
- **Execution.**
  - Commands are argv with no shell, unless `shell: true`; validation warns
    on that.
  - `cwd` is always inside C.
  - The environment is the hook's, minus `GIT_DIR` and `GIT_INDEX_FILE`
    (except at commit) and the `GIT_TRACE*` variables, the same scrubbing as
    `gitenv`.
- **Output.** A check's tail is redacted (DES-080) before it is injected into
  model context or written to the trace.

## 9. Validation

`cmd/validate-content` and `ethos validate` gain the `checks` kind, with
overlays in `internal/schema/registry.go`. Errors:

- an unknown stage, adapter or placeholder;
- `files: all` at `edit`;
- an explicit or implicit `exec` adapter without `run`, or any other adapter
  paired with `run`;
- an empty argv;
- a timeout above the stage cap;
- `{file}` at `commit` or `handoff` (use `{files}`);
- a duplicate check name;
- a role or identity naming a missing set.

Warnings:

- `shell: true`;
- an edit check with `on_fail: block` whose command matches a test runner
  (`go test`, `pytest`, `npm test`), because it defeats TDD;
- an adapter probe that fails, such as a missing make target or tool not on
  PATH.

Invalid configuration fails visibly once per request, as DES-079 requires.
At `edit` that means an advisory, never a block.

## 10. Tests

Every fix follows a failing test (AGENTS.md).

| Area | Test |
|---|---|
| Schema | Each validation rule above; registry overlay round-trip |
| Resolution | identity > role > project > legacy, `none` opt-out, three layers, digest changes regenerate |
| Matching | doublestar globs, `exclude` always applied, `{file}`/`{files}`/`{package_dir}` substitution with spaces, `$(x)`, `*`, leading `-` |
| Root scope | Path in C, in a linked worktree (same S), in a foreign repo with its own hostile `checks` and Makefile (must not run: marker file absent), symlink escape, relative path |
| Edit output | Pass is silent; advisory goes to `additionalContext` JSON with exit 0; block goes to `decision: block`; ethos error is fail-open |
| TDD | Advisory test check red: the hook exits 0 and the next edit proceeds; the same check at commit blocks |
| Budgets | A check that sleeps past its timeout is killed and reported; the stage cap is enforced; a newer edit coalesces and kills the older run |
| Make adapter | A target probe with `+` and `$(MAKE)` recipes runs nothing (from #642's finding) |
| Commit | Real `git commit` through the installed shim: staged-set scoping, OO ratchet stub blocks, human commit uses the project default |
| Handoff | SubagentStop blocks once, `stop_hook_active` allows; mission result records the failure |
| Compatibility | Old binary with a new agent file (fail-open); legacy synthesized set equals today's matcher; `checks init` per marker |
| Generator | Golden agent files for: no checks, edit checks, handoff only |
| Demo | Real Claude session in ethos: edit a .go file (about 1 s feedback), introduce a red test (advisory), commit blocked by the gate, hostile foreign-repo edit (nothing runs) |

`docs/spec-hook-gates.tex` gains the stage-verdict function, for Z model
checking. The model covers three properties: edit never blocks unless the
check is marked `block`; commit and handoff never pass on an ethos error; an
out-of-scope path never reaches a command.

## 11. Rejected alternatives

| Alternative | Why rejected |
|---|---|
| Keep `make check-edit` probing in generated shell (#642) | Still hardcodes make. Policy stays in shell that a release cannot update (DES-083). A probe can run recipes. Leaves the trust boundary open. |
| Checks inline on each role | Duplicates per role; one project-wide change touches every role file |
| Policy in `.punt-labs/ethos.yaml` only | Cannot vary per role or agent. Jim asked for the identity schema. |
| Runtime-loaded adapter plugins (Go plugin, WASM, external binaries by name) | A new code-execution trust surface. `exec` already covers the need. |
| Block at edit by default | Contradicts hooks.md. Breaks multi-file changes and TDD (PL-1275 defect 3). |

## 12. Implementation order

1. Root scope plus `ethos hook post-edit` running the synthesized legacy set,
   with the generator emitting the one-line hook. Fixes PL-1275 defect 2.
   Behavior is otherwise unchanged.
2. Check-set attribute, schema, validation and resolution; `exec` adapter;
   edit output protocol.
3. Commit stage in `hook pre-commit`; handoff stage in subagent-stop and
   mission result.
4. `make`, `go`, `uv` and `npm` adapters; `ethos checks init`; doctor rows;
   ethos's own `go-default` set, measured before and after.
5. punt-kit hooks.md amendment PR; legacy default removed one minor release
   later.
