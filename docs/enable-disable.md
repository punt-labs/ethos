# `ethos enable` / `ethos disable`: mapping the tool-enable-disable standard onto ethos

**Status**: Draft. Bead `ethos-ik4j`. Mission `m-2026-07-22-001`.
Conforms to punt-kit `standards/tool-enable-disable.md` (§2.1–2.13) and
`standards/punt-labs-dir.md` (PLD-7 zones, PLD-9 replacement, PLD-10
relocation). Bare section numbers below cite tool-enable-disable; `PLD-n`
cites punt-labs-dir clauses.

This is a **conformance** design. The external contract — the import
line, the `enabled` marker, the vendored user guide, the write rules — is
fixed by the standard. The design decisions here are the *ethos-internal*
mapping: which paths are carved into which zone, which package owns which
correctness rule, how the v4.1.1 hook-chaining logic ports from shell into
the binary, and how `disable` unwinds it without touching repo-owned data.

## Problem

The org standard says every repo-scoped CLI ships `enable` / `disable`
(cli.md § Required Subcommands; §2.3). `enable` deposits a vendored
`.punt-labs/<tool>/CLAUDE.md`, writes the `enabled` marker, appends one
canonical `@`-import line to the repo `CLAUDE.md`, and registers any
repo-scoped hooks; `disable` reverses all four, non-destructively (§2.9).

Ethos does not have these verbs. Today three things stand in for them,
each wrong under the new standard:

1. **`install.sh` owns per-repo enablement.** When run inside a work tree,
   the v4.1.1 installer chains the DES-058 seal and DES-054 trailer git
   hooks into the repo's hooks directory (`install.sh:441–471`). This is
   the exact anti-pattern the standard rejects: machine-scoped `install`
   reaching into a specific repo's per-repo state. §2.13 makes `enable`
   the per-repo verb; `install` is machine scope only.
2. **No vendored guide, no import line, no marker.** Ethos ships no
   agent-facing `CLAUDE.md` (§2.5), registers no `@.punt-labs/ethos/CLAUDE.md`
   line (§2.4), and writes no `enabled` marker (§2.7). A repo cannot signal
   "ethos is on here" except by the presence of hooks — which the standard
   forbids as the enabled signal (§2.7).
3. **`doctor` fails every repo without the seal hook.** `CheckSealHook`
   (`internal/doctor/doctor.go:140`) returns FAIL for any repo whose
   pre-commit hook lacks an active seal call — including repos where ethos
   is not enabled at all. §2.11 requires hook checks to key on the
   `enabled` marker, so a dormant or never-enabled repo must pass.

The ethos-specific hazard that makes this more than a mechanical port:
**`.punt-labs/ethos/` already holds repo-owned content.** In this repo it
carries `identities/`, `teams/`, `roles/`, `agents/`, `personalities/`,
`talents/`, `missions/`, `missions.jsonl`, `sessions/` (sealed audit
chunks), and `ethos.yaml`. The standard's model — the tool owns
`.punt-labs/<tool>/` and overwrites it **wholesale** on every enable
(§2.2) — would destroy all of that. The vendored zone must be carved down
to the two files ethos actually deposits, and everything else must be
provably out of reach of the overwrite. punt-labs-dir PLD-7 provides the
carve-out mechanism (four zones + a vendored-zone manifest); this design
applies it to ethos's dense subtree.

## Chosen approach

`enable` and `disable` are thin cobra commands in `cmd/ethos/` over three
new internal packages, each owning one correctness contract. Nothing in
the enable path reads, merges, or overwrites repo config or seal-managed
data; the vendored zone is a two-file manifest and the collision rule
(PLD-9) guards everything else.

### Package layout

| Package | Responsibility | Ports / reuses |
|---------|---------------|----------------|
| `internal/claudemd/` | The §2.4 import-line writer: exclusive lock, atomic temp+rename, byte-preserving host-EOL append, terminator-insensitive idempotent match, fenced/indented code-block exclusion, symlink-resolving, mode-preserving. Pure, host-file-agnostic. | Ports the *correctness* of vox `GlobalClaudeImports` (`punt-labs/vox`, `src/punt_vox/claude_md.py`) into Go (§2.4). Adds the exclusive lock vox lacks. |
| `internal/githook/` | Git-hook chaining: marker sections, line-2 wholly-ours ID, non-shell skip-and-warn, unterminated-marker abort, symlink-target resolve, mktemp-fail-loud, host-status preservation, hooksPath/worktree resolution. `Chain(dest, src, tag, ident)` and `Unchain(dest, tag)`. | Ports `install.sh`'s `install_hook` / `emit_section` / `write_marker_form` / `is_shell_hook` / `resolve_hooks_dir` into Go; **shares** the resolver with `doctor.gitHooksDir` (§8 below). Stays a **pure chainer** — it receives the script bytes as `src` and never embeds them. The scripts are embedded by a separate `hooks` package (`plugin/hooks/embed.go`: `hooks.PreCommit`, `hooks.CommitMsg`), which sits beside the shellcheck-linted `.sh` files so one authoritative copy serves both the shell test suite and the Go chainer (an embed directive cannot reach files above its own package directory). This is a cleaner factoring than the round-2 design text, which put the embed in `githook` (rop NIT-1). |
| `internal/enable/` | Orchestration: deposit the vendored zone from the manifest, write/delete the `enabled` marker, drive `claudemd` for the import line, drive `githook` for the two chained hooks, merge/remove the `.claude/settings.json` entries. Embeds the vendored user guide via `go:embed`. | New. Depends on the two packages above. |

CLI surface: `cmd/ethos/enable.go` and `cmd/ethos/disable.go`, both in the
`admin` group (root.go:30), Pattern-1 direct delegation (cli.md). Global
`--json` reports the deposited paths, marker state, import-line action,
and per-hook chain result.

### Why three packages, not one

The import-line writer and the hook-chainer are independent correctness
contracts with distinct edge cases (code-block false positives vs.
truncated-marker aborts). Each is portable and testable in isolation, and
`githook`'s resolver is already needed by `doctor`. Folding them into one
`enable` package would couple two unrelated failure surfaces and block the
doctor refactor. The output contract of each stage matches the next:
`claudemd` returns "line added / already present / removed"; `githook`
returns "installed / chained / refreshed / skipped-non-shell / aborted";
`enable` composes those into one result.

## Zone map

This is the load-bearing table. It carves `.punt-labs/ethos/` per PLD-7 so
`enable` / `disable` touch only the Vendored and Marker zones and provably
never touch Config, Local, or seal-managed data.

| Path | Zone (PLD-7) | Owner | `enable`/`disable` behavior |
|------|-----------|-------|-----------------------------|
| `.punt-labs/ethos/CLAUDE.md` | Vendored | ethos | Deposited wholesale by `enable`; left dormant by `disable` |
| `.punt-labs/ethos/.vendored-manifest` | Vendored | ethos | The PLD-9 vendored-zone manifest (lists exactly the two vendored paths); deposited by `enable` |
| `.punt-labs/ethos/enabled` | Marker | ethos | Written by `enable`, deleted by `disable` (§2.7) |
| `.punt-labs/ethos/identities/` | Config | repo | **Never touched** |
| `.punt-labs/ethos/teams/` | Config | repo | **Never touched** |
| `.punt-labs/ethos/roles/` | Config | repo | **Never touched** |
| `.punt-labs/ethos/agents/` | Config | repo | **Never touched** |
| `.punt-labs/ethos/personalities/`, `talents/`, `writing-styles/` | Config | repo | **Never touched** |
| `.punt-labs/ethos.yaml` (today) → `.punt-labs/ethos/config.yaml` (planned, punt-labs-dir PLD-10) | Config | repo (via `setup`) | **Never touched** — enable interacts with neither the bare pointer today nor its future config-zone home |
| `.punt-labs/ethos/sessions/<date>-<sid>/audit-*.jsonl` | Seal-managed (audit-seal.md) | ethos audit | **Never touched** — sealed chunks are add-only, written by the seal, not by enable |
| `.punt-labs/ethos/missions/<id>/log-*.jsonl`, `missions.jsonl` | Seal-managed / tracked | ethos mission | **Never touched** |
| `.punt-labs/ethos/local/`, `*.local`, `*.local.*` | Local | user | **Never touched** |
| `.punt-labs/local/ethos/` | top-level local zone (punt-labs-dir PLD-2) | ethos runtime | **Never touched** — live audit/mission writes, gitignored |
| `<repo>/CLAUDE.md` | host file | user | One import line added/removed (§2.4) |
| git hooks dir `pre-commit`, `commit-msg` | outside subtree | shared | Marker section chained/unchained (§2.8, DES-058/DES-054) |

`<repo>/.claude/settings.json` is a shared host file: `enable` adds ethos's
rules to `permissions.allow` and removes obsolete Ethos prompts; `disable`
removes the Ethos grants and obsolete prompts (§2.8).

**The carve-out is enforced by the manifest, not by good intentions.** Per
PLD-9, `enable` writes **exactly** the vendored-zone-manifest set
(`CLAUDE.md` + `.vendored-manifest`) and removes any path in the previous
manifest but not the current one. The PLD-9 collision rule makes this safe:
`enable` may overwrite only a path the *previous* manifest also listed; a
new-manifest path that already exists but is **not** in the previous
manifest — every identity, team, role, sealed chunk — is a **collision**
that errors and names both paths, depositing nothing, rather than
clobbering. Because the ethos manifest lists only two files and never an
identity/team/seal path, the overwrite is bounded to those two by
construction.

**Gitlink hazard (ratified — see Ratified decisions #1):**
in consuming repos `.punt-labs/ethos` is a **gitlink** (submodule, mode
`160000`; punt-labs-dir PLD-12). You
cannot deposit `.punt-labs/ethos/CLAUDE.md` or the `enabled` marker into a
foreign git repo. `enable` in a gitlinked repo cannot write the vendored
zone at all — the same `ethos-e29s` vendor-first dependency the audit seal
already carries. In *this* repo the subtree is inline-vendored, so ethos's
own repo is unaffected; the hazard is fleet-wide.

## Verb specifications

### Personal scope (default)

`ethos enable` and `ethos disable` default to `--scope local`. For a
personal-only checkout, enable writes the guide and marker under
`.punt-labs/local/ethos/`, the import in `CLAUDE.local.md`, and grants in
`.claude/settings.local.json`. Personal enable adds missing ignore rules to
Git's clone-local `info/exclude` instead of editing shared `.gitignore`.
Local integration paths must be untracked. If the project is already enabled,
personal disable adds an
ignored `disabled` marker and personal enable removes it. Neither command
changes the shared guide, settings, or Git hooks. Personal disable writes the
local `disabled` marker even where no shared marker exists, so an older repo's
legacy `.gitignore` block is not converted; a later project enable leaves this
checkout off until a personal `ethos enable`.

`ethos status` and `ethos doctor` report effective enablement and the
deciding marker. In order of precedence: project opt-out, personal disabled,
project enabled, personal enabled. With no marker, the checkout is off.
While off, runtime MCP tools and hooks skip repository work; enable,
disable, status, and doctor are still available. The plugin enable/disable
commands and MCP tools use the same default and scopes.

### `ethos enable --scope project`

Run from inside a repo. Re-running leaves deposited guides pinned. Use
`ethos enable --scope project --refresh` to update them and reconcile Claude agent definitions.
Use `ethos enable --agents-only` to reconcile those definitions without
changing the guides, hooks, grants, or enablement marker.
Steps, in order:

1. **Resolve the repo root** (`resolve.FindRepoRoot`). Not in a work tree
   → exit 2 with `ethos: enable: not in a git repository`.
2. **Guard the gitlink case.** If `.punt-labs/ethos` is a gitlink
   (mode `160000` / a submodule), the vendored zone is unwritable —
   `enable` **errors** with a vendor-first remedy (`ethos-e29s`) rather
   than silently writing nothing (operator-ratified). This is a
   punt-labs-internal condition, not an end-user state: org repos have their
   `.punt-labs/ethos` submodule manually converted to an inline directory
   **before** the enable rollout reaches them (`ethos-e29s`), so the
   conversion is the migration plan and `enable`'s error is only the
   backstop for a repo that slipped through.
3. **Deposit the vendored zone** from the embedded manifest, PLD-9 semantics:
   write `.punt-labs/ethos/CLAUDE.md` and `.punt-labs/ethos/.vendored-manifest`
   wholesale; apply old-manifest-minus-new removal; **collision-error** on
   any new-manifest path outside the previous manifest (bootstrap: on the
   first manifest-aware run with no previous manifest, treat the new
   manifest's own paths as the previous set, but a collision with a
   Config-zone path errors unconditionally, PLD-9 bootstrap).
4. **Write the marker** `.punt-labs/ethos/enabled` (§2.7). A zero-byte
   file is sufficient; the standard defines presence, not content.
   **Marker-last invariant (NIT-3):** the marker is always written **after**
   the vendored deposit (step 3) completes successfully, so a marker present
   implies a complete deposit — no reader ever observes the `enabled` signal
   with a half-written or missing guide. The import line and hooks (steps
   5–6) follow the marker; a crash between them leaves the marker present
   with the import/hooks absent, which the idempotent re-`enable` and the
   §2.11 "import present iff enabled" audit both converge.
5. **Add the import line** via `internal/claudemd`: append the canonical
   `@.punt-labs/ethos/CLAUDE.md` to `<repo>/CLAUDE.md` if absent, under the
   full §2.4 write contract (below). Never twice.
6. **Chain the git hooks** via `internal/githook`: chain the DES-058 seal
   section into `pre-commit` and the DES-054 trailer section into
   `commit-msg`, carrying all v4.1.1 protections (below). Both embedded
   scripts carry the §2.7 marker gate (see "The §2.7 marker gate" below).

After the import line, `enable` adds ethos's permission rules to
`.claude/settings.json`
(see "`.claude/settings.json` (§2.8)"). Exit 0 on success or clean
re-run. `--json` emits the per-step result.

#### The §2.4 import-line write contract (ported from vox `GlobalClaudeImports`)

`internal/claudemd` implements every clause of §2.4. The vox reference
(`claude_md.py`) already satisfies atomic / symlink / byte-preserving /
deterministic; the port adds the exclusive lock and the code-block scan.

- **Canonical string.** Exactly `@.punt-labs/ethos/CLAUDE.md` — forward
  slashes, no `./`, no trailing slash, no surrounding whitespace, one
  physical line. This is what `enable` writes, `disable` matches, and
  `punt repo audit` greps; it must be byte-identical across all 15 CLIs (§2.4).
- **Terminator-insensitive idempotent match.** Presence is decided by
  comparing the canonical line against each host line **net of its
  terminator** (strip trailing `\r`, `\n`, `\r\n` before comparing), so a
  CRLF host does not carry a spurious `\r` that defeats a byte-exact
  compare. `enable` appends only if absent; `disable` removes every match
  (collapsing an accidental duplicate to zero) (§2.4).
- **Code-block exclusion.** Both the presence scan and the removal ignore
  a matching line inside a fenced block (odd count of preceding fence
  delimiters — three or more backticks or tildes, optional info string,
  run need not span the line) or an indented block (line begins with a tab
  or ≥4 spaces). The canonical line is always written at column 0 with no
  info string, so it is top-level by construction (§2.4).
- **Exclusive lock.** Hold `flock` on the mandated sibling lock,
  `.<host-file-name>.punt-import.lock` in the host file's own directory
  (`.CLAUDE.md.punt-import.lock`, named from the path as written, never from a
  link's target), opened with `O_NOFOLLOW` on Unix, for the whole
  read-modify-write. Enable keeps the lock out of `git status` through the
  baseline `.gitignore` rules or the clone's `.git/info/exclude`. On Windows
  the lock is held with `LockFileEx` and the open refuses a lock that is a
  link. Atomic rename prevents a torn file; the
  lock prevents the lost-update race two parallel `enable` runs would
  otherwise hit (§2.4, and §2.8 for the shared-file rule that also covers
  `settings.json`).
- **Atomic, byte-preserving, host-EOL append.** Write a temp file in the
  target's own directory, then rename over the target; never
  truncate-in-place. Every byte outside the single import line is
  identical before and after across LF/CRLF/lone-CR (read and write with
  no newline translation). If the host does not end in a newline, add one
  before appending so the import is never glued to the user's last line.
  The appended line uses the host's existing EOL convention so it stays
  terminator-insensitively matchable on re-run (§2.4).
- **Symlink-resolving, mode-preserving.** If the target is a symlink
  (dotfile managers), write the real target and keep the link. Preserve an
  existing file's mode; a new file gets `0644` (§2.4).

#### The git-hook chaining contract (ported from `install.sh`)

`internal/githook.Chain` ports `install_hook` (`install.sh:73–155`) and
its helpers into Go, carrying **all** v4.1.1 protections. Nothing is
dropped in the port:

- **Marker sections.** Fresh install writes a shebang plus a
  `# --- BEGIN <tag> ---` … `# --- END <tag> ---` section (`emit_section`,
  `write_marker_form`). Tags: `ETHOS DES-058 SEAL` (pre-commit),
  `ETHOS DES-054 TRAILER` (commit-msg).
- **Idempotent upgrade.** Our section present → strip and re-append in
  place.
- **Positional line-2 wholly-ours ID.** A pre-marker standalone is
  positively identified by its header IDENT on **line 2** (not anywhere),
  which distinguishes our standalone from a `cat hook.sh >> hook` hybrid
  whose host content pushes our header mid-file. Standalone → replace with
  the marker form; hybrid → fall through to chain, preserving the host
  (`install.sh:98–109`).
- **Non-shell host skip-and-warn.** Chain only into a shell-family host
  (`sh`/`bash`/`dash`/`ksh`/`zsh`/`mksh`/`ash`, or no shebang — git runs
  it via `sh`). A Python/Node/binary host is left untouched with a
  warning; doctor then FAILs on the missing seal, the correct signal
  (`install.sh:116–119`).
- **Unterminated-marker abort.** A BEGIN with no matching END
  (hand-truncated) aborts rather than letting the strip pass delete
  everything after BEGIN (`install.sh:124–126`).
- **Symlink target resolve.** Operate on a symlinked hook's target so `mv`
  does not flatten the link; an unresolvable target aborts
  (`install.sh:79–88`).
- **mktemp-fail-loud.** A temp-file failure next to the target fails the
  install with a named error, never a silent skip (`install.sh:49–50, 128`).
- **Host-status preservation.** The appended section runs after the host's
  content falls through and preserves the host's fall-through exit status;
  the embedded `pre-commit.sh` / `commit-msg.sh` already capture `$?` and
  return it on passthrough. An unconditional trailing `exit`/`exec` on the
  host's last effective line (past trailing comments) bypasses the section
  and is warned (`install.sh:140–148`).
- **hooksPath / worktree resolution parity with doctor.** The hooks
  directory is git's own answer — `git rev-parse --git-path hooks` — which
  resolves a worktree's common dir and honors `core.hooksPath`, warning
  when that points inside the work tree (tracked file dirtied) or outside
  the repo (shared across repos) (`install.sh:173–190`). This is the same
  resolver `doctor.gitHooksDir` uses (`doctor.go:270–296`); the port makes
  it one shared function, so installer, `enable`, and `doctor` cannot drift.
  **The unified resolver keeps doctor's manual fallback, not install.sh's
  git-required form (REC-2).** `install.sh:174` returns empty when `git` is
  not on `PATH`; `doctor.go:274–295` falls back to reading `.git` /
  `commondir` by hand and still resolves a worktree's common `hooks`. The
  shared function keeps the manual fallback, so `enable` resolves the hooks
  directory in a git-less environment where doctor already succeeds —
  adopting the git-required form would regress that.

**Lexical-scanner scope is frozen (ethos-kcbv).** The shell text scan that
finds the host's last effective line, strips inline comments, and detects a
seal invocation (`doctor.go`'s `stripInlineComment` / `sealInvocation`,
shared by the chainer) is a *lexical* recognizer, not a shell parser. Its
recognized scope is **frozen** at the corners it handles today — fenced
here-docs, comment fences, and arithmetic-expansion spans; any shell corner
outside that frozen set (nested command substitution, exotic quoting) is
handled by **refuse-on-ambiguity**: the scan does not guess, it declines to
classify and the surrounding logic takes the safe branch (skip-and-warn on
chaining, FAIL on the doctor seal check). The two exits from that
conservatism are the **fingerprint guard** — chaining only into a hook
positively identified as ours (line-2 IDENT) or an unambiguous shell host —
and **execution-based verification** — doctor confirms the seal is present
*and reachable in a shell hook*, not merely that the text matches. Freezing
the lexical scope rather than growing it keeps a hand-rolled recognizer from
drifting toward a half-parser that is wrong in new ways.

#### The embedded hooks are thin shims (DES-083)

The sections chained into `pre-commit` and `commit-msg` carry no policy. After
the gate below they run `ethos hook pre-commit` and `ethos hook commit-msg
<message-file>`, which hold the seal and trailer decisions, so a release changes
commit-time behaviour without rewriting any installed section. Both shims exit 2
when the binary fails. An enabled repo whose binary predates those subcommands
blocks every commit and the shim names the remedy (`upgrade ethos: make
install`); `doctor` reports it on the "Hook binary" row. A section copied before
the shim still works with a new binary and is rewritten to the shim by the next
refresh. See `docs/design-hook-shim.md`.

#### The §2.7 marker gate in the embedded hook scripts

Per §2.7, "hook shell gates test the marker, not the directory." Both
embedded scripts — `plugin/hooks/pre-commit.sh` and `plugin/hooks/commit-msg.sh` — gain
the normative gate as their first executable step, immediately after the
`$?` capture that preserves the host's fall-through status:

```sh
_host_status=$?
REPO_ROOT=$(git rev-parse --show-toplevel 2>/dev/null) || exit "$_host_status"
P="$REPO_ROOT/.punt-labs"
[ -f "$P/ethos/opt-out" ] && exit "$_host_status"
[ -f "$P/local/ethos/disabled" ] && exit "$_host_status"
[ -f "$P/ethos/enabled" ] || [ -f "$P/local/ethos/enabled" ] || exit "$_host_status"
```

`REPO_ROOT` is resolved **inside the hook** via `git rev-parse
--show-toplevel` (worktree-safe: a worktree resolves to its own work-tree
root, and the marker lives in that root's `.punt-labs/ethos/`), not
baked in at install time. When off → exit with the captured host
status (`$?`), never a bare `exit 0`, so chaining after a host hook that
signals failure by fall-through is preserved even when ethos is dormant.
The gate sits before the `ethos` binary is ever resolved or invoked, so a
dormant repo does no ethos work at commit time.

This gate collides with the v4.1.1 convergence case (repos with hooks
chained but no marker); the migration section resolves it — those repos are
converged by hand at rollout, and doctor's gated-but-unenabled WARN flags
any straggler until it is.

### `ethos disable --scope project`

Run from inside a repo. Non-destructive (§2.9). Steps:

Add `--opt-out` to write the shared `.punt-labs/ethos/opt-out` marker and
remove shared enablement. This overrides even existing personal enablement.
Use `ethos enable --scope project --clear-opt-out` to clear the opt-out and
enable in the same transaction. Commit changes to shared markers to share
them with other checkouts.

If `.punt-labs/ethos` is a legacy submodule, the parent repository cannot
commit a marker inside it. Project disable with `--opt-out` exits without
changing the checkout. To inline an initialized submodule, start with
`git rm --cached -- .punt-labs/ethos`, which removes the gitlink from the
index without deleting the working files. Preserve the nested `.git`
metadata outside the checkout, remove the corresponding `.gitmodules`
entry, and stage the team files as ordinary files in the parent repository.
Then retry project disable with `--opt-out`. Ordinary disable is unchanged.

1. **Refuse if a sibling worktree is still enabled (rop REC-3).** Before
   unchaining, enumerate sibling worktrees (`git worktree list`). The git
   hooks directory is shared across all worktrees of a repo (§2.4 resolver:
   `git rev-parse --git-path hooks` resolves to the common dir), so
   unchaining here removes the seal hook for **every** worktree. If any
   sibling checkout carries `.punt-labs/ethos/enabled`, `disable` **refuses**
   with a message naming those worktrees; `--force` overrides and unchains
   anyway. A repo with no sibling worktrees, or none enabled, proceeds
   without prompting.
2. **Remove the import line** from `<repo>/CLAUDE.md` via `internal/claudemd`
   — remove every terminator-insensitive match, code-block-excluded, under
   the same write contract (§2.9 step 1).
3. **Delete the marker** `.punt-labs/ethos/enabled` (§2.9 step 2).
4. **Unchain the git hooks** via `internal/githook.Unchain`: strip our
   `ETHOS DES-058 SEAL` and `ETHOS DES-054 TRAILER` marker sections,
   preserving all host content. If stripping leaves a hook that is only our
   standalone (shebang + our section, nothing else), remove the file; if it
   leaves host content, keep the reduced host hook (§2.9 step 3). This is
   the inverse of `Chain` and is new — `install.sh` only ever appends.
5. **Leave the rest of `.punt-labs/ethos/` dormant** — the vendored guide,
   the manifest, and all Config/seal data stay on disk (§2.9). `--purge` is
   out of scope for this design; if added later it deletes only the
   Vendored and Marker zones, never Config or seal data.

Exit 0 on success or clean re-run (already-disabled is a no-op).

**No final seal — pending live lines are stranded, not deleted
(operator-ratified).** `disable` means the user is done with ethos in this
repo; it strips immediately and does **not** run a final `ethos audit
seal`. Any live lines past the sealed watermark stay in the gitignored
local zone (`.punt-labs/local/ethos/`) — stranded, but never deleted (the
local zone is untouched, §2.9). If the repo is later re-enabled, the next
commit's seal picks them up automatically: the seal already unions the live
tail past the sealed watermark (DES-058 `read_audit`: `tail = [line in
live : ts(line) > watermark]`), so a re-enabled repo seals the strand with
no special recovery. `disable` prints a **one-line informational** notice
when unsealed live lines exist ("N unsealed audit lines remain in the local
zone; re-enable to seal them") — informational, never blocking. This
overrules the round-1 seal-first proposal: stranding-not-sealing matches
"the user is done," and the union-at-read makes the strand recoverable
without an off-switch violation, since no *new* lines are produced once
the session ends.

### The vendored user guide (§2.5)

`enable` deposits `.punt-labs/ethos/CLAUDE.md` — ethos's **agent-facing**
manual, "how an agent drives ethos, not how to develop ethos itself"
(§2.5, vox's opening-line precedent). It is **static content shipped with
the binary** (`go:embed` in `internal/enable`), the same guide everywhere,
no per-repo rendering. It is **not** this repo's developer `CLAUDE.md` and
**not** a reference dump. Imports stay shallow — no deep `@`-chains from
the guide (§2.5).

Proposed content outline, sourced from `README.md` and `docs/agent-guide.md` usage
material (agent-facing, condensed):

```text
# Ethos

How an agent drives ethos — not how to develop ethos itself.

## Who am I
- `ethos whoami` / `ethos session iam <persona>` — resolve and declare identity
- Session hooks inject your persona; restart Claude Code to regenerate
  `.claude/agents/<handle>.md` after a team change

## Delegation (missions)
- `ethos mission dispatch --worker <h> --evaluator <h> --write-set … --criteria …`
- `ethos mission show|log|results <id>`; `ethos mission close <id>`
- `ethos pipeline list`, `pick`, `show <name>`, `start <name>`
- Commit-per-step; write-set is enforced at runtime

## Audit
- `ethos audit show --delegation <id>` — reconstruct a delegation's trail
- `ethos audit seal` runs at pre-commit; sealed chunks travel with the work
- A corrupt chunk is salvaged by the next ethos run (decodable lines are redacted into a replacement chunk, raw bytes deleted, digests logged); no command is needed

## Session
- `ethos session` — current roster; stale sessions are cleared automatically

## Gotchas
- Never run `make install` from inside Claude Code (running binary)
- Agent types are discovered at SessionStart — restart after adding one
- `ethos doctor` checks seal-hook presence only when ethos is enabled
  here, but its hook currency checks run unconditionally, on dormant
  repos too
```

Final prose is a follow-up implementation task; this outline fixes scope
and sourcing.

## Three-state model and what doctor reports

The following describes doctor checks for the shared Git integration.
Effective enablement is reported separately and accounts for personal
markers and project opt-out, as described above.

| State | `enabled` marker | Hook chained | Import line | `doctor` seal check |
|-------|------------------|--------------|-------------|---------------------|
| Enabled | present | yes | present | FAIL if seal hook missing/inactive |
| Dormant (disabled) | absent | no | absent | PASS (not enabled here) |
| Absent | absent | no | absent | PASS (not enabled here) |
| Gated-but-unenabled (transient) | absent | yes | absent | WARN (see below) |

**Required doctor change (conformance).** `CheckSealHook`
(`doctor.go:140`) currently FAILs any repo whose pre-commit hook lacks an
active seal call, including never-enabled repos. §2.11 requires the check
to key on the marker: FAIL only when `.punt-labs/ethos/enabled` is present
and the seal is missing/inactive; PASS (with "not enabled here") when the
marker is absent and no ethos hook is chained. Without this, every dormant
or unadopted repo fails doctor forever — the exact false-positive §2.7's
three-state model exists to prevent.

**Gated-but-unenabled: doctor WARNs.** A fourth state is reachable only
transiently — the seal hook is chained but the marker is absent. It occurs
mid-migration (a v4.1.1 interim repo not yet converged by hand) or after
manual surgery (someone deleted the marker but left the hook, or a partial
`disable`). In this state the gate makes the chained hook a no-op — it exits
at the marker check and never seals — so a green PASS would hide a hook that
is present but inert, while a FAIL would over-report a repo that is simply
awaiting convergence. `doctor` therefore **WARNs**: "seal hook chained but
ethos not enabled here — run `ethos enable` to converge, or remove the stale
hook." This WARN is the tooth that catches any repo the manual rollout
misses.

**Residual window, closed manually at rollout.** A v4.1.1-interim repo that
has the hooks chained but no marker never seals once the gate lands. The
window is closed **by hand at rollout** (see Migration): the leader runs
`ethos enable` in each known interim checkout, which writes the marker.
This is **acceptable** regardless: no session means no new audit lines are
produced, so a chained-but-gated repo sitting idle has nothing to seal — the
seal only ever had work when a session was active. The only lines at risk
are those a *prior* session left unsealed in the local zone before the gate
landed; those seal on the next commit after the repo is enabled (the seal
unions the live tail past the watermark, DES-058), and are also covered by
the SessionEnd courtesy flush (DES-058).

## Machine installation

`install.sh` installs the binary and plugin and seeds machine starter
content. It does not enable the invoking checkout or chain Git hooks.
Run `ethos enable` yourself to opt in. Updated project Git shims preserve
the host hook status even after the Ethos binary is removed, warning in
enabled checkouts that the seal or trailers were skipped. Older shims may
still block Git: refresh them with `ethos enable --scope project` before
uninstalling, or remove them with `ethos disable --scope project`.

## `enable` versus `init` and `setup`

§2.13: `enable`/`disable` toggle guidance + hooks; `init` creates and
populates the tool's repo config. Ethos's config-writer is `ethos setup`
(`cmd/ethos/setup.go`) — it writes identities, `.punt-labs/ethos.yaml`, the
active bundle, and agent files. `setup` and `enable` stay **distinct
roles**:

- `setup` populates Config-zone data (identities, bundle, `ethos.yaml`).
- `enable` deposits the Vendored zone, the marker, the import line, and the
  hooks.

The two stay **fully separate — neither calls the other**
(operator-ratified). `setup` does not call `enable`, and `enable` does not
call `setup`. Instead `enable` ends by printing a **next-step hint when repo
config is absent** (no `.punt-labs/ethos.yaml` / identities): "run `ethos
setup` to configure identities." The user runs the two verbs in whatever
order they choose; `enable` never writes identity config, and `disable`
never removes it. The repo config file is **no longer** an enabled signal —
the marker is.

## `punt repo audit` checks ethos must satisfy (acceptance criteria)

From §2.11 (and punt-labs-dir PLD-11, keyed by the marker):

- **AC1 — import present iff enabled.** For a repo with
  `.punt-labs/ethos/enabled`, `<repo>/CLAUDE.md` contains exactly one
  `@.punt-labs/ethos/CLAUDE.md` line; with the marker absent, the line is
  absent (§2.11).
- **AC2 — no orphan import.** No `@.punt-labs/ethos/CLAUDE.md` line without
  the corresponding `.punt-labs/ethos/CLAUDE.md` file (§2.11).
- **AC3 — no stale enabled tool.** An enabled ethos is on `PATH` /
  installed (§2.11).
- **AC4 — no duplicate import.** The line appears at most once (§2.11).
- **AC5 — no legacy markers.** No `<!-- punt:begin … -->` managed sections
  in any user-owned `CLAUDE.md` (§2.11). Ethos never wrote these; nothing
  to strip.
- **AC6 — well-formed line.** The line is the exact canonical string,
  top-level, no trailing whitespace (§2.11).
- **AC7 — zone carve-out holds (punt-labs-dir PLD-11).** The vendored-zone
  manifest write never clobbers a Config-zone or seal path; the gitignore
  probes pass for `.punt-labs/ethos/local/x`, `foo.local`,
  `config.local.yaml` (ignored) and `CLAUDE.md`, `config.yaml`,
  `locales/en.yaml` (tracked).

## `.claude/settings.json` (§2.8)

Running `ethos enable` is the user's consent to use ethos in this repo
(punt-kit `permissions.md` §6). It adds `Bash(ethos:*)`,
`mcp__plugin_ethos_self__*`, and `Skill(ethos:*)` to `permissions.allow`.
It does not add any `permissions.ask` rules. It removes the exact ask rules
shipped by older Ethos versions, which overrode these allows, and leaves
unrelated asks and all denies alone. It writes no `env` block; the
SessionStart hook exports `GIT_OPTIONAL_LOCKS=0` for the session instead
(DES-086). `disable` removes exactly the current allow and retired ask values,
and also removes `env.GIT_OPTIONAL_LOCKS` when its value is still `"0"`, the
entry older versions wrote (dropping an empty `env` object); any other value
(such as `"1"`) is preserved.
`~/.claude/settings.json` is never edited, and no `ethos-dev` rule is granted:
the dev plugin only exists in a maintainer's checkout.

`internal/claudesettings` owns the write:

- **Sibling lock.** Every read-modify-write holds
  `.claude/.settings.json.punt-import.lock` (`.settings.local.json…` for
  personal scope), the lock every punt tool takes for that file, opened with
  `O_NOFOLLOW` on Unix. Enable keeps it out of `git status` through the baseline
  `.gitignore` rules or `.git/info/exclude`. On Windows the lock is held with
  `LockFileEx` and the open refuses a lock that is a link.
- **Atomic, order-preserving.** Staged in the shared-local temp dir, synced,
  then renamed over the file. Every other key and permission entry keeps its
  value and position.
- **Refusals.** A malformed or non-UTF-8 file, a non-list `allow` or `ask`, a
  symlinked `settings.json` or `.claude/`, and a repo rooted at `$HOME` are
  refused and left untouched; `enable` then fails before the hooks are
  chained.
- **No-op disable.** A repo with no settings file is left without one.

## Migration (§2.12)

Forward integration, no compat shim (PL-PP-1). Ethos never shipped a
legacy `~/.claude/CLAUDE.md` marker block or a repo-root sentinel, so there
is nothing to retire — the migration is pure convergence:

- **Repos enabled by the v4.1.1 interim** have the seal + trailer hooks
  chained but **no marker and no import line** (the installer never wrote
  them). The first `ethos enable` run converges such a repo: it deposits
  the guide, writes the marker, adds the import line, and re-chains the
  hooks idempotently (the existing marker sections are stripped and
  re-appended in place, `install.sh:96–97` semantics, ported). No hook
  content is lost; the run is safe to repeat.
- **Interim repos are converged by hand at rollout (operator-ratified).**
  There is **no** SessionStart auto-migration. The nine known workspace
  checkouts carrying v4.1.1-interim hooks are converged manually: the leader
  runs `ethos enable` in each and commits, which deposits the vendored zone,
  writes the marker, adds the import line, and re-chains the hooks
  idempotently. Two backstops catch anything the manual pass misses:
  doctor's gated-but-unenabled **WARN** (above) flags a straggler, and
  `install.sh`'s delegation to `ethos enable` converges anyone who
  reinstalls. This keeps the migration an explicit, reviewable operator
  action rather than a silent hook side effect.
- **No legacy sentinel to retire.** Ethos never used `.biff`/`.quarry.toml`
  style presence dotfiles; the `enabled` marker is new, not a replacement.
- **User-scope closure (§2.6).** Ethos is **repo-scoped only**: its guidance
  is per-repo (team identities, missions, the audit trail all live in a
  repo), so it registers no `@~/.punt-labs/ethos/CLAUDE.md` user-scope import
  and ships no `~/.claude/CLAUDE.md` line. §2.6's mandatory-and-symmetric
  user-scope install/teardown therefore **does not apply** — there is no
  user-scope line to add at `install` or remove at `uninstall`. This closes
  the §2.6 obligation affirmatively rather than leaving it open.
- **Ordering dependency.** The gitlink → inline-vendored registry
  migration (`ethos-e29s`, punt-labs-dir PLD-12) must precede
  reliance on `enable` in consuming repos — you cannot deposit the guide
  into a submodule (Ratified decisions #1). The `.punt-labs/ethos.yaml` →
  `config.yaml` move (punt-labs-dir PLD-10) is sequenced behind the same
  de-gitlink and is **not** enable's job — it is a separate config-zone
  migration.

## Rejected alternatives

- **Hooks-only `enable` verb** (the leader's rejected first bead). A verb
  that only chains git hooks and skips the guide, marker, and import line
  fails §2.3 items 1–3 and §2.7. The marker is the load-bearing signal for
  `punt repo audit` and the hook gates; without it there is no three-state
  model. Rejected.
- **`install.sh`-owned per-repo enablement** (the v4.1.1 arrangement). A
  machine-scoped installer reaching into a specific repo's hooks conflates
  `install` (machine) with `enable` (repo) — §2.13's exact anti-pattern. It
  also cannot write a marker or import line without duplicating the whole
  enable path in shell. Rejected; this design deletes it.
- **Managed CLAUDE.md sections.** A `<!-- ethos:begin -->` … `end` block
  inside the user's `CLAUDE.md`, merged on enable. §2.1 forbids tooling
  from owning any bytes inside the user's `CLAUDE.md` beyond a single
  `@`-import line; composition happens at read time via the import, never a
  managed section. Rejected.
- **One combined `internal/enable` package.** Folding the import-line
  writer and the hook-chainer into one package couples two independent
  failure surfaces and blocks sharing the hooks resolver with `doctor`.
  Rejected in favor of three single-responsibility packages.
- **Keeping the shell hook-chaining in `install.sh` alongside the Go port.**
  Two copies of marker-section logic drift; the v4.1.1 `ethos-2ol1` bug is
  the precedent. Rejected (see `install.sh` delegation).

## Test strategy

### `internal/claudemd` (§2.4 writer)

Table-driven, one host fixture per edge case; assert byte-exact output.

- **EOL preservation.** LF, CRLF, lone-CR hosts: the appended line matches
  the host EOL; every other byte is unchanged.
- **No trailing newline.** Host ending mid-line gets one newline inserted
  before the append; the import is never glued to the last line.
- **Idempotent match, terminator-insensitive.** A CRLF host already
  carrying the line (with `\r`) is detected — no duplicate appended.
- **Code-block false positives.** The canonical line inside a fenced block
  (backtick and tilde, with and without info string) and inside an
  indented block is **not** matched — `enable` still appends a top-level
  line, `disable` does **not** remove the code-block line.
- **Duplicate collapse.** Two top-level copies → `disable` removes both.
- **Symlink.** A symlinked host is written through to its target; the link
  survives.
- **Mode.** Existing mode preserved; new file `0644`.
- **Lock contention.** Two concurrent `register` calls (goroutines) both
  observe the lock; no lost update — the final file has exactly one line.

### `internal/githook` (chaining)

Port the `.tmp/test-hook-chain.sh` scenario suite into Go table tests:

- Empty slot → standalone marker form written, executable.
- Our section present → stripped and re-appended (idempotent upgrade).
- Our pre-marker standalone (IDENT on line 2) → replaced with marker form.
- Hybrid (host content, then our script) → chained, host preserved.
- Foreign shell host → chained after host; host fall-through status
  preserved.
- Non-shell host (Python/Node shebang) → skipped with warning, untouched.
- BEGIN with no END → abort, host untouched.
- Symlinked hook → target updated, link intact; unresolvable target →
  abort.
- Unconditional trailing `exit`/`exec` → chained but warned; `exec 3>&1`
  fd-redirection → not warned.
- **`Unchain` round-trip** (new): `Chain` then `Unchain` restores the host
  byte-for-byte; unchaining a standalone removes the file; unchaining a
  chained host leaves the reduced host.
- **hooksPath/worktree parity.** Resolver agrees with `doctor` on a
  worktree (common `.git/hooks`, not the dead per-worktree dir) and a
  `core.hooksPath` repo.

### `internal/enable` (orchestration) and CLI

- **enable/disable round-trip.** `enable` then `disable` on a clean repo:
  marker gone, import line gone, hook sections stripped, vendored guide
  still on disk (dormant). Re-`enable` restores all four.
- **Zone carve-out.** `enable` on a repo with populated `identities/`,
  `teams/`, `sessions/<date>-<sid>/audit-*.jsonl` leaves every one of them
  byte-identical; the manifest write collision-errors if a manifest path
  ever names a Config/seal path.
- **Idempotent re-enable (upgrade).** Two `enable` runs: one import line,
  one marker, hooks re-chained in place, no duplicate sections.
- **v4.1.1 interim convergence.** A repo with chained hooks but no
  marker/import → a manual `enable` adds the marker and import, re-chains
  hooks, loses no host content.
- **Marker gate in the embedded hooks.** With the marker absent the chained
  `pre-commit` exits at the gate and never invokes `ethos audit seal`
  (verify the binary is not called); with the marker present it seals. The
  gate exits with the captured host status, not a bare `exit 0`, so a
  chained host's failing fall-through still blocks the commit when ethos is
  dormant.
- **Marker-last invariant.** A crash injected between the vendored deposit
  and the marker write leaves no marker (deposit may be partial); the marker
  never appears before a complete deposit.
- **Strand-on-disable.** `disable` on a repo with unsealed live lines strips
  without sealing; the local-zone lines survive; a subsequent re-`enable`
  plus commit seals them (they reappear in the live tail past the
  watermark). `disable` prints the informational unsealed-lines notice and
  exits 0 (non-blocking).
- **Worktree refuse.** `disable` in a worktree whose sibling checkout still
  carries `.punt-labs/ethos/enabled` refuses and names the sibling; `--force`
  overrides and unchains; no sibling enabled → proceeds without prompting.
- **setup separation.** `enable` in a repo with no `.punt-labs/ethos.yaml`
  prints the "run `ethos setup`" hint; `enable` writes no identity config;
  `setup` does not enable.
- **doctor states.** `CheckSealHook` PASSes a repo with no marker and no
  chained hook; FAILs a repo with the marker but no active seal; WARNs a
  repo with the seal chained but the marker absent (gated-but-unenabled).
- **gitlink guard.** `enable` in a repo where `.punt-labs/ethos` is a
  gitlink errors with the vendor-first remedy.
- **not-in-a-repo.** `enable` outside a work tree exits 2 with a clear
  message.

### Dogfood (CLAUDE.md requirement)

Build the binary, run `ethos enable` in a scratch clone, inspect the four
artifacts, run a commit to confirm the seal fires, run `ethos disable`,
confirm the tree is clean and the guide is dormant. `make check` passing is
necessary but not sufficient.

## Ratified decisions

Every round-1/round-2 open question has an operator ruling; this is the
final design state implementation builds against. No open questions remain.

1. **Gitlink-mounted repos → ERROR** with the vendor-first remedy
   (`ethos-e29s`). A punt-labs-internal condition, not an end-user state:
   the submodule is manually converted to an inline directory before
   rollout; `enable`'s error is the backstop, not the migration plan. Folded
   into `enable` step 2.
2. **`disable` strands, does not seal.** Operator overruled seal-first.
   `disable` strips immediately; pending live lines stay in the gitignored
   local zone (never deleted) and seal on a later re-enable via the seal's
   live-tail union. `disable` prints a one-line informational unsealed-lines
   notice (non-blocking). Folded into the disable spec.
3. **`setup` and `enable` stay fully separate.** Operator overruled
   setup-calls-enable. Neither calls the other; `enable` prints a "run
   `ethos setup`" hint when repo config is absent. Folded into the §2.13
   section.
4. **`--purge` deferred.** Out of scope; a follow-up would delete only the
   Vendored and Marker zones, never Config or seal data. Closed.
5. **Migration is manual.** Operator ratified hand-convergence; the
   SessionStart auto-migration is removed. Interim repos are enabled by hand
   at rollout; doctor's WARN and `install.sh` delegation catch stragglers.
   Folded into the migration and three-state sections.
6. **Worktree disable → refuse + `--force`.** `disable` refuses when a
   sibling worktree is still enabled (shared hooks dir), naming those
   worktrees; `--force` overrides. Folded into disable step 1.
7. **settings.json plumbing dropped** (REC-1): no write path until a
   concrete entry exists. Superseded once ethos's allow rules became that
   entry (see "`.claude/settings.json` (§2.8)").
8. **Marker-last invariant** (NIT-3): the marker is written after the
   vendored deposit completes, so a marker present implies a complete
   deposit. Folded into `enable` step 4.
