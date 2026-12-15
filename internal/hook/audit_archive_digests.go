package hook

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/punt-labs/ethos/v4/internal/audit"
	"github.com/punt-labs/ethos/v4/internal/layout"
)

// rowDigests are the payload digests of a stream's rows, by timestamp. A
// timestamp is a row's identity: two rows at one timestamp with different
// payloads are a conflict every reader rejects.
type rowDigests map[int64]map[string]bool

// archiveDigests finds the stream a staged audit copy belongs to and reads the
// rows its local archive and live log hold, once per stream. HEAD's rows are
// separate evidence (see headEvidence): a row that agrees with one source never
// cancels a conflict with the other.
type archiveDigests struct {
	p     layout.Policy
	root  string // the record root of the checkout, a slash path
	cache map[string]rowDigests
}

func newArchiveDigests(p layout.Policy, root string) *archiveDigests {
	return &archiveDigests{p: p, root: root, cache: map[string]rowDigests{}}
}

// owner returns the stream that owns the staged copy at name, from the path
// alone: a session directory names its session, and a mission chunk names the
// mission and the session. Whether any listing finds the stream does not matter.
func (a *archiveDigests) owner(name string) (audit.Stream, bool) {
	rest, ok := strings.CutPrefix(name, a.root+"/")
	if !ok {
		return audit.Stream{}, false
	}
	parts := strings.Split(rest, "/")
	if len(parts) != 3 {
		return audit.Stream{}, false
	}
	var s audit.Stream
	switch parts[0] {
	case "sessions":
		const prefix = len("2006-01-02-")
		dir := parts[1]
		if len(dir) <= prefix || !audit.SessionDirMatches(dir, dir[prefix:]) {
			return audit.Stream{}, false
		}
		s = audit.Stream{Namespace: audit.SessionNS, Session: dir[prefix:]}
	case "missions":
		cn, kind := audit.Classify(parts[2], audit.MissionNS)
		if kind != audit.KindValid {
			return audit.Stream{}, false
		}
		s = audit.Stream{Namespace: audit.MissionNS, Mission: parts[1], Session: cn.Session}
	default:
		return audit.Stream{}, false
	}
	if s.Validate() != nil {
		return audit.Stream{}, false
	}
	return s, true
}

// local returns the digests of the rows s holds in its local archive and live
// log.
func (a *archiveDigests) local(s audit.Stream) (rowDigests, error) {
	if d, ok := a.cache[s.Key()]; ok {
		return d, nil
	}
	d, err := readDigests(a.p, s)
	if err != nil {
		return nil, err
	}
	a.cache[s.Key()] = d
	return d, nil
}

// evidence is the rows a staged copy is judged against: each source on its own.
type evidence []rowDigests

// disagrees reports whether any source holds a row at ts with another payload.
func (e evidence) disagrees(ts int64, digest string) bool {
	for _, d := range e {
		if d.disagrees(ts, digest) {
			return true
		}
	}
	return false
}

// add records a row in d.
func (d rowDigests) add(ts int64, digest string) {
	if d[ts] == nil {
		d[ts] = map[string]bool{}
	}
	d[ts][digest] = true
}

// readDigests reads the rows of the valid chunks of the stream's own session in
// its local archive directories, and the complete rows of its live log. The
// tracked record tree is not evidence: a work-tree file there may hold edits no
// commit takes, and what the commit does take is read from the index.
func readDigests(p layout.Policy, s audit.Stream) (rowDigests, error) {
	d := rowDigests{}
	type source struct {
		path string
		live bool
	}
	files := []source{{s.LivePath(p), true}}
	dirs, err := audit.StreamDirs(p, s)
	if err != nil {
		return nil, fmt.Errorf("listing the archive directories of %s: %w", s.Key(), err)
	}
	archive := audit.ArchiveRoot(p) + string(filepath.Separator)
	for _, dir := range dirs {
		if !strings.HasPrefix(dir, archive) {
			continue
		}
		entries, err := os.ReadDir(dir)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("reading the archive directory %s: %w", dir, err)
		}
		for _, e := range entries {
			cn, kind := audit.Classify(e.Name(), s.Namespace)
			// A mission directory holds the chunks of every session of the mission.
			if kind != audit.KindValid || s.Namespace == audit.MissionNS && cn.Session != s.Session {
				continue
			}
			files = append(files, source{filepath.Join(dir, e.Name()), false})
		}
	}
	for _, src := range files {
		file := src.path
		f, err := os.Open(file)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("reading %s: %w", file, err)
		}
		each := eachRow
		if src.live {
			each = eachCompleteRow
		}
		err = each(f, func(raw []byte) (bool, error) {
			if ts, digest, ok := rowTSDigest(raw); ok {
				d.add(ts, digest)
			}
			return false, nil
		})
		f.Close()
		if err != nil {
			return nil, fmt.Errorf("reading %s: %w", file, err)
		}
	}
	return d, nil
}

// disagrees reports whether the row at ts with the given payload digest shares
// its timestamp with a row of the stream whose payload is different.
func (d rowDigests) disagrees(ts int64, digest string) bool {
	have := d[ts]
	return len(have) > 0 && !have[digest]
}

// rowTSDigest is rowKey's two parts: the timestamp and the payload digest.
func rowTSDigest(raw []byte) (int64, string, bool) {
	key, ok := rowKey(raw)
	if !ok {
		return 0, "", false
	}
	tsText, digest, _ := strings.Cut(key, "\x00")
	ts, err := strconv.ParseInt(tsText, 10, 64)
	return ts, digest, err == nil
}
