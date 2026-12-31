# Ethos

Identity binding for humans and AI agents. Ethos unifies a name, voice (Vox), email (Beadle), GitHub handle (Biff), writing style, personality, and talents into a single identity that other tools read. Written in Go.

Ethos publishes identity state via CLI, MCP, and the filesystem. Vox, Beadle, and Biff work without ethos; when ethos is installed, they gain richer identity context.

## Standards Checklist

When this CLAUDE.md conflicts with punt-kit standards, this file wins.

Before specifying work, check the relevant standard:

- **New MCP tool** → DES-020: every tool needs a formatter in `format_output.go` before shipping
- **New CLI command** → [cli standard](https://github.com/punt-labs/punt-kit/blob/main/standards/cli.md)
- **New hook** → [hooks standard](https://github.com/punt-labs/punt-kit/blob/main/standards/hooks.md)
- **New Claude plugin slash command** → existing plugin command files for pattern; both `name.md` and `name-dev.md` required. Native `.opencode/` commands use their native Markdown or JSON forms, without `-dev` duplicates.
- **Any Go code** → [go standard](https://github.com/punt-labs/punt-kit/blob/main/standards/go.md)
- **Release work** → [release-process standard](https://github.com/punt-labs/punt-kit/blob/main/standards/release-process.md)
- **`internal/mission` lifecycle logic** (status or recommendation values, guards on `Create`/`Update`/`AppendResult`/`AppendReflection`/`AdvanceRound`/`Close`/`Abandon`/`DisclaimDelegation`, or a new status-machine operation) → amend `docs/spec-mission-lifecycle.tex` in the same PR, or state in the PR description why the change does not affect it

## Build & Run

```bash
make build                              # Build ethos binary
make install                            # Build and install to ~/.local/bin
make check                              # All quality gates (vet, staticcheck, shellcheck, markdownlint, validate-content, tests, Z-spec fuzz type-check)
./ethos version                         # Print version
./ethos doctor                          # Check installation health
./ethos setup                           # Interactive repo setup wizard
./ethos whoami                          # Show caller's identity (iam/git/OS)
./ethos serve                           # Start MCP server (stdio transport)
./ethos session iam <persona>           # Declare persona in current session
./ethos session                         # Show current session participants
./ethos adr list                        # List architecture decision records
./ethos import --from soulspec <file>   # Import identity from SoulSpec
./ethos export --to soulspec <handle>   # Export identity to SoulSpec or claude-md
./ethos mission lint <contract.yaml>    # Advisory pre-delegation linter
./ethos mission claim <id>              # Bind session to mission for Tier B dispatch
./ethos mission release                 # Clear active-mission binding
./ethos find missions                   # Query closed missions (--since, --worker, --status, --format)
./ethos audit show --delegation <id>    # Tool-call trace for a delegation
./ethos mission dispatch --worker bwk --evaluator djb --write-set "..." --criteria "..."
./ethos pipeline list           # List available pipeline templates
./ethos pipeline pick           # Show which pipeline fits which situation
./ethos pipeline show <name>    # Show pipeline stages and defaults
./ethos pipeline start <name> --var key=value  # Start a run: the first stage's mission and a plan
./ethos pipeline next <run>     # Create the mission of the stage that is ready
./ethos pipeline start <name> --parent <run>   # ... as part of another run
./ethos pipeline status <run>   # A run's state and what each stage left
./ethos pipeline list --runs    # Every run with a record (docs/run-record.md)
```

Use `.tmp/` for scratch files — `TMPDIR` is set via `.envrc` so subprocesses use it automatically.

For native OpenCode, see [setup](opencode-setup.md) and the
[focused workflow](opencode-workflow.md), which runs the same missions and
pipelines through native OpenCode specialists.

## Use Ethos to Build Ethos

This project uses its own pipeline and mission system for ALL work —
design, implementation, review, documentation. Not just code.

Drive it through the Ethos MCP tools first: `pipeline` (list, show,
start, next, status) makes a unit's missions, and `mission` (dispatch, show, list,
result, reflect, advance, close) runs them. The command lines below are the
fallback and write the same records. Start makes the first stage's mission.
When a stage has passed (or was replaced by a mission that did) and its work
is merged into the unit's branch, `next` makes the following one and binds the
worker's spawn to it.
The seeded templates are straight chains; independent units run at once,
each in its own worktree. Before editing shared files, list the open missions
and the files their write sets claim.

Pick the template whose `when` line fits the work; `ethos pipeline
list` shows them.

**Product design work** uses `conceive`, for a new product or feature idea that
nobody has decided to pursue:

```bash
ethos pipeline start conceive \
  --var feature=<name> --var target=<prfaq-file> \
  --leader claude \
  --stage-evaluator prfaq=dna \
  --budget-minutes 60 --context "<files to read, rules>"
```

Each stage names roles, and the engineering team fills them. The first member
listed with a role wins. `--stage-worker` and `--stage-evaluator` give one
stage someone else. `--worker` and `--evaluator` replace the role's member in
every stage with no handle of its own, except where a stage flag names one.
Without `team:`, the team with the active bundle's name fills the roles. A
worker and evaluator who share a role are refused.

**Technical design** uses `design`, when how it should work inside is
undecided: architecture, a protocol or a state machine. Its document is
critiqued and ruled on by a person before it is merged.

```bash
ethos pipeline start design \
  --var feature=<name> --var target=<document-file> \
  --leader claude \
  --stage-worker design=dna --stage-evaluator design=mdm \
  --budget-minutes 60 --context "<files to read, rules>"
```

**Engineering work** uses `build` when what to change is known, and `diagnose`
for a bug whose cause is unknown. Both need `--ticket PL-<n>`. Two specialists per domain — within each row, the worker and evaluator must be distinct handles. Across rows, `bwk` and `rsc` trade worker/evaluator on Go internals vs. module/dependency work — bringing complementary perspectives without ever putting a handle in conflict with itself on a single task.

| Task type | Worker | Evaluator |
|-----------|--------|-----------|
| Go internals (resolve, store, hooks) | `bwk` (Kernighan) | `rsc` (Cox) — toolchain, supply-chain |
| Go module / dependency / vuln tooling | `rsc` | `bwk` |
| CLI / command surface | `mdm` (McIlroy) | `rop` (Pike) — Plan 9 minimalism |
| MCP tool definition / format_output | `mdm` | `rop` |
| Cryptographic primitives (key handling, signing) | `bwk` | `djb` (Bernstein) |
| Threat modeling — multi-tenant identity, session trust | `claude` (leader) | `bcs` (Schneier) |
| Infra / CI / release / homebrew tap | `adb` (Lovelace) | `kth` (Hightower) |
| Mission / pipeline schema design | `claude` (leader) | `mcg` (Cagan) — frameworks for empowered teams |
| Onboarding / `ethos seed` / first-run UX | `claude` (leader) | `dna` (Norman) — affordances, mental models |
| Bundle layout / resolution | `bwk` | `rsc` (compatibility / migration cost) |
| Persona-animation (SessionStart, PreCompact) | `bwk` | `mdm` |
| Z spec for the contract or session schemas | `jms` (Spivey) | `jra` (Abrial) |

The team gives `implement` and `fix` to `bwk`, evaluated by `rsc`. The "Go
internals" and "Bundle layout" rows need no stage flags. The "Cryptographic
primitives" and "Persona-animation" rows need `--stage-evaluator` for both
stages. The rows that name `claude` need no stage flags either: ethos refuses
the leader as the worker of `implement` and `fix`, so the team's members do
those stages. Every other row needs `--stage-worker` and `--stage-evaluator`
for both.

**Never solo-design in plan mode.** Start a pipeline, delegate to specialists, review their output. The system exists for this purpose. The full org roster is available via `ethos identity list`.

**Dogfood before shipping.** Build the binary, run the commands, walk
the user journey. `make check` passing is necessary but not sufficient.
A feature that fails when used is not shipped — it's fiction.

**`write_set` is not a sandbox.** It is enforced mechanically only for
verifier spawns, and only for `Write`/`Edit` — see DES-069 and
`docs/workflow.md` §"What `write_set` does and does not enforce"
before scoping an MCP grant or trusting a write-set to fence a worker.

**Local review runs three ethos-seeded agents.** `ethos seed` deploys
`code-reviewer` (style/bugs/CLAUDE.md compliance), `silent-failure-hunter`
(error handling), and `invariant-completeness-reviewer` to
`.claude/agents/` (DES-070). Run all three on every diff before opening a
PR:

1. `code-reviewer` — style, bugs, CLAUDE.md-rule compliance.
2. `silent-failure-hunter` — swallowed errors, unjustified fallbacks,
   inadequate logging.
3. `invariant-completeness-reviewer` — verifies claims a PR makes about
   itself (exclusivity, exhaustiveness, "cannot drift," a test that
   claims to guard a general case) against what the code actually does,
   a review dimension neither of the other two covers by design. Added
   after DES-069's PR #431 review cycle surfaced three real defects of
   exactly this shape that both third-party local agents missed because
   the defects were outside their stated scope, not because of a
   capability gap.

We now use our own seeded agents rather than the third-party
`pr-review-toolkit` plugin for this repo's local review pass — a
dogfooding change, not a claim that ours are better. Both are being run
for one PR cycle (DES-070's transition plan) before the plugin dependency
is dropped from this repo.

PR review follows punt-kit/standards/pr-review.md: local review (qodo review + code-reviewer + silent-failure-hunter + invariant-completeness-reviewer) before the PR, then Qodo and Bugbot once at open, at most two rounds, Copilot only on request.

## Quality Gates

Run `make hooks` once per checkout to opt into the [local test gates](../TESTING.md).
It chains the gates into the existing Git hooks without changing
`core.hooksPath` or replacing the Ethos audit hooks.

The Makefile is the source of truth (`make help`).
See [TESTING.md](../TESTING.md) for local hooks, tier selectors, budgets,
quarantine, and the testing conformance record.

```bash
make check                             # All gates, including the package coverage ratchet
```

Runs lint, Markdown checks, matched race-enabled package tests and their
statement coverage comparison, content validation, quarantine checks, and
`fuzz` type-checking of Z specifications under `docs/` (loud skip locally
when `fuzz` is absent, hard failure in CI). It also runs the offline native
OpenCode configuration checks, Claude plugin-cache checks, and real
CLI/MCP/Git-hook storage acceptance. The storage gate requires every case
to execute and records binary/source fingerprints; it is final-placement
evidence, not proof of transient placement or crash durability. Live
workstation checks are separate: `make doctor-opencode` and
`make smoke-opencode`; product `make doctor` is unchanged.

`make check-installed` installs a native instrumented binary with
`install.sh --no-plugin` outside the checkout and runs the storage suite against
that installed executable. PR and main CI run it on Linux and macOS. Reports
under `.tmp/opencode/installed-coverage/` measure statement coverage from the installed
binary's storage-suite subprocesses, not installer startup or the package
tests. CI uploads them separately from `coverage-out`, which still feeds the
package coverage gate.

CI checks the eight-second audit redaction budget in a dedicated uninstrumented
step. To run the same check locally on an unloaded worker, run
`ETHOS_TEST_PERF_BUDGET=1 go test -count=1 ./internal/hook -run '^TestRedactLiveLongSessionBudget$'`.
Default, race, and coverage test runs still verify that the entire session is
redacted, but do not enforce a wall-clock deadline.

### Nightly behavioral tests

Nightly runs daily at 06:07 UTC. Only `punt-labs/ethos` on `main` runs
the live tests or sends Biff alerts. The tests require Claude Code on
`PATH`, the `ANTHROPIC_API_KEY` secret, and a judge model. Nightly defaults
to `claude-sonnet-4-6`; set the repository variable
`ETHOS_BEHAVIORAL_JUDGE_MODEL` to override it. For local
`make test-behavioral`, export the key and model in your shell.
The offline fixture and judge regressions run with `make test` and do not
require Claude Code, a key, or a configured model.

After merging a Nightly change, dispatch a normal run and wait for the
behavioral job to pass before dispatching the deliberately failing drill:

```bash
gh workflow run behavioral.yml --repo punt-labs/ethos --ref main
gh workflow run behavioral.yml --repo punt-labs/ethos --ref main -f force-failure=true
gh run list --workflow behavioral.yml --repo punt-labs/ethos --branch main
```

The drill should fail before calling Claude, run the notification job,
and leave a Biff wall message marked `DRILL:` on the Ethos repository's wall
only, linking to the failed run attempt.
If a non-drill wall is active, the notify job fails without posting; wait
for that wall to expire before trying the drill again. The notify job
requires `BIFF_RELAY_TOKEN` and uses the configured Biff relay. A dispatch
against a feature branch can confirm that both jobs skip, but cannot
prove live test execution or Biff delivery.

Cancelling an upstream main run is separate from forcing a failure. The
`Nightly Cancellation` workflow sends and verifies the cancellation alert
after Nightly ends, outside the cancelled run.

### Statement coverage

`make test` writes Go package statement coverage to `coverage.out`.
`make coverage-check` measures the checkout and a detached worktree at the
exact merge base with `COVERAGE_BASE` (default `origin/main`) using the same
Go toolchain, race flags and package selection. CI combines separately
sharded profiles for the PR merge result, head and exact merge base. A
push to main compares the sharded main profile with its first parent's.
For the known legacy archival trace decoder, the CI base shard uses the
corrected test-only decoder to avoid rejecting valid split syscall records.
It still runs the archival placement test and measures the exact base's
production code.

Package coverage may drop by at most 0.1 percentage point; overall coverage
must not drop. The independent 81.0% `internal/autorepair` floor remains.
A package is removed when the head tree holds no `.go` files at its path; it
is listed, and the merge base's overall figure leaves it out. When one
comparison has both removed and new packages, the new ones together must
reach the removed ones' combined coverage minus 0.1, so a rename cannot
drop coverage.
Missing, empty, malformed, or incompatible profiles fail the gate. CI uploads
the complete head package profile as `coverage-out` before evaluating the
ratchet (seven-day retention).

Separately exercised binaries have their own reports, not inputs to the
ratchet. The harness builds them with `go build -cover`, passes a dedicated
`GOCOVERDIR`, and converts the counters with `go tool covdata textfmt`.

| Command | Statement coverage reported |
| --- | --- |
| `make coverage-subprocess` | CLI, content validation, Git hooks, and stdio MCP child processes from the selected Go suites, plus a combined report that counts each statement once across the selected packages and their children. Historical compatibility binaries and shell stand-ins are not instrumented. |
| `make check-installed` | Installed Ethos during storage acceptance; separate installed-binary artifact. |
| `make test-e2e-smoke`, `make test-e2e` | Ethos hooks in the wire scenarios that launch Ethos, not Claude Code or the provider proxy. |
| `make coverage-release-companion` | A same-source, native instrumented build run through the installer and release smoke. The exact staged and published bytes are verified independently and are not instrumented. |

The regular package suite still runs the two installed-hook syscall observer
tests without process instrumentation because those tests assert which files
the binary may write. Except for installed storage acceptance, these process
reports are written under `.tmp/statement-coverage/` and uploaded by their
corresponding CI jobs.
None of these reports measures branch coverage.

## Architecture

### Repository Layout

Everything the Claude Code plugin ships lives under `plugin/`, and nothing
else does:

| Path | Contents |
|------|----------|
| `plugin/.claude-plugin/plugin.json` | Plugin manifest. `mcpServers` points at the `ethos` binary on `PATH`, so no compiled code ships. |
| `plugin/commands/` | Slash commands (`name.md` + `name-dev.md` pairs). |
| `plugin/hooks/` | The hook scripts, `hooks.json`, and the `hooks` Go package that embeds the two git-hook scripts. |

The marketplace installs this directory with Claude Code's `git-subdir`
source (`"source": "git-subdir"`, `"path": "plugin"`), which does a blobless
partial clone plus `git sparse-checkout set --cone plugin` — so an install
never fetches `cmd/`, `internal/`, `tests/`, `docs/`, `scripts/`, `.github/`,
or this repo's own `.punt-labs/` and `.claude/` working state. Cone mode does
always materialize the files in the *repo root*, so the large root documents
(`DESIGN.md`, `CHANGELOG.md`, `prfaq.pdf`) still travel with an install; only
whole directories are excluded.

Two rules follow from that, and both are load-bearing:

- **The plugin surface must not reach outside itself at runtime.** A hook
  script may use `$HOME`, the `ethos` binary, and paths under the *consumer's*
  repo root; it may not reference a file elsewhere in this repo, because that
  file will not exist on an installed plugin. `${CLAUDE_PLUGIN_ROOT}` is
  `plugin/`.
- **`make dev` symlinks `$(CURDIR)/plugin`**, not the repo root, so a
  development install sees the same `CLAUDE_PLUGIN_ROOT` layout a real install
  does. The dev plugin's `self` server still launches `ethos serve` from `PATH`,
  so `make dev` runs `make install` first to put this checkout's build there;
  loading `plugin/` any other way (for example `claude --plugin-dir plugin`) runs
  whichever `ethos` is on `PATH`, installed release included.

The `hooks` Go package (`plugin/hooks`) is inside the plugin surface because
`go:embed` cannot reach above its own package directory and it embeds
`pre-commit.sh`/`commit-msg.sh`. Its three `.go` files ship with the plugin
and are inert there; Claude Code ignores files it does not recognize.

### Package Map

| Package | Responsibility |
|---------|---------------|
| `cmd/ethos/` | CLI entry point: identity, attribute, session, and admin commands |
| `internal/identity/` | Core identity model, validation, CRUD, attribute resolution |
| `internal/attribute/` | Generic CRUD for named markdown files (talents, personalities, writing styles) |
| `internal/process/` | Process tree walker: find topmost Claude ancestor PID |
| `internal/session/` | Session roster model, store with lock-based concurrency (flock on Unix, LockFileEx on Windows) |
| `internal/resolve/` | Identity resolution chain: repo-local → global → error |
| `internal/hook/` | Hook handlers (SessionStart, PreCompact, SubagentStart/Stop, SessionEnd, PreToolUse, PostToolUse), agent generation, format output |
| `internal/doctor/` | Installation health checks |
| `internal/role/` | Role model, CRUD, layered store |
| `internal/team/` | Team model, CRUD, layered store, referential integrity enforcement |
| `internal/mission/` | Mission contracts, pipelines, archetypes, write-set enforcement, result artifacts, event log |
| `internal/bundle/` | Team bundle discovery, resolution, validation (three-layer: repo → bundle → global) |
| `internal/seed/` | Embedded starter content (roles, talents, archetypes, pipelines, bundles) deployed by `ethos seed` |
| `internal/adr/` | ADR model and storage backing the `adr` MCP tool |
| `internal/mcp/` | MCP tool definitions and handlers (15 tools, including `pipeline`) |
| `internal/mcpclass/` | MCP tool-name classification (read-only / writes-outside-repo / writes-in-repo); single source of truth shared by the DES-069 verifier deny (`internal/hook`) and the build-time grant check (`cmd/validate-content`) |

### Storage Layout

DES-079 shipped the following repository boundary in v4.21.0; release
acceptance is pending. Resolve canonical store root **S** through Git's common directory
separately from invoking checkout **C**. Repository paths below are relative to S
unless marked C. "Yes" means intended for Git, not automatically staged/committed.
See [storage and publication contract](storage-layout.md) for the full roots,
authority, recovery, reader, publication/export and acceptance mapping.
DES-080 redaction shipped in v4.20.0; it does not prove the new destinations safe.

| Scope | Path | Git-tracked? |
|-------|------|-------------|
| Repo identities | `.punt-labs/ethos/identities/<handle>.yaml` | Yes |
| Repo talents | `.punt-labs/ethos/talents/<slug>.md` | Yes |
| Repo personalities | `.punt-labs/ethos/personalities/<slug>.md` | Yes |
| Repo writing styles | `.punt-labs/ethos/writing-styles/<slug>.md` | Yes |
| Repo config | `.punt-labs/ethos.yaml` | Yes |
| Repo roles | `.punt-labs/ethos/roles/<name>.yaml` | Yes |
| Repo teams | `.punt-labs/ethos/teams/<name>.yaml` | Yes |
| Repo agents | `.punt-labs/ethos/agents/<name>.md` | Yes |
| Global identities | `~/.punt-labs/ethos/identities/<handle>.yaml` | No |
| Extensions (global) | `~/.punt-labs/ethos/identities/<handle>.ext/<tool>.yaml` | No |
| Global talents | `~/.punt-labs/ethos/talents/<slug>.md` | No |
| Global personalities | `~/.punt-labs/ethos/personalities/<slug>.md` | No |
| Global writing styles | `~/.punt-labs/ethos/writing-styles/<slug>.md` | No |
| Global roles | `~/.punt-labs/ethos/roles/<name>.yaml` | No |
| Global teams | `~/.punt-labs/ethos/teams/<name>.yaml` | No |
| Global bundles | `~/.punt-labs/ethos/bundles/<name>/` | No |
| Repo ADRs | `.punt-labs/ethos/adrs/<id>.yaml` | Yes; repo-first read, legacy global fallback |
| Global ADRs / legacy fallback | `~/.punt-labs/ethos/adrs/<id>.yaml` | No |
| Repo bundles | `.punt-labs/ethos-bundles/<name>/` | Yes |
| Contracts with inline decisions, all results, delegation records, corrections | `.punt-labs/ethos/missions/<id>/` selected blame records | Yes |
| Mission summaries | `.punt-labs/ethos/missions.jsonl` | Yes |
| Pipeline run records | `.punt-labs/ethos/runs/<run-id>.yaml` ([run records](run-record.md)) | Yes |
| Prompts, full reflections and sealed mission/session chunks | `.punt-labs/local/ethos/trace/` plus record-relative path | No; retained in both modes |
| Audit live / mission live | `.punt-labs/local/ethos/{sessions/<sid>.audit.jsonl,missions/<id>/<sid>.log.jsonl}` | No |
| Repository extension overlays | `.punt-labs/local/ethos/identities/<handle>.ext/<ns>.local.yaml` | No |
| Repository locks, receipts, scratch and all temporary staging | `.punt-labs/local/ethos/` | No |
| Publication copies / manifests | `C/.punt-labs/ethos/` selected paths / `provenance/` | Yes; actual C index |
| Generated agents / enablement deposits | C's `.claude/agents/` and documented guide/marker/import paths | Yes |
| Sessions | `~/.punt-labs/ethos/sessions/<session-id>.yaml` | No |

Validate `record` once per request: omitted is `blame`, `full` opts in
prospectively, invalid fails visibly. Both retain local history at S; default
sealing performs no index access, full adds per-entry eligible copies into C.
No source-tree ignore workaround, adjacent staging or `EXDEV` copy-over fallback.
Retained history is not scratch: removal of linked C distinct from S must retain
even unsealed tails without SessionEnd; deleting S is outside that guarantee.
Use `.tmp/opencode/` for development reports/checks, not product-owned history.

### Identity Schema

```yaml
name: Mal Reynolds
handle: mal
kind: human                           # or "agent"
email: mal@serenity.ship               # beadle binding
github: mal                            # biff binding
agent: .claude/agents/mal.md           # claude code agent binding
writing_style: concise-quantified      # slug → writing-styles/concise-quantified.md
personality: principal-engineer        # slug → personalities/principal-engineer.md
talents:                               # slugs → talents/<slug>.md
  - formal-methods
  - product-strategy
```

### Design Invariants

- **Multiple integration surfaces.** Other tools integrate with ethos via its CLI, via MCP, or by reading its filesystem state directly. Ethos is consumed through these surfaces, not as a Go library API.
- **Same schema for humans and agents.** The `kind` field is the only structural difference.
- **Agent definition is a channel binding.** Like voice or email — the `.md` file defines tools and workflow, ethos defines who.
- **No consumer-specific fields.** Never add fields for a specific consumer (Beadle, Biff, Vox). Use the generic extension mechanism — any tool can read/write arbitrary key-value pairs scoped to a namespace. Ethos validates constraints but does not know what the keys mean.
- **Preserve identity content.** Source `.md` files are the authority on personality, writing style, and talent content. Hooks and persona blocks may restructure (strip leading headings, fold the first paragraph into the opening line, list talents as slugs) but must not discard or summarize the underlying meaning.
- **Three-layer resolution.** All layered stores resolve repo-local → active bundle → global. Bundle layer is read-only. `active_bundle` in `.punt-labs/ethos.yaml` selects the bundle; when unset and `.punt-labs/ethos/` exists as a directory, legacy two-layer behavior is preserved (DES-051).
- **This repo runs resolution: repo-only.** The `engineering` closure is vendored under `.punt-labs/ethos/`, with `.vendor.yaml` as the manifest recording which identities, roles, teams, and other attributes were pulled in and from where. The global store (`~/.punt-labs/ethos/`) is not consulted during resolution here, except to find the caller's own identity — everything else this repo needs to build itself with ethos lives in the vendored tree. To refresh the vendored set after upstream `team` changes, run `ethos vendor --team engineering --apply --prune`.
- **Pipeline start validates before creation.** If any stage fails validation (missing worker, evaluator, or archetype), zero missions are created. During Create, missions are persisted sequentially; if a later stage fails, earlier stages remain and must be cleaned up manually before retrying.

## Go Standards

Module path: `github.com/punt-labs/ethos/v4`. Follows [Go standards](https://github.com/punt-labs/punt-kit/blob/main/standards/go.md).

## Operational Constraints

- **Self-install is safe.** `make install` may be run from inside Claude Code, even though that session's process tree holds the binary open. The recipe does `rm -f $(HOME)/.local/bin/ethos` before the `cp`, and `go build -o` unlinks its output the same way; `install.sh` takes the other standard route, writing a temp file and `mv`-ing it over. Unlinking or renaming replaces the *directory entry* — a running process keeps its own inode mapped — so no one ever writes into a running image and `ETXTBSY` never arises. What does fail is a hand-rolled in-place copy: `cp ethos ~/.local/bin/ethos` with no prior `rm` returns `ETXTBSY` ("text file busy") on Linux and macOS alike. Go through the Makefile rather than rolling your own copy. Build to `.tmp/ethos` when you want to exercise a binary without replacing the installed one — a convenience now, not a workaround.
- **Installing does not restart a running MCP server.** An `ethos serve` that started before the install keeps executing the old binary from its still-mapped inode; the very property that makes the install safe is what leaves the old code answering. Reconnect the ethos MCP server after `make install`, or the change you just built stays inert for the rest of the session.
