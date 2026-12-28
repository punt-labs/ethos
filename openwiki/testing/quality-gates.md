---
type: workflow
title: Testing and quality gates
description: What `make check` runs, the statement coverage ratchet, content validation, Z specification type-checking, storage acceptance through the real binary, installed-binary checks, wire end-to-end and nightly behavioral suites, OpenCode harness checks, the test tiers from pre-commit to post-release, and test quarantine.
tags: [testing, make-check, coverage, ci, behavioral, opencode]
verified:
  - by: openwiki/0.9.0
    at: 2026-12-28T21:55:43.843Z
sources:
  - id: openwiki-source-780989c458d2b488bd9a8d1b
    resource: repo://cmd/coverage-check/main.go
  - id: openwiki-source-ccc8c9299befffcccc08140f
    resource: repo://cmd/e2e-attribute/main.go
  - id: openwiki-source-0d0c7b44d37217b3281b828b
    resource: repo://cmd/validate-content/main.go
  - id: openwiki-source-012f2c78e3b1446dfc35803f
    resource: repo://Makefile
  - id: openwiki-source-cbd647eee54921144f512eef
    resource: repo://TESTING.md
generated: { by: "claude-code", at: "2026-12-28T21:55:43.843Z" }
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
| `docs` | Markdown checks |
| `coverage-check` | the full race-enabled package suite at head and at the merge base, then the coverage ratchet |
| `validate-content` | `go run ./cmd/validate-content` |
| `fuzz-check` | type-checks every Z specification under `docs/` with `fuzz` |
| `check-opencode` | offline OpenCode configuration checks and their unit tests |
| `check-storage` | storage acceptance through the real CLI, hook wrappers, MCP server and git hooks |
| `check-plugin-cache` | Claude plugin cache switching |
| `check-scripts` | tests that the test helper scripts refuse arguments outside what they expect |

`make test` runs the package suite alone with race detection and writes
`coverage.out`.

## Coverage ratchet

`coverage-check` resolves the merge base with `COVERAGE_BASE` (default
`origin/main`), measures the head checkout, then measures a detached worktree
at the merge base with the same Go toolchain and package selection.
`cmd/coverage-check` compares the two profiles:

- each package measured in both profiles may drop by at most 0.1 percentage
  point;
- a package that only the merge base measured fails, unless the head tree no
  longer has it (the directory is absent or holds no `.go` files). A removed
  package is listed as `removed` and left out of the merge base's overall
  figure, so the two overall figures compare the code head still has;
- overall coverage must not drop;
- when one comparison has both removed and new packages, the new packages
  together must be covered at least as well as the removed ones, within 0.1
  point. A rename looks like a removal plus a new package, and this rule is
  what compares the two;
- `internal/autorepair` must stay at or above 81.0%, independently of the
  base, whenever the package has test files.

`-root` names the head tree used to detect removed packages. It must hold the
`go.mod` of the ethos module, and a profile block outside that module is an
error. Missing, empty or malformed profiles fail the gate. CI shards the profiles
and compares the PR merge result, head and merge base; a push to main
compares with the first parent.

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
- the deposited `.punt-labs/ethos/CLAUDE.md` equals the embedded guide with
  its pipeline table filled from the built-in templates and those of this
  repository and its bundle;
- talents, personalities and writing styles: valid slugs and non-empty
  content;
- doctor checks, where WARN counts as pass;
- the MCP tool-name classification used by the verifier deny (see
  [Write-set and verifier enforcement](../missions/write-set-and-verifier-enforcement.md)).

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

A separate workflow, `.github/workflows/provenance.yml`, runs
`ethos provenance check` on every pull request to `main`; see
[Provenance, publication and export](../operations/provenance-and-publication.md).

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

Tests that start a real child process are listed in
`tests/go-subprocess-tests.txt`, which `make test-unit` and
`make test-subprocess` use to split the suite.

## Quarantine

A flaky test is moved behind `//go:build quarantine`, renamed
`TestQuarantined_<Name>`, and listed in `tests/quarantine.tsv` with its Linear
issue, owner, an expiry within 14 days and a reason. Validation rejects an
unlisted quarantined test and a listed test that still runs by default.
`make test-quarantine-run` runs only the listed tests. The inventory is empty.

## Related pages

- [Architecture overview](../architecture/overview.md)
- [Provenance, publication and export](../operations/provenance-and-publication.md)
- [Quickstart](../quickstart.md)
