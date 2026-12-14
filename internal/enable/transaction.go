package enable

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/punt-labs/ethos/v4/internal/claudemd"
	"github.com/punt-labs/ethos/v4/internal/layout"
)

type fileSnapshot struct {
	path   string
	mode   os.FileMode
	data   []byte
	exists bool
}

func snapshotFile(path string) (s fileSnapshot, err error) {
	s.path = path
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	s.exists, s.mode = true, info.Mode()
	switch {
	case s.mode.IsRegular():
		s.data, err = os.ReadFile(path)
	case s.mode&os.ModeSymlink != 0:
		var target string
		target, err = os.Readlink(path)
		s.data = []byte(target)
	default:
		err = fmt.Errorf("%s is not a regular file or symlink", path)
	}
	return s, err
}

type fileTransaction struct {
	p     layout.Policy
	files []fileSnapshot
	// written is what ethos left in each shared host file, keyed by the file.
	// Rollback restores such a file only while it still holds those bytes, so it
	// never wipes an edit another tool made after ethos wrote.
	written map[string]writtenFile
}

type writtenFile struct {
	lockHost string // the host path as written, whose sibling lock guards the file
	state    fileSnapshot
}

// wrote records the current state of path as ethos's own write. lockHost is
// the host path as written (the lock is named from it, not from a link target).
func (t *fileTransaction) wrote(lockHost, path string) error {
	s, err := snapshotFile(path)
	if err != nil {
		return fmt.Errorf("recording %s after writing it: %w", path, err)
	}
	if t.written == nil {
		t.written = map[string]writtenFile{}
	}
	t.written[path] = writtenFile{lockHost: lockHost, state: s}
	return nil
}

func (t *fileTransaction) snapshot(paths ...string) error {
	for _, path := range paths {
		s, err := snapshotFile(path)
		if err != nil {
			return fmt.Errorf("snapshotting %s: %w", path, err)
		}
		t.files = append(t.files, s)
	}
	return nil
}

// forget drops path from the rollback: this run changed nothing in it, so
// restoring its earlier bytes could only undo another process's write.
func (t *fileTransaction) forget(path string) {
	t.files = slices.DeleteFunc(t.files, func(s fileSnapshot) bool { return s.path == path })
	delete(t.written, path)
}

func (t *fileTransaction) finish(cause *error) {
	if *cause == nil {
		return
	}
	// Locks last: restoring a host takes its lock, which would recreate one
	// the rollback had already removed.
	for _, locks := range []bool{false, true} {
		for i := len(t.files) - 1; i >= 0; i-- {
			s := t.files[i]
			if strings.HasSuffix(s.path, ".punt-import.lock") != locks {
				continue
			}
			if err := t.restore(s); err != nil {
				*cause = errors.Join(*cause, fmt.Errorf("restoring %s: %w", s.path, err))
			}
		}
	}
}

// restore rolls s back. A file ethos recorded as its own write is restored
// under its sibling lock and only while it is unchanged since; otherwise it is
// left alone and the error says why. Where the lock cannot be taken (Windows),
// the check still runs, unlocked.
func (t *fileTransaction) restore(s fileSnapshot) error {
	w, ok := t.written[s.path]
	if !ok {
		return s.restore(t.p)
	}
	var err error
	ran := false
	lockErr := claudemd.WithLock(w.lockHost, func() error {
		ran = true
		err = t.restoreIfUnchanged(s, w)
		return nil
	})
	if !ran {
		err = errors.Join(lockErr, t.restoreIfUnchanged(s, w))
	}
	return err
}

func (t *fileTransaction) restoreIfUnchanged(s fileSnapshot, w writtenFile) error {
	now, err := snapshotFile(s.path)
	if err != nil {
		return err
	}
	if now.exists != w.state.exists || now.mode != w.state.mode || !bytes.Equal(now.data, w.state.data) {
		return fmt.Errorf("left %s as it is: it changed after ethos wrote it, so the rollback does not overwrite it", s.path)
	}
	return s.restore(t.p)
}

func (s fileSnapshot) restore(p layout.Policy) error {
	now, err := snapshotFile(s.path)
	if err != nil {
		return err
	}
	if now.exists == s.exists && now.mode == s.mode && bytes.Equal(now.data, s.data) {
		return nil
	}
	if !s.exists {
		if err := os.Remove(s.path); err != nil {
			return err
		}
	} else if err := s.replace(p); err != nil {
		return err
	}
	return layout.SyncRepositoryDestination(p, s.path)
}

func (s fileSnapshot) replace(p layout.Policy) error {
	f, err := layout.CreateLocalTemp(p, "enable-rollback", "")
	if err != nil {
		return err
	}
	name := f.Name()
	defer func() { _ = os.Remove(name) }()
	if s.mode&os.ModeSymlink != 0 {
		if err := errors.Join(f.Close(), os.Remove(name)); err != nil {
			return err
		}
		if err := os.Symlink(string(s.data), name); err != nil {
			return err
		}
	} else {
		_, writeErr := f.Write(s.data)
		if err := errors.Join(writeErr, f.Chmod(s.mode), f.Sync(), f.Close()); err != nil {
			return err
		}
	}
	return os.Rename(name, s.path)
}

func (t *fileTransaction) snapshotHooks(dir string) error {
	if dir == "" {
		return nil
	}
	for _, name := range layout.HookNames() {
		target, err := hookSnapshotTarget(filepath.Join(dir, name))
		if err != nil {
			return err
		}
		if err := t.snapshot(target); err != nil {
			return err
		}
	}
	return nil
}

func hookSnapshotTarget(path string) (string, error) {
	info, err := os.Lstat(path)
	if os.IsNotExist(err) || err == nil && info.Mode()&os.ModeSymlink == 0 {
		return path, nil
	}
	if err != nil {
		return "", err
	}
	target, err := os.Readlink(path)
	if err != nil || filepath.IsAbs(target) {
		return target, err
	}
	return filepath.Join(filepath.Dir(path), target), nil
}
