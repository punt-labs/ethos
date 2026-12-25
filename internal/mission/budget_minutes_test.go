package mission

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

func TestBudgetMinutes_Validate(t *testing.T) {
	for _, tc := range []struct {
		name    string
		minutes int
		wantErr string
	}{
		{"unset", 0, ""},
		{"positive", 90, ""},
		{"negative", -5, "budget.minutes -5 must be positive"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := validContract()
			c.Budget.Minutes = tc.minutes
			err := c.Validate()
			if tc.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantErr)
		})
	}
}

// Minutes is written as `minutes` when set and omitted when not, so a
// contract that never set it reads back byte for byte as before.
func TestBudgetMinutes_YAML(t *testing.T) {
	b := Budget{Rounds: 2, ReflectionAfterEach: true}
	out, err := yaml.Marshal(b)
	require.NoError(t, err)
	assert.NotContains(t, string(out), "minutes")

	b.Minutes = 45
	out, err = yaml.Marshal(b)
	require.NoError(t, err)
	assert.Contains(t, string(out), "minutes: 45")

	var back Budget
	require.NoError(t, yaml.Unmarshal(out, &back))
	assert.Equal(t, b, back)
}

func TestDispatch_BudgetMinutes(t *testing.T) {
	s := testStore(t)
	spec := dispatchSpec()
	spec.BudgetMinutes = 60
	got, err := Dispatch(s, sourcesFor("djb"), spec, time.Now())
	require.NoError(t, err)
	assert.Equal(t, 60, got.Budget.Minutes)

	stored, err := s.Load(got.MissionID)
	require.NoError(t, err)
	assert.Equal(t, 60, stored.Budget.Minutes)
}

func TestDispatchSpec_ValidateRejectsNegativeMinutes(t *testing.T) {
	spec := dispatchSpec()
	spec.BudgetMinutes = -1
	err := spec.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "budget_minutes")
}
