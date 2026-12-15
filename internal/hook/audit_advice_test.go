package hook

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/punt-labs/ethos/v4/internal/audit"
	"github.com/punt-labs/ethos/v4/internal/gitenv"
)

// TestStagedAdviceIsSafeToPasteIntoAShell: the unstage advice names index paths,
// which the user did not choose. A path with shell syntax and a terminal escape
// must print as one quoted word, with no raw control character, and running the
// printed command unstages exactly that path and runs nothing else.
func TestStagedAdviceIsSafeToPasteIntoAShell(t *testing.T) {
	f := newBlockFixture(t)
	session := "a $(touch x);'b\x1b[31mc"
	file := filepath.Join(f.p.CheckoutRecordRoot(), "sessions", "2026-11-02-"+session, audit.SessionChunkFile(10, 10))
	require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o700))
	require.NoError(t, os.WriteFile(file, []byte(addressRow(10)), 0o600))
	odd, err := filepath.Rel(f.root, file)
	require.NoError(t, err)
	odd = filepath.ToSlash(odd)
	keep := f.stageIndexOnly(t, "plain", toolRow(10, "Read"))
	gitOK(t, f.root, "add", "-f", "--", odd)

	err = refuseDirtyStaged(context.Background(), f.p, gitenv.ActualIndexEnv)

	require.Error(t, err)
	assert.NotContains(t, err.Error(), "\x1b", "no terminal sequence is printed")
	var commands []string
	for _, line := range strings.Split(err.Error(), "\n") {
		if cmd, ok := strings.CutPrefix(line, "  git "); ok {
			commands = append(commands, "git "+cmd)
		}
	}
	require.Len(t, commands, 1, "only the dirty copy is named: %s", err)
	sh := exec.Command("sh", "-c", commands[0])
	sh.Dir = f.root
	out, runErr := sh.CombinedOutput()
	require.NoError(t, runErr, "the advice runs: %s\n%s", commands[0], out)
	_, statErr := os.Stat(filepath.Join(f.root, "x"))
	assert.True(t, errors.Is(statErr, os.ErrNotExist), "the command substitution in the path did not run")
	staged := gitOK(t, f.root, "ls-files", "-z")
	assert.NotContains(t, staged, odd, "the named path is unstaged")
	assert.Contains(t, staged, keep, "no other path is touched")
}

// TestStagedAdviceNamesOnlyTheLiteralPath: git reads a path argument as a
// pathspec, so `*` in an audit path would also unstage a clean copy it matches.
// The advice marks the path literal.
func TestStagedAdviceNamesOnlyTheLiteralPath(t *testing.T) {
	for _, inHead := range []bool{false, true} {
		t.Run(fmt.Sprintf("in HEAD %v", inHead), func(t *testing.T) {
			f := newBlockFixture(t)
			write := func(session, body string) string {
				file := filepath.Join(f.p.CheckoutRecordRoot(), "missions", "m1", audit.MissionChunkFile(session, 10, 10))
				require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o700))
				require.NoError(t, os.WriteFile(file, []byte(body), 0o600))
				rel, err := filepath.Rel(f.root, file)
				require.NoError(t, err)
				gitOK(t, f.root, "add", "-f", "--", ":(top,literal)"+filepath.ToSlash(rel))
				return filepath.ToSlash(rel)
			}
			if inHead {
				write("a*", toolRow(10, "Read"))
				write("ab", toolRow(10, "Read"))
				gitOK(t, f.root, "commit", "-q", "-m", "earlier release")
			}
			dirty := write("a*", addressRow(10))
			clean := write("ab", toolRow(10, "Write"))
			cleanBlob := strings.Fields(gitOK(t, f.root, "ls-files", "-s", "--", ":(top,literal)"+clean))[1]

			err := refuseDirtyStaged(context.Background(), f.p, gitenv.ActualIndexEnv)

			require.Error(t, err)
			var commands []string
			for _, line := range strings.Split(err.Error(), "\n") {
				if cmd, ok := strings.CutPrefix(line, "  git "); ok {
					commands = append(commands, "git "+cmd)
				}
			}
			require.Len(t, commands, 1, "%s", err)
			sh := exec.Command("sh", "-c", commands[0])
			sh.Dir = f.root
			sh.Env = append(os.Environ(), "GIT_LITERAL_PATHSPECS=0") // a user's default, whatever this process inherits
			out, runErr := sh.CombinedOutput()
			require.NoError(t, runErr, "%s\n%s", commands[0], out)
			staged := gitOK(t, f.root, "ls-files", "-s")
			if !inHead {
				assert.NotContains(t, staged, dirty, "the named path is unstaged")
			}
			assert.Contains(t, staged, cleanBlob+" 0\t"+clean, "the path the pattern would match keeps the copy staged for it")
		})
	}
}

func TestShellWord(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"plain/path.jsonl", "plain/path.jsonl"},
		{"a b", `'a b'`},
		{"it's", `'it'\''s'`},
		{"a\x1bb", `a"$(printf '\033')"b`},
		{"\xc2\x9b", `"$(printf '\302')""$(printf '\233')"`},
		{"", "''"},
	} {
		assert.Equal(t, tc.want, shellWord(tc.in), "%q", tc.in)
	}
}

// blobRows is the cat-file --batch output of n blobs of size bytes: one header,
// the body and a newline each. Blob n-1 starts with 'D'.
func fakeBatch(n, size int, stdout io.Writer, beforeBlob func(i int)) error {
	for i := 0; i < n; i++ {
		beforeBlob(i)
		body := bytes.Repeat([]byte{'.'}, size)
		if i == n-1 {
			body[0] = 'D'
		}
		if _, err := fmt.Fprintf(stdout, "%040d blob %d\n%s\n", i, size, body); err != nil {
			return err
		}
	}
	return nil
}

// TestScanBlobsHoldsOneBlobAtATime: with 300 blobs of 64 KiB the scan has seen
// each blob before git has produced the one after next; a scan that read all of
// git's output first would be 300 blobs behind. A dirty blob that comes last is
// still found.
func TestScanBlobsHoldsOneBlobAtATime(t *testing.T) {
	const n, size = 300, 64 << 10
	blobs := make([]string, n)
	for i := range blobs {
		blobs[i] = fmt.Sprintf("%040d", i)
	}
	var visited atomic.Int64
	maxLag := int64(0)
	var found []string
	err := scanBlobs(func(_ io.Reader, stdout io.Writer, args ...string) error {
		assert.Equal(t, []string{"cat-file", "--batch"}, args)
		return fakeBatch(n, size, stdout, func(i int) {
			if lag := int64(i) - visited.Load(); lag > maxLag {
				maxLag = lag
			}
		})
	}, blobs, func(blob string, r io.Reader) error {
		visited.Add(1)
		body, err := io.ReadAll(r)
		if err != nil {
			return err
		}
		if len(body) != size {
			return fmt.Errorf("blob %s has %d bytes", blob, len(body))
		}
		if body[0] == 'D' {
			found = append(found, blob)
		}
		return nil
	})

	require.NoError(t, err)
	assert.Equal(t, []string{blobs[n-1]}, found, "the dirty copy that comes last is found")
	assert.LessOrEqual(t, maxLag, int64(3), "git never runs more than a blob or two ahead of the scan")
}

// TestScanBlobsStopsAtTheFirstError: visit refuses the first blob; the scan
// returns that error without waiting for the other 999 and without a hang.
func TestScanBlobsStopsAtTheFirstError(t *testing.T) {
	const n = 1000
	blobs := make([]string, n)
	for i := range blobs {
		blobs[i] = fmt.Sprintf("%040d", i)
	}
	stop := errors.New("refused")
	var visits int
	var written atomic.Int64
	err := scanBlobs(func(_ io.Reader, stdout io.Writer, _ ...string) error {
		return fakeBatch(n, 1<<10, stdout, func(int) { written.Add(1) })
	}, blobs, func(string, io.Reader) error {
		visits++
		return stop
	})

	assert.ErrorIs(t, err, stop)
	assert.Equal(t, 1, visits)
	assert.Less(t, written.Load(), int64(n), "git was stopped before it wrote everything")
}

// TestScanWithoutGitDefersAndAReadableIndexStillBlocks: with no git that runs
// there is no index to stage into, so the scan reports the index unreadable
// (publication deferred, commit not blocked). An index git reads that holds a
// dirty copy is a refusal.
func TestScanWithoutGitDefersAndAReadableIndexStillBlocks(t *testing.T) {
	f := newBlockFixture(t)
	f.stageIndexOnly(t, "plain", addressRow(10))

	err := refuseDirtyStaged(context.Background(), f.p, gitenv.ActualIndexEnv)
	var refusal *stagedRefusal
	require.ErrorAs(t, err, &refusal, "a readable index with a dirty copy blocks")

	t.Setenv("PATH", t.TempDir())
	err = refuseDirtyStaged(context.Background(), f.p, gitenv.ActualIndexEnv)
	var unreadable *indexUnreadable
	require.ErrorAs(t, err, &unreadable, "git cannot run, so publication is deferred: %v", err)
}
