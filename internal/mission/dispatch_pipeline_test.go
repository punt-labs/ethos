package mission

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A mission dispatched with a run's pipeline ID may claim files that run's
// open stages claim, as a successor to a failed stage must; the same claim
// without the ID, or with another run's, is refused.
func TestDispatch_PipelineIDExemptsOverlapWithThatRun(t *testing.T) {
	s := testStore(t)
	sources := sourcesFor("djb")
	// A run's stage, stored as instantiate stores it: a dispatch may only
	// join a run that exists.
	first := dispatchSpec().Contract()
	first.Pipeline = "run-1"
	require.NoError(t, s.ApplyServerFields(&first, time.Now(), sources))
	require.NoError(t, s.Create(&first))

	successor := dispatchSpec()
	successor.Pipeline = "run-1"
	successor.DependsOn = []string{first.MissionID}
	got, err := Dispatch(s, sources, successor, time.Now())
	require.NoError(t, err)
	assert.Equal(t, "run-1", got.Pipeline)
	assert.Equal(t, []string{first.MissionID}, got.DependsOn)

	stored, err := s.Load(got.MissionID)
	require.NoError(t, err)
	assert.Equal(t, "run-1", stored.Pipeline)
	assert.Equal(t, []string{first.MissionID}, stored.DependsOn)

	other := dispatchSpec().Contract()
	other.Pipeline, other.WriteSet = "run-2", []string{"other/"}
	require.NoError(t, s.ApplyServerFields(&other, time.Now(), sources))
	require.NoError(t, s.Create(&other))

	for name, pipeline := range map[string]string{"none": "", "other run": "run-2"} {
		t.Run(name, func(t *testing.T) {
			spec := dispatchSpec()
			spec.Pipeline = pipeline
			_, err := Dispatch(s, sources, spec, time.Now())
			require.Error(t, err)
			assert.Contains(t, err.Error(), "write_set conflict")
		})
	}
}

func TestDispatchSpec_ValidateRejectsBadPipelineAndDependsOn(t *testing.T) {
	for name, mut := range map[string]func(*DispatchSpec){
		"pipeline":   func(d *DispatchSpec) { d.Pipeline = "Not A Slug" },
		"depends_on": func(d *DispatchSpec) { d.DependsOn = []string{"m-2026-12-25-001", "bogus"} },
	} {
		t.Run(name, func(t *testing.T) {
			d := dispatchSpec()
			mut(&d)
			err := d.Validate()
			require.Error(t, err)
			assert.Contains(t, err.Error(), name)
		})
	}
}

func TestDispatchSpec_ContractCopiesDependsOn(t *testing.T) {
	deps := []string{"m-2026-12-25-001"}
	d := dispatchSpec()
	d.Pipeline, d.DependsOn = "run-1", deps
	c := d.Contract()
	assert.Equal(t, "run-1", c.Pipeline)
	assert.Equal(t, deps, c.DependsOn)
	c.DependsOn[0] = "changed"
	assert.Equal(t, "m-2026-12-25-001", deps[0], "the contract must not alias the caller's depends_on")
}
