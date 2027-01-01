//go:build !windows

package mission

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// An overlap is only a note for a later stage, and must not hide the other
// reasons next would refuse it forever.
func TestCheckPipelineMissions_OverlapDoesNotHideALaterStagesOtherRefusals(t *testing.T) {
	binding := []EvaluatorRole{{Name: "engineering/go-specialist"}}
	s := testStore(t).WithRoleLister(&mapRoleLister{m: map[string][]EvaluatorRole{"same": binding, "e": binding}})
	p, contracts := expandedTwoStage(t)
	storeRival(t, s, contracts[1], []string{"x/b.go"})
	contracts[1].Worker = "same"

	err := CheckPipelineMissions(s, sourcesFor("e"), p, contracts, time.Now())
	require.Error(t, err)
	assert.Contains(t, err.Error(), `stage "b"`)
	assert.Contains(t, err.Error(), "engineering/go-specialist")
}
