package mcp

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/punt-labs/ethos/v4/internal/attribute"
	"github.com/punt-labs/ethos/v4/internal/identity"
)

// StoreErr reports the error the handler was built with, which ethos serve
// reads to choose its server instructions.
func TestHandlerStoreErr(t *testing.T) {
	assert.NoError(t, testHandler(t).StoreErr(), "a handler built without a store error reports none")

	want := errors.New("constructing repository ADR store: collision")
	s := identity.NewStore(t.TempDir())
	root := s.Root()
	h := NewHandlerWithOptions(s,
		attribute.NewStore(root, attribute.Talents),
		attribute.NewStore(root, attribute.Personalities),
		attribute.NewStore(root, attribute.WritingStyles),
		WithStoreError(want),
	)
	require.ErrorIs(t, h.StoreErr(), want)
}
