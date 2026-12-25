//go:build linux || darwin

package main

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
)

// serveInstructionsFor in-process, state by state. The built-binary tests in
// serve_instructions_test.go tie each text to the guard; these pin the choice
// itself, including the store-error rule, without a subprocess.
func TestServeInstructionsForChoosesByState(t *testing.T) {
	storeErr := errors.New("repository store cannot be used")
	tests := []struct {
		name     string
		co       *checkout // nil: outside any checkout
		storeErr error
		want     string
	}{
		{"outside a checkout", nil, nil, serveInstructionsOn},
		{"outside a checkout, discovery failed", nil, storeErr, serveInstructionsStoreProblem},
		{"enabled", &checkout{files: []string{".punt-labs/ethos/enabled"}}, nil, serveInstructionsOn},
		{"enabled, store problem", &checkout{files: []string{".punt-labs/ethos/enabled"}}, storeErr, serveInstructionsStoreProblem},
		{"no marker", &checkout{}, nil, serveInstructionsOff},
		{"no marker, store problem stays off", &checkout{}, storeErr, serveInstructionsOff},
		{"legacy gitignore block", &checkout{legacy: true}, nil, serveInstructionsOff},
		{"personal disable", &checkout{files: []string{".punt-labs/local/ethos/disabled"}}, nil, serveInstructionsOffDisabled},
		{"opt-out", &checkout{files: []string{".punt-labs/ethos/opt-out", ".punt-labs/ethos/enabled"}}, nil, serveInstructionsOptOut},
		{"unreadable marker", &checkout{dirs: []string{".punt-labs/ethos/enabled"}}, nil, serveInstructionsUnreadable},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := ""
			if tt.co != nil {
				dir = tt.co.build(t)
			}
			require.Equal(t, tt.want, serveInstructionsFor(dir, tt.storeErr))
		})
	}
}
