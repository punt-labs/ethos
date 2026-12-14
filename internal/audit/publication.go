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
// A plain `git commit` does not hold this lock while pre-commit runs: it
// releases index.lock after writing the index, so the check and the stage must
// be made one transaction here. `git commit -a`, `-i` and `<paths>` do hold it,
// with GIT_INDEX_FILE naming the lock (or a next-index file); then the
// transaction takes no second lock, but still changes a private copy and
// renames it over that file only on Commit, so a rejected stage leaves the
// file as git wrote it (TestPreCommitHookDoesNotHoldTheIndexLock records both;
// TestSealLeavesTheIndexUnchangedWhenVerificationFails the rejection).
//
// The candidate is "<index>.ethos-candidate-*", created beside the index with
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
	// inGitHook is set only for git's pre-commit hook, which may be handed the
	// index lock git holds as GIT_INDEX_FILE.
	inGitHook bool
}

// BeginIndexTx returns a transaction on the index of the checkout of p. It
// takes the lock of whatever index GIT_INDEX_FILE names, however that file is
// named.
func BeginIndexTx(p layout.Policy) *IndexTx {
	return &IndexTx{p: p, checkout: filepath.Dir(filepath.Dir(p.CheckoutRecordRoot()))}
}

// BeginHookIndexTx is BeginIndexTx for git's own pre-commit hook, the one
// caller that may find the index lock already held by the git process that
// started it. Only the hook entry point knows that; a file name never does.
func BeginHookIndexTx(p layout.Policy) *IndexTx {
	t := BeginIndexTx(p)
	t.inGitHook = true
	return t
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

func (t *IndexTx) start() error {
	if t.started {
		return nil
	}
	env, err := gitenv.ActualIndexEnv()
	if err != nil {
		return err
	}
	// Either git holds the lock (GIT_INDEX_FILE is its index.lock or a
	// next-index file) and the candidate replaces that file, or this takes the
	// ordinary index's lock. Everything after is the same: copy, change the
	// copy, rename it over the index.
	index, held, err := t.heldByGit()
	if err != nil {
		return err
	}
	if !held {
		out, err := gitenv.Run(gitenv.Spec{Git: "git", Dir: t.checkout, Env: env, Args: []string{"rev-parse", "--git-path", "index"}})
		if err != nil {
			return err
		}
		index, err = gitenv.IndexPathOutput(out)
		if err != nil {
			return fmt.Errorf("reading publication index path: %w", err)
		}
		if !filepath.IsAbs(index) {
			index = filepath.Join(t.checkout, index)
		}
		lock, err := os.OpenFile(index+".lock", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			if errors.Is(err, os.ErrExist) {
				return fmt.Errorf("taking publication index lock: %w: %s exists, so the audit copies were not published, the local archive is retained and the index is unchanged; run the command again when the other git process is done", gitenv.ErrIndexBusy, index+".lock")
			}
			return fmt.Errorf("taking publication index lock: %w", err)
		}
		t.lock = lock.Name()
		if err := lock.Close(); err != nil {
			os.Remove(t.lock)
			return err
		}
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
	candidate, err := os.CreateTemp(filepath.Dir(index), filepath.Base(index)+".ethos-candidate-*")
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

// heldByGit reports whether GIT_INDEX_FILE names an index lock git itself
// holds. Only git's pre-commit hook (inGitHook) can have been handed one; any
// other caller locks the file it names. `git commit -a`, `-i` and `<paths>` run pre-commit with GIT_INDEX_FILE
// at .git/index.lock or at a .git/next-index-*.lock, which no other process can
// stage into; a plain commit sets it to the ordinary index, which git has
// released, and that one is locked here. A file that is not the ordinary index
// and ends in ".lock" is git's. It returns that file, made absolute.
func (t *IndexTx) heldByGit() (string, bool, error) {
	file, ok := os.LookupEnv("GIT_INDEX_FILE")
	if !t.inGitHook || !ok || !strings.HasSuffix(file, ".lock") {
		return "", false, nil
	}
	// git rev-parse --git-path index follows GIT_INDEX_FILE, so ask without it.
	out, err := gitenv.Run(gitenv.Spec{Git: "git", Dir: t.checkout, Env: gitenv.Parsed(), Args: []string{"rev-parse", "--git-path", "index"}})
	if err != nil {
		return "", false, err
	}
	def, err := gitenv.IndexPathOutput(out)
	if err != nil {
		return "", false, fmt.Errorf("reading the ordinary index path: %w", err)
	}
	abs := func(p string) string {
		if !filepath.IsAbs(p) {
			p = filepath.Join(t.checkout, p)
		}
		return filepath.Clean(p)
	}
	return abs(file), abs(file) != abs(def), nil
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
		os.Remove(t.cand)
		os.Remove(t.cand + ".lock")
	}
	if t.lock != "" {
		os.Remove(t.lock)
	}
	t.started = false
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
	args := append([]string{"--literal-pathspecs", "add", "--"}, specs...)
	if _, err := gitenv.Run(gitenv.Spec{Git: "git", Dir: checkout, Env: env, Args: args}); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && len(exit.Stderr) > 0 {
			return fmt.Errorf("staging audit publication (actual index unchanged): %w: %s", err, strings.TrimSpace(string(exit.Stderr)))
		}
		return fmt.Errorf("staging audit publication (actual index unchanged): %w", err)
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
