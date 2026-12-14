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
	"github.com/punt-labs/ethos/v4/internal/githook"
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
	// shared marks the host files only a recording writer (under the sibling
	// lock) changes. One with no write record was not changed by this run, so
	// rollback leaves it: whatever it holds now is a peer's.
	shared map[string]bool
	// noted is what each file held right after a writer without a lock
	// protocol (marker, hooks, deposits, ignore files) left it.
	noted map[string]fileSnapshot
	// protects maps an exclude file to the rules ethos added to it and the
	// personal files each covers. Rollback keeps a rule while one of its files
	// is still on disk, as it keeps the lock-file rules.
	protects map[string][]excludeRule
}

type writtenFile struct {
	lockHost string // the host path as written, whose sibling lock guards the file
	state    fileSnapshot
	// broken: a later edit of this run read bytes other than the earlier edit
	// wrote, so a peer wrote in between and the file is not ours to restore.
	broken bool
	// importLine is set for a host file's import edit: when the file changed
	// after ethos wrote it, the rollback removes just this line.
	importLine string
	// unverified: the install's rename succeeded but where it landed could not be
	// confirmed, so the rollback does not touch the file and says so.
	unverified bool
}

// record notes an edit a writer made under the file's lock. lockHost is the
// host path as written (the lock is named from it, not from a link target).
// The rollback target becomes the bytes the writer read under the lock, and the
// state rollback expects to find becomes the bytes it wrote, so neither is a
// later re-read. An edit that changed nothing records nothing, and drops the
// file's earlier snapshot unless an earlier edit of this run changed it.
// keep lists lines the rollback target must still hold (the exclude rules
// that cover the lock files).
func (t *fileTransaction) record(lockHost string, e layout.FileEdit, keep ...string) error {
	if e.Path == "" {
		return nil
	}
	_, had := t.written[e.Path]
	if !e.Changed {
		if !had {
			t.forget(e.Path)
		}
		return nil
	}
	// The writer reports the mode it installed, read inside its locked edit. A
	// read of the file here would take a peer's chmod for ethos's own.
	mode := e.Installed
	if mode == 0 {
		mode = 0o644
	}
	if !had {
		before := e.Before
		exists := e.Existed
		if add := missingLines(before, keep); len(add) > 0 {
			before = appendLines(before, add)
			exists = true
		}
		found := false
		for i := range t.files {
			if t.files[i].path == e.Path {
				t.files[i].data, t.files[i].exists = before, exists
				if e.Existed && e.Mode != 0 {
					t.files[i].mode = e.Mode
				}
				found = true
			}
		}
		if !found {
			snapMode := mode
			if e.Existed && e.Mode != 0 {
				snapMode = e.Mode
			}
			t.files = append(t.files, fileSnapshot{path: e.Path, mode: snapMode, data: before, exists: exists})
		}
	}
	if had {
		// A later edit of a file this run already changed: the rollback target
		// stays the first read, plus any lines that must outlive the rollback.
		for i := range t.files {
			if t.files[i].path == e.Path {
				if add := missingLines(t.files[i].data, keep); len(add) > 0 {
					t.files[i].data, t.files[i].exists = appendLines(t.files[i].data, add), true
				}
			}
		}
	}
	if t.written == nil {
		t.written = map[string]writtenFile{}
	}
	prev := t.written[e.Path]
	broken := prev.broken || had && (prev.state.exists != e.Existed || !bytes.Equal(prev.state.data, e.Before) || e.Existed && e.Mode != 0 && prev.state.mode.Perm() != e.Mode.Perm())
	t.written[e.Path] = writtenFile{lockHost: lockHost, broken: broken, unverified: prev.unverified || e.Unverified, importLine: prev.importLine, state: fileSnapshot{path: e.Path, mode: mode, data: e.After, exists: true}}
	return nil
}

func missingLines(data []byte, lines []string) []string {
	have := strings.Split(string(data), "\n")
	var add []string
	for _, l := range lines {
		if !slices.Contains(have, l) {
			add = append(add, l)
		}
	}
	return add
}

func appendLines(data []byte, lines []string) []byte {
	out := bytes.Clone(data)
	if len(out) > 0 && out[len(out)-1] != '\n' {
		out = append(out, '\n')
	}
	return append(out, strings.Join(lines, "\n")+"\n"...)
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
	delete(t.noted, path)
}

func (t *fileTransaction) finish(cause *error) {
	if *cause == nil {
		return
	}
	for i := len(t.files) - 1; i >= 0; i-- {
		t.files[i] = t.keepProtectingRules(t.files[i])
		s := t.files[i]
		// A lock file is shared: another tool may hold it, and deleting or
		// replacing it would split the lock. Rollback never touches one.
		if strings.HasSuffix(s.path, ".punt-import.lock") {
			continue
		}
		if err := t.restore(s); err != nil {
			*cause = errors.Join(*cause, fmt.Errorf("restoring %s: %w", s.path, err))
		}
	}
}

// restore rolls s back. A file ethos recorded as its own write is restored
// under its sibling lock and only while it is unchanged since; otherwise it is
// left alone and the error says why. Where the lock cannot be taken (Windows),
// the file is left and the error says so (no unlocked restore).
func (t *fileTransaction) restore(s fileSnapshot) error {
	w, ok := t.written[s.path]
	if !ok {
		// A file with no record of this run's write is restored only when the
		// writer noted what it left (wrote): a snapshot alone proves nothing
		// about who last wrote the file.
		n, noted := t.noted[s.path]
		if !noted || t.shared[s.path] {
			return nil
		}
		return t.restoreIfUnchanged(s, writtenFile{state: n})
	}
	var err error
	ran := false
	lockErr := claudemd.WithTargetLocks(w.lockHost, s.path, func() error {
		ran = true
		err = t.restoreIfUnchanged(s, w)
		return nil
	})
	if !ran {
		return fmt.Errorf("left %s as it is: could not take its lock: %w", s.path, lockErr)
	}
	if errors.Is(err, errChangedSinceWrite) && w.importLine != "" {
		return t.removeImportLine(s, w)
	}
	return err
}

// recordApplied records the edit a writer made and returns err joined with any
// recording failure. A writer whose rename succeeded but whose sync failed
// returns both the installed edit and the error; the edit must reach the
// transaction before the caller returns, or rollback would not know the file
// was written.
func (t *fileTransaction) recordApplied(lockHost string, e layout.FileEdit, err error, keep ...string) error {
	if rerr := t.record(lockHost, e, keep...); rerr != nil {
		return errors.Join(err, rerr)
	}
	return err
}

func (t *fileTransaction) restoreIfUnchanged(s fileSnapshot, w writtenFile) error {
	if w.unverified {
		return fmt.Errorf("left %s as is: install location unverified", s.path)
	}
	if w.broken {
		return fmt.Errorf("left %s as it is: another process wrote it between two edits of this run", s.path)
	}
	now, err := snapshotFile(s.path)
	if err != nil {
		return err
	}
	if now.exists != w.state.exists || now.mode != w.state.mode || !bytes.Equal(now.data, w.state.data) {
		return fmt.Errorf("left %s as it is: %w, so the rollback does not overwrite it", s.path, errChangedSinceWrite)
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
	if filepath.Base(s.path) == "exclude" && filepath.Base(filepath.Dir(s.path)) == "info" {
		return s.replaceBeside()
	}
	return s.replaceVia(func() (*os.File, error) { return layout.CreateLocalTemp(p, "enable-rollback", "") })
}

// replaceBeside stages the new bytes in the directory of the file itself, for a
// file inside .git: it can sit on another mount than the local zone, and a
// rename across mounts fails with EXDEV.
func (s fileSnapshot) replaceBeside() error {
	return s.replaceVia(func() (*os.File, error) {
		return os.CreateTemp(filepath.Dir(s.path), layout.TmpPattern("exclude", ""))
	})
}

func (s fileSnapshot) replaceVia(create func() (*os.File, error)) error {
	f, err := create()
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
		// Unchain leaves a device or other special file alone, so there is
		// nothing of ours to roll back there.
		if info, err := os.Lstat(target); err == nil && !info.Mode().IsRegular() && info.Mode()&os.ModeSymlink == 0 {
			continue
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

// snapshotShared snapshots host files that only a recording writer changes
// (CLAUDE.md and the settings files). Rollback restores one only through its
// write record, under its lock, and leaves it when this run never wrote it.
func (t *fileTransaction) snapshotShared(paths ...string) error {
	if err := t.snapshot(paths...); err != nil {
		return err
	}
	if t.shared == nil {
		t.shared = map[string]bool{}
	}
	for _, p := range paths {
		t.shared[p] = true
	}
	return nil
}

// wrote notes what each path holds now, right after this run's writer returned
// (whatever it returned). Rollback restores the snapshot only while the file
// still holds these bytes; a path never noted is left alone. A path that
// cannot be read is not noted, so it is left too.

// wroteHooks is wrote for every hook file in dir, through links as the
// snapshot did.

// errChangedSinceWrite marks a file another process changed after this run
// wrote it.
var errChangedSinceWrite = errors.New("it changed after ethos wrote it")

// removeImportLine is the rollback of a host file's import edit when the file
// changed since: it takes ethos's line out with the code disable uses, under
// the host and target locks, and keeps everything else. A line the file held
// before this run is not ethos's to remove.
func (t *fileTransaction) removeImportLine(s fileSnapshot, w writtenFile) error {
	if bytes.Contains(s.data, []byte(w.importLine)) {
		return fmt.Errorf("left %s as it is: it held %s before this run and has changed since", s.path, w.importLine)
	}
	_, err := claudemd.DeregisterEdit(w.lockHost, w.importLine, claudemd.WithRepository(t.p), claudemd.OnlyTarget(s.path))
	if errors.Is(err, claudemd.ErrTargetMoved) {
		return fmt.Errorf("left %s as it is: it changed after ethos wrote it, and %s now resolves to another file, whose import this run did not add: %w", s.path, w.lockHost, err)
	}
	if err != nil {
		return fmt.Errorf("removing %s from %s: %w", w.importLine, s.path, err)
	}
	return nil
}

// recordImport is recordApplied for an import line added to a host file.
func (t *fileTransaction) recordImport(host, line string, e layout.FileEdit, err error) error {
	err = t.recordApplied(host, e, err)
	if w, ok := t.written[e.Path]; ok && e.Changed {
		w.importLine = line
		t.written[e.Path] = w
	}
	return err
}

// wroteFile notes the state a writer left: the bytes and mode it installed, as
// the writer returns them. Rollback restores the file only while it still holds
// this state; nothing here reads the file back, because a read after the write
// would take a peer's edit for ethos's own.
func (t *fileTransaction) wroteFile(path string, data []byte, mode os.FileMode) {
	t.note(fileSnapshot{path: path, mode: mode, data: data, exists: true})
}

// wroteGone notes that the writer removed path.
func (t *fileTransaction) wroteGone(path string) {
	t.note(fileSnapshot{path: path})
}

// wroteHook notes what githook.Chain or Unchain installed or removed.
func (t *fileTransaction) wroteHook(res githook.Result) {
	switch {
	case res.Gone:
		t.wroteGone(res.Path)
	case res.Wrote != nil:
		t.wroteFile(res.Path, res.Wrote, res.WroteMode)
	}
}

func (t *fileTransaction) note(s fileSnapshot) {
	if t.noted == nil {
		t.noted = map[string]fileSnapshot{}
	}
	t.noted[s.path] = s
}

// landed reports whether a writer's file is in place: it succeeded, or only
// the directory sync after the rename failed.
func landed(err error) bool {
	var applied *layout.InstallDurabilityError
	return err == nil || errors.As(err, &applied)
}

// excludeRule is a rule ethos added to an exclude file and the files it covers.
type excludeRule struct {
	rule  string
	files []string // absolute; a directory counts while it holds anything
}

// protectRules notes the rules just added to the exclude file at path, with the
// files each covers under root.
func (t *fileTransaction) protectRules(path, root string, rules, targets []string) {
	if t.protects == nil {
		t.protects = map[string][]excludeRule{}
	}
	for _, rule := range rules {
		er := excludeRule{rule: rule}
		for _, target := range targets {
			switch {
			case target == localZoneProbe && rule == "/"+LocalIgnoreRule:
				er.files = append(er.files, filepath.Join(root, filepath.FromSlash(strings.TrimSuffix(LocalIgnoreRule, "/"))))
			case rule == "/"+target:
				er.files = append(er.files, filepath.Join(root, filepath.FromSlash(target)))
			case rule == "/.punt-labs/local/ethos/" && strings.HasPrefix(target, ".punt-labs/local/ethos/"):
				er.files = append(er.files, filepath.Join(root, filepath.FromSlash(target)))
			}
		}
		t.protects[path] = append(t.protects[path], er)
	}
}

// keepProtectingRules adds to the rollback target of an exclude file the rules
// ethos added that still protect a file on disk: another tool (vox) may have
// written its personal file relying on them, without touching the exclude file.
func (t *fileTransaction) keepProtectingRules(s fileSnapshot) fileSnapshot {
	var keep []string
	for _, er := range t.protects[s.path] {
		for _, f := range er.files {
			if present(f) {
				keep = append(keep, er.rule)
				break
			}
		}
	}
	if add := missingLines(s.data, keep); len(add) > 0 {
		s.data, s.exists = appendLines(s.data, add), true
		if s.mode == 0 {
			s.mode = 0o644
		}
	}
	return s
}

// present reports whether path exists, and for a directory whether it holds
// anything.
func present(path string) bool {
	info, err := os.Lstat(path)
	if err != nil {
		return false
	}
	if !info.IsDir() {
		return true
	}
	entries, err := os.ReadDir(path)
	return err == nil && len(entries) > 0
}
