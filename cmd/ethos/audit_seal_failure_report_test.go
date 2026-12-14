//go:build linux || darwin

package main

import (
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/punt-labs/ethos/v4/internal/audit"
)

// TestStandaloneSealReportsWhatASucceededStreamFoundWhenAnotherFails: a stream
// that sealed found a row HEAD holds that the guard now flags. Another stream
// fails. The standalone seal exits 2, and it still shows that notice.
func TestStandaloneSealReportsWhatASucceededStreamFoundWhenAnotherFails(t *testing.T) {
	p, root := stateRepo(t)
	writeFile(t, filepath.Join(root, "base.txt"), "base\n")
	commitPlain(t, root, "base.txt")
	dirty := `{"ts":"` + audit.FormatLineTS(1000) + `","session":"okay","tool":"Grep","tool_input":{"pattern":"mail ` + withheldAddr + `"},"record":"full"}`
	published := filepath.Join(p.CheckoutRecordRoot(), "sessions", "2026-12-14-okay", audit.SessionChunkFile(1000, 1000))
	writeFile(t, published, dirty+"\n")
	gitIn(t, root, "add", "-f", "--", filepath.ToSlash(relTo(t, root, published)))
	gitIn(t, root, "commit", "-q", "-m", "an earlier release published it")

	broken := audit.Stream{Namespace: audit.SessionNS, Session: "fixture"}
	dir, err := audit.ArchiveDir(p, broken, "2026-11-04")
	require.NoError(t, err)
	require.NoError(t, audit.WriteLocalAtomic(p, filepath.Join(dir, audit.SessionChunkFile(100, 100)), []byte("corrupt\n")))

	cmd := exec.Command(ethosBinary, "audit", "seal")
	cmd.Dir = root
	out, err := cmd.CombinedOutput()

	var exit *exec.ExitError
	require.ErrorAs(t, err, &exit, "%s", out)
	assert.Equal(t, 2, exit.ExitCode(), "%s", out)
	assert.Contains(t, string(out), "published before the current guard", "the notice of the stream that succeeded is shown")
}
