---
type: workflow
title: Testing and quality gates
description: What `make check` runs, the statement coverage ratchet, content validation, markdownlint scope, CI jobs, test lanes and snapshot runners, Z specification type-checking, storage acceptance through the real binary, installed-binary checks, wire end-to-end and nightly behavioral suites, OpenCode harness checks, the test tiers from pre-commit to post-release, and test quarantine.
tags: [testing, make-check, coverage, ci, behavioral, opencode]
verified:
  - by: openwiki/0.9.0
    at: 2026-12-28T08:05:38.863Z
sources:
  - id: openwiki-source-4f2678f93d3fd3835f9f2909
    resource: repo://.github/workflows/test.yml
  - id: openwiki-source-4e55da5497cd8e3548b6e6eb
    resource: repo://.markdownlint-cli2.jsonc
  - id: openwiki-source-780989c458d2b488bd9a8d1b
    resource: repo://cmd/coverage-check/main.go
  - id: openwiki-source-ccc8c9299befffcccc08140f
    resource: repo://cmd/e2e-attribute/main.go
  - id: openwiki-source-0d0c7b44d37217b3281b828b
    resource: repo://cmd/validate-content/main.go
  - id: openwiki-source-c26f7863a139cbc7a08f32a0
    resource: repo://cmd/validate-content/mcp_classification.go
  - id: openwiki-source-012f2c78e3b1446dfc35803f
    resource: repo://Makefile
  - id: openwiki-source-146f0ed18cbc6fead6dc6783
    resource: repo://scripts/test-snapshot.sh
  - id: openwiki-source-cbd647eee54921144f512eef
    resource: repo://TESTING.md
  - id: openwiki-source-06bf4566d086c31382858212
    resource: repo://tests/go-subprocess-tests.txt
generated: { by: "openwiki/0.9.0", at: "2026-12-28T08:05:38.863Z" }
---

# Testing and quality gates

`make check` is the required repository gate. `TESTING.md` maps each suite to
the Punt Labs testing standard and to the tier that runs it. The Makefile is
the source of truth for what each target does.

## `make check`

`make check` depends on these targets:

| Target | What it runs |
|---|---|
| `test-quarantine` | validates the quarantine inventory `tests/quarantine.tsv` |
| `lint` | golangci-lint, a Windows `go vet`, shellcheck, ruff and mypy |
| `docs` | `markdownlint-cli2` over `**/*.md`, excluding `node_modules` and the autorepair corpus and damage fixtures; `.markdownlint-cli2.jsonc` additionally ignores `CLAUDE.local.md`, scratch and local state directories, `research/`, generated `openwiki/**/index.md` and the e2e fixtures |
| `coverage-check` | the full race-enabled package suite at head and at the merge base, then the coverage ratchet |
| `validate-content` | `go run ./cmd/validate-content` |
| `fuzz-check` | type-checks every Z specification under `docs/` with `fuzz` |
| `check-opencode` | offline OpenCode configuration checks and their unit tests |
| `check-storage` | storage acceptance through the real CLI, hook wrappers, MCP server and git hooks |
| `check-plugin-cache` | Claude plugin cache switching |

`make test` runs the package suite alone with race detection and writes
`coverage.out`.

## Coverage ratchet

`coverage-check` resolves the merge base with `COVERAGE_BASE` (default
`origin/main`), measures the head checkout, then measures a detached worktree
at the merge base with the same Go toolchain and package selection.
`cmd/coverage-check` compares the two profiles:

- each package may drop by at most 0.1 percentage point;
- overall coverage must not drop;
- `internal/autorepair` must stay at or above 81.0%, independently of the
  base.

Missing, empty or malformed profiles fail the gate. CI shards the profiles
and compares the PR merge result, head and merge base; a push to main
compares with the first parent.

Binaries run as child processes report coverage separately, not into the
ratchet: `make coverage-subprocess` (CLI, content validation, git hooks and
MCP children), `make check-installed`, `make test-e2e-smoke` and
`make coverage-release-companion`. Each builds with `go build -cover` and
converts counters with `go tool covdata textfmt`.

## Content validation

`cmd/validate-content` is CI infrastructure: it runs validators that already
exist in the `internal/*` packages over repository content and reports every
failure in one pass, one `PASS`/`FAIL` line per check, then exits non-zero if
any check failed. A hard failure that prevents any result (a missing ethos
root, a bad bundle resolution, a `resolution: repo-only` repository that
cannot be honored) exits 1 before the list is printed.

By default it locates the repository store the way the CLI does. With
`--ethos-root` it validates the named store instead, ignoring the config of
the directory it is invoked from, and `--global-root` overrides the machine
root. It resolves the active bundle and resolution mode through the shared
`internal/bundle` and `internal/resolve` logic, so a repo-local bundle that
supplies a talent is visible and a repo-only misconfiguration fails loudly
rather than being validated under a config nothing would run.

The checks are:

- identities: load warnings, duplicate handles, struct validation,
  referential integrity, and that each identity's `agent` file exists;
- attributes (personalities, writing styles, talents) across the repo,
  bundle and, in layered mode, global stores: valid slug and non-empty
  content;
- teams, roles and check sets: load, validate and cross-reference, including
  the project check-policy reference and each role's check reference;
- `docs/ETHOS-SETUP.md`, the embedded copy and the deposited
  `.punt-labs/ethos/ETHOS-SETUP.md` are byte-equal (`make sync-embed`
  repairs the embed);
- the deposited `.punt-labs/ethos/CLAUDE.md` equals a fresh project-scope
  render of the embedded guide, with its table filled from the built-in,
  repo and bundle pipeline templates; re-running `ethos enable` repairs
  drift;
- the repo-only completeness check from `internal/doctor`, which passes as
  not applicable in layered mode; a WARN counts as pass;
- the MCP tool-name classification used by the verifier deny, scoped to this
  repository's own roles (see
  [Write-set and verifier enforcement](../missions/write-set-and-verifier-enforcement.md));
- the fields tables in the seeded identity, role and team READMEs equal the
  tables generated from `internal/schema`. The check reads the embedded
  bytes that ship in the binary, so a stale committed README fails the build
  as soon as the registry changes.

The package tests drive the checks against fixture trees and snapshots,
including that an explicit target ignores the invoking config and that a
retargeted root alias does not retarget the run.

## Z specifications

`fuzz-check` finds Z specs by content: any `.tex` file under `docs/` that
loads the `fuzz` package. Each is type-checked with `fuzz <file>`. A machine
without `fuzz` prints a loud skip and passes. In CI, a missing `fuzz` or zero
detected specs fails the gate.

## Storage acceptance and installed binary

`check-storage` runs `scripts/storage_acceptance.py` against a built binary in
isolated fixtures. Its cases include `default_seal`, `modes`,
`audit_recovery`, `lifecycle`, `required_event_failure`,
`worktree_retention`, `full_export`, `publish_squash`, `mcp_modes` and
`upgrade`. Every case must execute.

`check-installed` builds an instrumented binary, installs it with
`install.sh --no-plugin` into a temporary HOME outside the checkout with a
cleared environment, checks that the installed bytes equal the build and that
starter content was seeded, then runs the same storage acceptance against the
installed executable. Its coverage report goes to
`.tmp/opencode/installed-coverage/`. PR and main CI run it on Linux and
macOS.

## End-to-end and live suites

- `make test-e2e-smoke` / `make test-e2e` run the pytest wire harness in
  `tests/e2e`: a real Claude CLI against local LiteLLM and stubbed providers,
  with an instrumented ethos binary for the hooks. `cmd/e2e-attribute`
  reports the byte size of one captured request split into system prompt
  (cut at the persona-block markers), tool schemas and message history;
  token counts are not implemented.
- `make test-behavioral` runs `go test -tags behavioral ./tests/behavioral/`.
  It requires `ANTHROPIC_API_KEY` and the `claude` CLI; a judge model scores
  whether Claude follows or rejects mission instructions. Nightly runs it
  daily at 06:07 UTC on `main` and alerts through a Biff wall on failure.
- `make doctor-opencode` checks live OpenCode discovery and six MCP
  connections. `make smoke-opencode` runs real specialist children and tool
  calls and spends model credits. Neither is a PR gate.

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

`make hooks` pre-commit and pre-push run inside throwaway git worktrees made
by `scripts/test-snapshot.sh`: `staged` mode checks staged whitespace, writes
the index as a tree and commits it, `commit` mode takes a commit, and either
way the command runs in a detached worktree with inherited `GIT_*` variables
unset, so unstaged and untracked files never influence the result. The
worktree is removed on exit, and an incomplete cleanup fails the run.
`scripts/test-timed.sh` reports wall-clock time against each tier budget
without turning an overrun into a timeout. `make test-push` runs
`scripts/test-push.sh`, which splits `cmd/ethos` and `internal/hook` into
complementary `-run`/`-skip` partitions that run in parallel with the other
packages.

## Test lanes

| Target | What it selects |
|---|---|
| `make test-unit` | default Go tests that do not start a real subprocess |
| `make test-subprocess` | default Go tests that start real local child processes |
| `make test-subprocess-fast` | two dormant and fail-loud Git hook entry-point tests in `plugin/hooks`, run at pre-push |
| `make test-performance` | race-instrumented `TestRedactLiveLongSessionBudget` in `internal/hook`; CI also runs it uninstrumented with `ETHOS_TEST_PERF_BUDGET=1` to enforce the timing budget |
| `make test-live`, `make test-agent` | aliases for `make test-behavioral` |
| `make test-nightly` | quarantine review, then the behavioral suite, under a 3600 s budget |
| `make test-release-candidate`, `make test-post-release` | `scripts/smoke-release.sh` against checksummed `dist/` (300 s) or the published release (120 s) |

`scripts/test-kind.py` splits unit from subprocess tests using
`tests/go-subprocess-tests.txt`, which lists package directory and top-level
test name pairs for default tests that cross a real process boundary, sorted;
an entry is needed whenever a test or subtest starts a real child process,
including Git started by fixture setup. Every test target exports
`ETHOS_UNDER_TEST=1` and adds the temporary directory to
`GIT_CEILING_DIRECTORIES`, so a test run cannot write logs or usage records
into the developer's real home or modify the enclosing checkout; CI jobs
then run `scripts/check-home-untouched.sh` to prove it.

## GitHub Actions

`.github/workflows/test.yml` runs on pushes to main, `v*` tags, pull requests
and manual dispatch. Its jobs are:

- `test-suite`: a matrix of the `cli`, `git`, `hook`, `storage` and
  `remaining` shards, each run against snapshots `candidate`, `head` and
  `base` on pull requests (`candidate` and `base` on main). The `hook` shard
  also requires named handoff-sandbox proof tests to exist and pass rather
  than skip. Each shard uploads a race coverage profile.
- `coverage`: combines the five shard profiles per snapshot, then runs
  `cmd/coverage-check` for the ratchet and the autorepair floor.
- `quality`: golangci-lint, ShellCheck, the quarantine inventory, installs
  `fuzz` from a pinned z-spec commit, then `validate-content`,
  `check-opencode`, `check-storage`, `check-plugin-cache`, `fuzz-check`, and
  the redaction budget and race companion runs.
- `subprocess-coverage`, `installed-smoke` (Linux and macOS),
  `darwin-handoff`, `legacy-corpus`, `secret-scan` and `verify-tools`
  (`make tools` on Linux and macOS); and `e2e-smoke` for the wire harness.
  `e2e-release` runs the full wire sweep only on tags or manual dispatch.
- `test`: the aggregate gate that requires `test-suite`, `quality`,
  `coverage`, `subprocess-coverage`, `installed-smoke`, `legacy-corpus` and
  `darwin-handoff` to have succeeded.

## Quarantine

A flaky test is moved behind `//go:build quarantine`, renamed
`TestQuarantined_<Name>`, and listed in `tests/quarantine.tsv` with its Linear
issue, owner, an expiry within 14 days and a reason. Validation rejects an
unlisted quarantined test and a listed test that still runs by default.
`make test-quarantine-run` runs only the listed tests. The inventory is empty.

## Related pages

- [Architecture overview](../architecture/overview.md)
- [Quickstart](../quickstart.md)
