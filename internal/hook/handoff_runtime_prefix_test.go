package hook

import (
	"net/netip"
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestHandoffPrefixesMatchTheirCIDR pins every range built from numbers to
// the CIDR form its comment names, in order.
func TestHandoffPrefixesMatchTheirCIDR(t *testing.T) {
	cidrs := func(want ...string) []netip.Prefix {
		out := make([]netip.Prefix, 0, len(want))
		for _, w := range want {
			out = append(out, netip.MustParsePrefix(w))
		}
		return out
	}
	assert.Equal(t, cidrs(
		"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "192.88.99.0/24", "240.0.0.0/4",
		"::/96", "64:ff9b:1::/48", "100::/64", "2001::/32", "2002::/16", "5f00::/16", "fec0::/10",
	), handoffNonPublicPrefixes)
	assert.Equal(t, cidrs("64:ff9b::/96", "64:ff9b:1::/96", "::ffff:0:0:0/96"), handoffIPv4Prefixes)
}
