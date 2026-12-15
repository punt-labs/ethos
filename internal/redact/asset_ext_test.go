package redact

import (
	"sort"
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestAssetExtSetIsPinned: a scale-suffix name such as icon@2x.png is exempt from
// the address pass only because its final label is not a delegated top-level
// domain, so no such name can be a deliverable address. Any change to the set
// must be a deliberate one.
func TestAssetExtSetIsPinned(t *testing.T) {
	want := []string{"avif", "bmp", "gif", "ico", "jpeg", "jpg", "pdf", "png", "svg", "tiff", "webp"}
	var got []string
	for e := range assetExt {
		got = append(got, e)
	}
	sort.Strings(got)
	assert.Equal(t, want, got,
		"assetExt may only hold names that are not delegated top-level domains: check the IANA root zone list before adding one, and update this test with it")
}
