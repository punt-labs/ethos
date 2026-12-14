package doctor

import (
	"errors"
	"io/fs"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/punt-labs/ethos/v4/internal/autorepair"
)

// stampProblem names why a stamp is not current, and says nothing for a current one.
func TestStampProblemNamesWhyAStampIsNotCurrent(t *testing.T) {
	assert.Contains(t, stampProblem("global", autorepair.Stamp{}, fs.ErrNotExist), "no layout stamp for the global store")
	assert.Contains(t, stampProblem("repository", autorepair.Stamp{}, errors.New("bad yaml")), "the repository layout stamp is unreadable: bad yaml")
	assert.Contains(t, stampProblem("repository", autorepair.Stamp{Version: autorepair.LayoutVersion - 1}, nil), "not v")
	assert.Empty(t, stampProblem("global", autorepair.Stamp{Version: autorepair.LayoutVersion}, nil))
}
