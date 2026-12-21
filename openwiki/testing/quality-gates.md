---
type: workflow
title: Testing and quality gates
description: What `make check` runs, the statement coverage ratchet, content validation, Z specification type-checking, storage acceptance through the real binary, test isolation from the real home (ETHOS_UNDER_TEST and check-home-untouched.sh), the snapshot test runner, the CI job layout, OpenCode harness checks and live smoke, the test tiers from pre-commit to post-release, test quarantine, and the weekly OpenWiki update workflow.
tags: [testing, make-check, coverage, ci, behavioral, opencode, test-isolation, openwiki]
verified:
  - by: openwiki/0.9.0
    at: 2026-12-21T08:05:46.625Z
sources:
  - id: openwiki-source-6fea2266ed8746dc57be1d1e
    resource: repo://.github/workflows/behavioral.yml
  - id: openwiki-source-6d4b4e707b8d60b6ccfa3425
    resource: repo://.github/workflows/openwiki-update.yml
  - id: openwiki-source-4f2678f93d3fd3835f9f2909
    resource: repo://.github/workflows/test.yml
  - id: openwiki-source-780989c458d2b488bd9a8d1b
    resource: repo://cmd/coverage-check/main.go
  - id: openwiki-source-ccc8c9299befffcccc08140f
    resource: repo://cmd/e2e-attribute/main.go
  - id: openwiki-source-0d0c7b44d37217b3281b828b
    resource: repo://cmd/validate-content/main.go
  - id: openwiki-source-8f402c5130c2a5703fe786c5
    resource: repo://internal/diagnostic/undertest.go
  - id: openwiki-source-012f2c78e3b1446dfc35803f
    resource: repo://Makefile
  - id: openwiki-source-eea532191019e0fe62e75129
    resource: repo://scripts/check-home-untouched.sh
  - id: openwiki-source-b42e780e9dbf270f09c9a09d
    resource: repo://scripts/ci-opencode.sh
  - id: openwiki-source-6366a963742dedc782456279
    resource: repo://scripts/opencode_live.py
  - id: openwiki-source-ad1284e386dd16349ec1352f
    resource: repo://scripts/opencode.py
  - id: openwiki-source-5b4255ae48fa081dca945811
    resource: repo://scripts/storage_acceptance.py
  - id: openwiki-source-146f0ed18cbc6fead6dc6783
    resource: repo://scripts/test-snapshot.sh
  - id: openwiki-source-3f8869fd3e6abe19c80723e3
    resource: repo://scripts/test-timed.sh
  - id: openwiki-source-125c2b2dcd48866e6445bb24
    resource: repo://test/test_snapshot_test.go
  - id: openwiki-source-cbd647eee54921144f512eef
    resource: repo://TESTING.md
generated: { by: "openwiki/0.9.0", at: "2026-12-21T08:05:46.625Z" }
---

# Testing and quality gates

`make check` is the required repository gate. `TESTING.md` maps each suite to
the Punt Labs testing standard and to the tier that runs it. The Makefile is
the source of truth for what each target does, and
`.github/workflows/test.yml` is the source of truth for what CI runs.

## `make check`

`make check` depends on these targets:

| Target | What it runs |
|---|---|
| `test-quarantine` | validates the quarantine inventory `tests/quarantine.tsv` |
| `lint` | golangci-lint, a Windows `go vet`, shellcheck (hook wrappers, `install.sh`, `.githooks/*` and the `scripts/test-*.sh`, `smoke-release.sh` and `check-home-untouched.sh` scripts), ruff and mypy |
| `docs` | Markdown checks |
| `coverage-check` | the full race-enabled package suite at head and at the merge base, then the coverage ratchet |
| `validate-content` | `go run ./cmd/validate-content` |
| `fuzz-check` | type-checks every Z specification under `docs/` with `fuzz` |
| `check-opencode` | offline OpenCode configuration checks and their unit tests |
| `check-storage` | storage acceptance through the real CLI, hook wrappers, MCP server and git hooks |
| `check-plugin-cache` | Claude plugin cache switching |

`make test` runs the package suite alone with race detection and writes
`coverage.out`.

## Test isolation from the real home

A test run must never add ethos state to the developer's real
`~/.punt-labs/ethos` (PL-2221) or change the enclosing checkout (PL-2233).
Three layers enforce this.

**The marker.** `internal/diagnostic` defines `ETHOS_UNDER_TEST`. A Go test
binary that links the package sets it on itself in `init`, so children it
starts inherit it. The Makefile exports it for every target in `TEST_TARGETS`
(`check`, `lint`, `test`, the coverage, storage, installed, OpenCode, e2e,
behavioral and release targets, among others), which covers the Python and
storage-acceptance runners and the binaries they start. Only the exact value
`1` counts as a marker; a stray `ETHOS_UNDER_TEST=0` in a real session does
not silence its logs. A test binary always counts as under test.

**The write rule.** Outside a test run, diagnostics may always write logs and
usage records under `$HOME`. Inside one, they may write only when `HOME` is
inside the temporary directory (compared after resolving symlinks, so macOS
`/var` → `/private/var` still matches); an unresolvable home is treated as
not writable. The marker is a backstop, not the rule: tests give every ethos
process a temporary home, because an `ethos` binary on `PATH` that predates
the marker ignores it. The diagnostics side is described in
[Doctor UI and diagnostics](../operations/doctor-ui-and-diagnostics.md).

**Git ceiling.** Test binaries that link the package, and the Makefile test
targets, add the real temporary directory to `GIT_CEILING_DIRECTORIES`
(keeping any entries already set). A test's temp dir is then never part of an
enclosing checkout even when `TMPDIR` points inside it, as the repo's `.envrc`
does with `.tmp/`.

**The CI check.** `scripts/check-home-untouched.sh` fails if
`$HOME/.punt-labs/ethos` exists at all (file, directory or symlink), listing
it recursively and telling the author that a test must give every ethos
process a home inside the temporary directory. The runner's home is one that
no ethos session uses, so anything there was written by a test. The script is
test tooling and is not shipped. `test.yml` runs it after the test steps with
`if: !cancelled()` in the `test-suite` shards (not for the `base` snapshot,
which predates the fix), `quality`, `subprocess-coverage`, `installed-smoke`
and `darwin-handoff` jobs.

`scripts/storage_acceptance.py` follows the same rule: `clean_env` gives each
fixture a temporary `HOME`, a cleared environment, fixed git dates and
`ETHOS_UNDER_TEST=1`, and the script's own runs with the real home (for
example the build and version check) carry the marker so they write nothing
there.

## Coverage ratchet

`coverage-check` resolves the merge base with `COVERAGE_BASE` (default
`origin/main`), measures the head checkout, then measures a detached worktree
at the merge base with the same Go toolchain and package selection.
`cmd/coverage-check` compares the two profiles:

- each package may drop by at most 0.1 percentage point;
- overall coverage must not drop;
- `internal/autorepair` must stay at or above 81.0%, independently of the
  base.

Missing, empty or malformed profiles fail the gate. In CI the `test-suite`
matrix runs five shards (`cli`, `git`, `hook`, `storage`, `remaining`) per
snapshot and uploads each shard's profile; the `coverage` job combines them
and requires exactly five per snapshot. A PR compares candidate, head and
merge base; a push to main compares with the first parent; other pushes only
check the autorepair floor.

Binaries run as child processes report coverage separately, not into the
ratchet: `make coverage-subprocess` (CLI, content validation, git hooks and
MCP children), `make check-installed`, `make test-e2e-smoke` and
`make coverage-release-companion`. Each builds with `go build -cover` and
converts counters with `go tool covdata textfmt`.

## Content validation

`cmd/validate-content` loads all repository content through the same
validators the product uses and reports every failure in one pass, one
`PASS`/`FAIL` line per check:

- identities: load, duplicate handles, struct validation, referential
  integrity, and that each identity's `agent` file exists;
- teams, roles and check sets: load, validate and cross-reference;
- README field tables equal the tables generated from `internal/schema`;
- `docs/ETHOS-SETUP.md`, the embedded copy and the deposited copy are equal
  (`make sync-embed` repairs drift);
- the deposited `.punt-labs/ethos/CLAUDE.md` equals the embedded guide;
- doctor checks, where WARN counts as pass;
- the MCP tool-name classification used by the verifier deny (see
  [Write-set and verifier enforcement](../missions/write-set-and-verifier-enforcement.md)).

## Z specifications

`fuzz-check` finds Z specs by content: any `.tex` file under `docs/` that
loads the `fuzz` package. Each is type-checked with `fuzz <file>`. A machine
without `fuzz` prints a loud skip and passes. In CI, a missing `fuzz` or zero
detected specs fails the gate; the `quality` job installs `fuzz` from the
pinned z-spec installer with `--fuzz-only`.

## Storage acceptance and installed binary

`check-storage` runs the driver's own unit tests
(`storage_acceptance_test.py`) and then `scripts/storage_acceptance.py`
against a built binary in isolated fixtures. Its cases include `default_seal`,
`modes`, `audit_recovery`, `lifecycle`, `required_event_failure`,
`worktree_retention`, `full_export`, `publish_squash`, `mcp_modes` and
`upgrade`. Every case must execute. The driver records the product inputs
before and after the build and fails if they changed, or if the binary or the
shipped `plugin/` wrappers changed during the run. Evidence goes under
`.tmp/opencode/storage-acceptance/`, which CI uploads when the step fails.

`check-installed` builds an instrumented binary, installs it with
`install.sh --no-plugin` into a temporary HOME outside the checkout with a
cleared environment, checks that the installed bytes equal the build and that
starter content was seeded, then runs the same storage acceptance against the
installed executable. Its coverage report goes to
`.tmp/opencode/installed-coverage/`. PR and main CI run it on Linux and
macOS.

## Snapshot test runner

`scripts/test-snapshot.sh` runs a command in a throwaway detached worktree of
a commit, so a test run sees exactly the committed or staged content and
cannot disturb the working tree. It has two modes:

- `staged`: runs `git diff --cached --check`, writes the staged paths
  (NUL-separated, without rename detection) to a scratch file exported as
  `ETHOS_STAGED_PATHS`, turns the index into a tree with `git write-tree` and
  commits it with `commit-tree` under a fixed `Ethos` identity with signing
  off, parented on `HEAD` when one exists;
- `commit <sha>`: uses the given commit.

An unknown mode exits 2. Before creating the worktree the script unsets every
variable `git rev-parse --local-env-vars` lists, so hook-provided git
environment cannot leak in; it adds the worktree with `core.hooksPath` set to
`/dev/null`, changes into it and runs the command with `GOWORK=off`.

Cleanup is part of the contract. On exit the script leaves the snapshot
directory, removes the worktree with `git worktree remove --force`, then
deletes the scratch directory. If removal fails it keeps the scratch
directory, prints `test-snapshot: cleanup incomplete; check <path> and git
worktree list`, and turns an otherwise successful run into exit 1. `INT` and
`TERM` exit 130 and 143 and still clean up.
`test/test_snapshot_test.go` locks the worktree with `git worktree lock .` as
the command and asserts a nonzero exit, the message, and that the
unremovable `checkout` directory still exists for inspection.

`make test-changed` uses it for the pre-commit tier: with
`ETHOS_STAGED_PATHS` already set it runs `scripts/test-changed.sh` directly;
otherwise it runs `scripts/test-timed.sh pre-commit 30` around
`test-snapshot.sh staged make test-changed`. `test-timed.sh` prints elapsed
time against the budget as `within` or `over` and returns the command's own
exit status, so a budget overrun is reported, not enforced.

## End-to-end and live suites

- `make test-e2e-smoke` / `make test-e2e` run the pytest wire harness in
  `tests/e2e`: a real Claude CLI against local LiteLLM and stubbed providers,
  with an instrumented ethos binary for the hooks. `cmd/e2e-attribute`
  reports the byte size of one captured request split into system prompt
  (cut at the persona-block markers), tool schemas and message history;
  token counts are not implemented. CI runs the smoke marks on every push and
  PR (`e2e-smoke`) and the full sweep only on tags and manual dispatch
  (`e2e-release`); failure artifacts are redacted before upload.
- `make test-behavioral` runs `go test -tags behavioral ./tests/behavioral/`.
  It requires `ANTHROPIC_API_KEY` and the `claude` CLI; a judge model scores
  whether Claude follows or rejects mission instructions. Nightly runs it
  daily at 06:07 UTC on `main` and alerts through a Biff wall on failure.

## OpenCode harness

`scripts/opencode.py` is a stdlib-only helper with these commands: `check`,
`prepare-nightly`, `doctor`, `smoke`, `sources` and `extract`. Live commands
import `scripts/opencode_live.py`.

**Offline check (`make check-opencode`, in `make check` and PR CI).** It also
runs `opencode_test.py`. `check()` validates, without OpenCode installed:

- the exact root keys of `opencode.json`, the pinned `bifrost/openai/gpt-6-astra#high`
  leader on the `build` agent, the single instructions file
  `docs/opencode-workflow.md`, the Go-only LSP and formatter policy (gofmt on,
  every other reviewed built-in formatter disabled);
- the root permission list and each specialist's reviewed permission list
  (`.opencode/agents/*.md`): every specialist is a subagent with a fixed
  model and may not delegate. Apart from `bwk`, specialists may not edit
  sources (only `jms` may edit `docs/spec-*.tex`) and are held to short
  allow-lists of shell commands; no specialist may run a release, and `bwk`
  is denied `git add/commit/push`, `gh` and `punt release`;
- the six-server MCP roster (`vox`, `beadle`, `quarry`, `zspec`, `lux`,
  `context7`), its transports and timeouts, with Context7 authenticated by an
  environment-reference Bearer header;
- the skill and command rosters and that each command names its maintained
  adapter and does not use shell interpolation;
- a scan of the OpenCode files and `scripts/opencode*.py` for literal
  credentials, non-portable home paths, and (for Python) syntax and trailing
  whitespace.

Failures print a bounded message; resolved configuration values are never
echoed.

**Live checks (not PR gates).** `make doctor-opencode` runs `doctor`, which
re-runs the offline check, requires OpenCode `2.2.5` exactly, and compares the
live agents, models and variants, effective permissions, default reasoning,
formatter settings, skills, commands and MCP statuses against the reviewed
policy. It waits for pending MCP servers up to a budget and requires all six to
be `connected`. `make smoke-opencode` runs `smoke`, which spends model
credits through four stages, selectable with `--stage` (and the
`smoke-opencode-children`, `-discovery`, `-health` and `-formatter` targets):

| Stage | What it proves |
|---|---|
| `children` | each specialist runs as a native child of an edit-denied parent, reads `go.mod` and returns the `task-result` header protocol on its pinned model |
| `discovery` | the maintained prfaq, punt-release and z-spec skills and sibling-repository sources are found and read, and the discovery shell commands exit 0 |
| `health` | one exact Code Mode `execute` call reaches the six MCP servers' status tools and each response validates |
| `formatter` | a sentinel-only patch yields `gofmt` output for Go and byte preservation for other file types in a scratch fixture |

Every stage snapshots the git-visible source tree before and after and fails
if anything outside scratch changed. Each run writes a `receipt.json` under
`.tmp/opencode/smoke-*` that is kept, not deleted. Failures of required tool
calls report the command and a bounded output tail only for the fixed
discovery commands; other commands are withheld.

`OPENCODE_PROFILE` selects `bifrost` (default) or `direct-openai`; the latter
passes `--nightly` to `doctor` and the discovery smoke.

**Nightly.** The `opencode-live` job in the Nightly workflow runs
`scripts/ci-opencode.sh install` then `smoke` on `main`. The script uses an
isolated `$RUNNER_TEMP` home, installs OpenCode 2.2.5 with a checked SHA-256
and pinned sibling repositories and tools, starts local IMAP, vox, quarry and
lux fixtures without the live API keys, runs `opencode.py prepare-nightly` to
switch the pins to the direct OpenAI roster in the disposable checkout, then
runs `opencode.py smoke --nightly`. It requires the `OPENAI_API_KEY` and
`CONTEXT7_API_KEY` secrets, uploads filtered receipts, and failure of either
Nightly job triggers the Biff notification.

## Tiers

| Tier | Runs | Budget |
|---|---|---|
| Pre-commit (`make hooks` opt-in) | gitleaks on the staged index, whitespace, tests for packages affected by staged paths and their reverse dependents | under 30 s |
| Pre-push | full race suite in a detached worktree of the pushed commit, plus `test-subprocess-fast`; `v*` release tags skip it | under 3 min |
| PR and main | sharded race suite, coverage ratchet, legacy corpus, storage, plugin cache, installed checks, offline OpenCode, Z specs, wire smoke, docs | under 10 min |
| Nightly | behavioral suite and OpenCode smoke | up to 1 h |
| Release candidate / post-release | install through `install.sh` and smoke CLI, plugin manifest, MCP stdio and hooks | 10 min / 5 min per runner |

`make hooks` adds the development gates in front of existing git hooks
without changing `core.hooksPath` or the commit-msg hook, so the ethos audit
seal and provenance trailer keep running.

Tests that start a real child process are listed in
`tests/go-subprocess-tests.txt`, which `make test-unit` and
`make test-subprocess` use to split the suite.

The aggregate `test` job in `test.yml` depends on `test-suite`, `quality`,
`coverage`, `subprocess-coverage`, `installed-smoke`, `legacy-corpus` and
`darwin-handoff` and succeeds only if every one reports success.

## Quarantine

A flaky test is moved behind `//go:build quarantine`, renamed
`TestQuarantined_<Name>`, and listed in `tests/quarantine.tsv` with its Linear
issue, owner, an expiry within 14 days and a reason. Validation rejects an
unlisted quarantined test and a listed test that still runs by default.
`make test-quarantine-run` runs only the listed tests. The inventory is empty.

## Weekly OpenWiki update

`.github/workflows/openwiki-update.yml` regenerates this wiki. It runs Mondays
at 08:00 UTC and on manual dispatch, only in `punt-labs/ethos` (forks skip it
because they hold no model key). It checks out full history so
`openwiki code --update` can diff `HEAD` against the commit it last
documented, installs pinned `openwiki@0.9.0` (with optional Mermaid
validation packages), and runs `openwiki code --update --print` with the
Anthropic provider and the same `ANTHROPIC_API_KEY` secret as the behavioral
job.

The run step is `continue-on-error`. Afterwards (unless cancelled) the
workflow deletes `openwiki/.run.json`, lists the paths to stage (`openwiki`,
`AGENTS.md`, this workflow file, and `CLAUDE.md` only if it exists) and opens
or updates a single `openwiki/update` pull request titled `docs: update
OpenWiki`. The PR body records the OpenWiki outcome; when it was `failure`,
the PR intentionally keeps only the pages completed before the failure so
merging it advances the baseline. A final step then fails the workflow if
OpenWiki failed. It is not part of the `test` aggregate and does not gate PRs.

## Related pages

- [Architecture overview](../architecture/overview.md)
- [Quickstart](../quickstart.md)
- [Doctor UI and diagnostics](../operations/doctor-ui-and-diagnostics.md)
- [Claude Code hooks](../hooks/claude-code-hooks.md)
