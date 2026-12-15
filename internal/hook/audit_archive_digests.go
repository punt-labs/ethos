package hook

import (
	"context"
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
// rows its local archive, live log and HEAD hold, once per stream.
type archiveDigests struct {
	p       layout.Policy
	root    string // the record root of the checkout, a slash path
	streams []audit.Stream
	listed  bool
	cache   map[string]rowDigests
}

func newArchiveDigests(p layout.Policy, root string) *archiveDigests {
	return &archiveDigests{p: p, root: root, cache: map[string]rowDigests{}}
}

// forName returns the digests of the stream that owns the staged copy at name,
// or nil when no stream the archive knows owns it.
func (a *archiveDigests) forName(name string) (rowDigests, error) {
	rest, ok := strings.CutPrefix(name, a.root+"/")
	if !ok {
		return nil, nil
	}
	parts := strings.Split(rest, "/")
	if len(parts) != 3 {
		return nil, nil
	}
	if !a.listed {
		streams, err := audit.ListStreamsByName(a.p)
		if err != nil {
			return nil, fmt.Errorf("listing the audit streams: %w", err)
		}
		a.streams, a.listed = streams, true
	}
	for _, s := range a.streams {
		if !a.owns(s, parts) {
			continue
		}
		d, ok := a.cache[s.Key()]
		if !ok {
			var err error
			if d, err = readDigests(a.p, s); err != nil {
				return nil, err
			}
			a.cache[s.Key()] = d
		}
		return d, nil
	}
	return nil, nil
}

// owns reports whether the staged path, split below the record root, is a copy
// of stream s.
func (a *archiveDigests) owns(s audit.Stream, parts []string) bool {
	switch {
	case s.Namespace == audit.SessionNS && parts[0] == "sessions":
		return audit.SessionDirMatches(parts[1], s.Session)
	case s.Namespace == audit.MissionNS && parts[0] == "missions" && parts[1] == s.Mission:
		cn, kind := audit.Classify(parts[2], audit.MissionNS)
		return kind == audit.KindValid && cn.Session == s.Session
	}
	return false
}

// readDigests reads the rows of the valid chunks of the stream's own session in
// its local archive directories, the complete rows of its live log, and the rows
// of its chunks that HEAD holds. The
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
				if d[ts] == nil {
					d[ts] = map[string]bool{}
				}
				d[ts][digest] = true
			}
			return false, nil
		})
		f.Close()
		if err != nil {
			return nil, fmt.Errorf("reading %s: %w", file, err)
		}
	}
	// A clone has HEAD's chunks but not the archive that sealed them. HEAD is
	// shared history, so its rows count whatever the local archive holds.
	head, err := committedRowKeys(context.Background(), p, s, nil, "", func(bool) bool { return true })
	if err != nil {
		return nil, fmt.Errorf("reading the committed rows of %s: %w", s.Key(), err)
	}
	for key := range head {
		tsText, digest, _ := strings.Cut(key, "\x00")
		ts, err := strconv.ParseInt(tsText, 10, 64)
		if err != nil {
			continue
		}
		if d[ts] == nil {
			d[ts] = map[string]bool{}
		}
		d[ts][digest] = true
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
