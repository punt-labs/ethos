package audit

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/punt-labs/ethos/v4/internal/gitenv"
	"github.com/punt-labs/ethos/v4/internal/layout"
)

type PublicationCandidate struct {
	path string
	sum  [sha256.Size]byte
}

func NewPublicationCandidate(path string, verified []byte) PublicationCandidate {
	return PublicationCandidate{path: path, sum: sha256.Sum256(verified)}
}

// IndexTx is one transaction on the checkout's actual index, taken the way git
// takes it: index.lock is created with O_EXCL and never waited for, the index
// is copied to a private candidate, every check and change runs against the
// candidate (Env), and Commit renames the candidate over the index while the
// lock is still held. A transaction that is not committed leaves the index as
// it was. Nothing is done until the first Env or Commit that needs git, so a
// run with nothing to publish takes no lock.
//
// The lock is the same in every mode: "<index>.lock" for whatever index
// GIT_INDEX_FILE names, or the default one. A plain `git commit` does not hold
// the ordinary lock while pre-commit runs, so the check and the stage are one
// transaction here. `git commit -a`, `-i` and `<paths>` run pre-commit with
// GIT_INDEX_FILE naming git's own lock (.git/index.lock or a next-index file);
// the transaction then locks "<that file>.lock", a name git never uses, works
// on a candidate, and renames it over that file only on Commit, so a rejected
// stage leaves the file as git wrote it (TestPreCommitHookDoesNotHoldTheIndexLock
// records both; TestSealLeavesTheIndexUnchangedWhenVerificationFails the
// rejection).
//
// The transaction only adds. It stages new files at paths that neither the
// index nor HEAD holds, and changes no existing entry; the caller enforces that
// before it commits.
//
// The candidate is "<index>.ethos-candidate-*.ethos-tmp", created beside the index with
// O_EXCL, as git creates its own lock and temp files, so the rename never
// crosses devices. Close removes it on every path.
type IndexTx struct {
	p        layout.Policy
	checkout string
	index    string
	lock     string
	cand     string
	env      []string
	started  bool
	warnings []string
}

// BeginIndexTx returns a transaction on the index of the checkout of p. It
// locks the index GIT_INDEX_FILE names, however that file is named.
func BeginIndexTx(p layout.Policy) *IndexTx {
	return &IndexTx{p: p, checkout: filepath.Dir(filepath.Dir(p.CheckoutRecordRoot()))}
}

// Checkout is the directory git runs in.
func (t *IndexTx) Checkout() string { return t.checkout }

// Env is the git environment that targets the candidate index. The first call
// takes the lock, so it fails when another process holds it.
func (t *IndexTx) Env() ([]string, error) {
	if err := t.start(); err != nil {
		return nil, err
	}
	return t.env, nil
}

// closeLock closes the lock file; tests replace it to fail the close.
var closeLock = func(f *os.File) error { return f.Close() }

func (t *IndexTx) start() error {
	if t.started {
		return nil
	}
	env, err := gitenv.ActualIndexEnv()
	if err != nil {
		return err
	}
	// git rev-parse --git-path index follows GIT_INDEX_FILE, so this is the
	// index the caller is committing, whatever it is called.
	out, err := gitenv.Run(gitenv.Spec{Git: "git", Dir: t.checkout, Env: env, Args: []string{"rev-parse", "--git-path", "index"}})
	if err != nil {
		return err
	}
	index, err := gitenv.IndexPathOutput(out)
	if err != nil {
		return fmt.Errorf("reading publication index path: %w", err)
	}
	if !filepath.IsAbs(index) {
		index = filepath.Join(t.checkout, index)
	}
	lock, err := os.OpenFile(index+".lock", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return fmt.Errorf("taking publication index lock: %w: another git process holds %s; the audit copies were not staged, the local archive is retained and the index is unchanged", gitenv.ErrIndexBusy, index+".lock")
		}
		return fmt.Errorf("taking publication index lock: %w", err)
	}
	t.lock = lock.Name()
	if err := closeLock(lock); err != nil {
		// The lock is released here, once: the deferred Close must not remove it a
		// second time, when it may be another git process's lock.
		path := t.lock
		t.lock = ""
		if rmErr := os.Remove(path); rmErr != nil {
			return fmt.Errorf("closing publication index lock: %w (removing %s also failed: %v)", err, path, rmErr)
		}
		return fmt.Errorf("closing publication index lock: %w", err)
	}
	t.index = index
	t.started = true
	fail := func(err error) error {
		t.Close()
		return err
	}
	data, err := os.ReadFile(index)
	missing := errors.Is(err, os.ErrNotExist)
	if err != nil && !missing {
		return fail(err)
	}
	if !missing && len(data) == 0 {
		return fail(fmt.Errorf("audit publication: actual index %s is empty or corrupt, so ethos did not publish (actual index unchanged)", index))
	}
	// The candidate sits beside the index, as git puts its own lock and temp
	// files, so the rename over the index cannot cross devices.
	candidate, err := os.CreateTemp(filepath.Dir(index), layout.IndexCandidatePattern(filepath.Base(index)))
	if err != nil {
		return fail(fmt.Errorf("creating audit publication candidate beside %s: %w", index, err))
	}
	t.cand = candidate.Name()
	if len(data) > 0 {
		if _, err := candidate.Write(data); err != nil {
			candidate.Close()
			return fail(err)
		}
	}
	if err := candidate.Close(); err != nil {
		return fail(err)
	}
	// An absent index must stay absent for git to initialize it, rather than
	// presenting an invalid empty index file.
	if missing {
		if err := os.Remove(t.cand); err != nil {
			return fail(err)
		}
	}
	t.env = gitenv.WithIndex(env, t.cand)
	return nil
}

// Commit installs the candidate as the index, still holding the lock, and
// confirms the directory. It does nothing when no step needed the lock.
func (t *IndexTx) Commit() error {
	if !t.started {
		return nil
	}
	if _, err := os.Stat(t.cand); errors.Is(err, os.ErrNotExist) {
		return nil // an absent index that nothing created stays absent
	}
	f, err := os.OpenFile(t.cand, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	err = f.Sync()
	err = errors.Join(err, f.Close())
	if err != nil {
		return err
	}
	// git rewrites the candidate with its own umask-derived mode; the installed
	// index keeps the mode the old one had, so a private index stays private.
	// An index that does not exist yet keeps the mode git gave the candidate.
	if fi, err := os.Stat(t.index); err == nil {
		if err := os.Chmod(t.cand, fi.Mode().Perm()); err != nil {
			return fmt.Errorf("setting audit publication index mode: %w", err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("reading audit publication index mode: %w", err)
	}
	if err := os.Rename(t.cand, t.index); err != nil {
		return fmt.Errorf("installing audit publication index (no cross-device fallback): %w", err)
	}
	// Git's index directory already exists; we create no destination ancestors.
	// Confirm that exact parent while still owning index.lock, even if an
	// alternate index or a linked checkout's shared Git directory is outside S/C.
	if err := syncAuditDirectory(filepath.Dir(t.index)); err != nil {
		return fmt.Errorf("confirming audit publication index: %w", &layout.InstallDurabilityError{Path: t.index, Err: err})
	}
	return nil
}

// Close releases the lock and removes the candidate. It is safe after Commit
// and when nothing was started.
func (t *IndexTx) Close() {
	if t.cand != "" {
		t.remove(t.cand)
		t.remove(t.cand + ".lock")
	}
	if t.lock != "" {
		t.remove(t.lock)
	}
	// Once released the paths are no longer ours: a second Close, which a
	// deferred call makes after a failed start, must not remove the lock another
	// process has taken since.
	t.cand, t.lock = "", ""
	t.started = false
}

// Warnings returns what Close could not do: each file it failed to remove. The
// caller puts them in its result, since a caller with no terminal (an MCP tool)
// shows nothing printed to stderr.
func (t *IndexTx) Warnings() []string { return t.warnings }

// remove deletes path. A file already gone is what Commit leaves; any other
// failure is a warning naming the path, since a stale lock stops the next git
// command.
func (t *IndexTx) remove(path string) {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		t.warnings = append(t.warnings, fmt.Sprintf("audit publication: could not remove %s: %v", path, err))
	}
}

// StagePublication stages an explicit trace selection in a private candidate
// index. Git's actual lock excludes intervening cooperating writers from the
// snapshot through installation. A failed add never changes the actual index;
// no old whole-index snapshot is ever restored over another writer's work.
// A post-install directory sync failure returns layout.InstallDurabilityError:
// the index is applied, not rolled back, and retry must confirm durability again.
// This function is used ONLY for full publication, never local archival.
func StagePublication(p layout.Policy, chunks []PublicationCandidate) error {
	tx := BeginIndexTx(p)
	defer tx.Close()
	if err := StagePublicationIn(tx, chunks, nil); err != nil {
		return err
	}
	return tx.Commit()
}

// StagePublicationIn stages chunks in tx's candidate index. check, when not
// nil, runs first against the candidate with the lock held, so what it saw is
// what the add then replaces. The caller commits tx.
func StagePublicationIn(tx *IndexTx, chunks []PublicationCandidate, check func(env []string) error) error {
	if len(chunks) == 0 {
		return nil
	}
	p, checkout := tx.p, tx.checkout
	if _, err := p.LockPath("audit-publication", "validate"); err != nil {
		return err
	}
	specs := make([]string, 0, len(chunks))
	for _, chunk := range chunks {
		path := chunk.path
		rel, err := filepath.Rel(p.CheckoutRecordRoot(), path)
		if err != nil || !filepath.IsLocal(rel) {
			return fmt.Errorf("publication outside checkout record tree: %s", path)
		}
		rel, err = filepath.Rel(checkout, path)
		if err != nil {
			return err
		}
		specs = append(specs, filepath.ToSlash(rel))
	}
	env, err := tx.Env()
	if err != nil {
		return err
	}
	if check != nil {
		if err := check(env); err != nil {
			return err
		}
	}
	// A path the index already holds is the user's entry, and `git add` would
	// rewrite its mode from the work tree. The check above has judged its bytes.
	listed, err := gitenv.Run(gitenv.Spec{Git: "git", Dir: checkout, Env: env, Args: append([]string{"--literal-pathspecs", "ls-files", "-z", "--"}, specs...)})
	if err != nil {
		return fmt.Errorf("staging audit publication (actual index unchanged): listing held copies: %w", err)
	}
	held := map[string]bool{}
	for _, n := range strings.Split(string(listed), "\x00") {
		held[n] = true
	}
	var add []string
	for _, s := range specs {
		if !held[s] {
			add = append(add, s)
		}
	}
	if len(add) > 0 {
		args := append([]string{"--literal-pathspecs", "add", "--"}, add...)
		if _, err := gitenv.Run(gitenv.Spec{Git: "git", Dir: checkout, Env: env, Args: args}); err != nil {
			var exit *exec.ExitError
			if errors.As(err, &exit) && len(exit.Stderr) > 0 {
				return fmt.Errorf("staging audit publication (actual index unchanged): %w: %s", err, strings.TrimSpace(string(exit.Stderr)))
			}
			return fmt.Errorf("staging audit publication (actual index unchanged): %w", err)
		}
	}
	for i, path := range specs {
		spec := gitenv.Spec{Git: "git", Dir: checkout, Env: env, Args: []string{"cat-file", "blob", ":0:" + path}}
		blob, err := gitenv.Run(spec)
		if err != nil {
			return fmt.Errorf("reading staged audit blob %s (actual index unchanged): %w", path, err)
		}
		if sha256.Sum256(blob) != chunks[i].sum {
			return fmt.Errorf("staged audit blob %s differs from verified bytes (actual index unchanged)", path)
		}
		spec.Args = []string{"--literal-pathspecs", "ls-files", "--stage", "--", path}
		entry, err := gitenv.Run(spec)
		if err != nil {
			return fmt.Errorf("reading staged audit mode %s (actual index unchanged): %w", path, err)
		}
		if !strings.HasPrefix(string(entry), "100644 ") && !strings.HasPrefix(string(entry), "100755 ") {
			return fmt.Errorf("staged audit entry %s is not a regular blob (actual index unchanged)", path)
		}
	}
	return nil
}
