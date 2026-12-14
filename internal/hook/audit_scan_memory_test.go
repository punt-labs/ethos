package hook

import (
	"fmt"
	"io"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestScanBlobsMemoryDoesNotScaleWithTheBlob: a blob of 32 MiB of short rows is
// read row by row. The scan used to allocate a buffer of the blob's reported
// size before reading it.
func TestScanBlobsMemoryDoesNotScaleWithTheBlob(t *testing.T) {
	const rows, rowLen = 1 << 19, 64 // 32 MiB
	row := make([]byte, rowLen)
	for i := range row {
		row[i] = '.'
	}
	row[rowLen-1] = '\n'
	size := rows * rowLen
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)

	err := scanBlobs(func(_ io.Reader, stdout io.Writer, _ ...string) error {
		if _, err := fmt.Fprintf(stdout, "%040d blob %d\n", 1, size); err != nil {
			return err
		}
		for i := 0; i < rows; i++ {
			if _, err := stdout.Write(row); err != nil {
				return err
			}
		}
		_, err := stdout.Write([]byte("\n"))
		return err
	}, []string{fmt.Sprintf("%040d", 1)}, visitRows(func(raw []byte) (bool, error) { return false, nil }))

	require.NoError(t, err)
	runtime.ReadMemStats(&after)
	assert.Less(t, after.TotalAlloc-before.TotalAlloc, uint64(size/4), "allocation is bounded by a row, not the blob")
}

func visitRows(fn func(raw []byte) (bool, error)) func(string, io.Reader) error {
	return func(_ string, body io.Reader) error { return eachRow(body, fn) }
}

// TestEachRowSplitsLinesOfAnyLength: rows longer than the read buffer arrive
// whole, blank lines are skipped, and a last row with no newline is seen.
func TestEachRowSplitsLinesOfAnyLength(t *testing.T) {
	long := strings.Repeat("x", 10000)
	var got []string
	err := eachRow(strings.NewReader("a\n\n"+long+"\nb"), func(raw []byte) (bool, error) {
		got = append(got, string(raw))
		return false, nil
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"a", long, "b"}, got)

	n := 0
	require.NoError(t, eachRow(strings.NewReader("a\nb\nc\n"), func([]byte) (bool, error) { n++; return n == 2, nil }))
	assert.Equal(t, 2, n, "fn stops the scan")
}
