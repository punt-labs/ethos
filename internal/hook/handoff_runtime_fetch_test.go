package hook

import (
	"net"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestCheckHandoffRuntimeAddress(t *testing.T) {
	tests := []struct {
		name    string
		host    string
		allowed bool
	}{
		{"public IPv4", "140.82.112.3", true},
		{"public IPv6", "2606:50c0:8000::154", true},
		{"public IPv4 mapped into IPv6", "::ffff:140.82.112.3", true},
		// Some local proxies answer DNS from 198.18.0.0/15, so refusing it
		// breaks them.
		{"benchmarking range used by local proxies", "198.18.0.1", true},
		// Documentation ranges are not routed, so refusing them stops no attack.
		// The filter refuses addresses that reach a private or translated host.
		{"documentation TEST-NET-1", "192.0.2.1", true},
		{"documentation TEST-NET-2", "198.51.100.1", true},
		{"documentation TEST-NET-3", "203.0.113.1", true},
		{"documentation IPv6", "2001:db8::1", true},
		{"documentation IPv6 3fff", "3fff::1", true},

		{"loopback", "127.0.0.1", false},
		{"private", "10.0.0.1", false},
		{"carrier-grade NAT", "100.64.0.1", false},
		{"IPv4-mapped private", "::ffff:10.0.0.1", false},
		{"IPv4-mapped reserved", "::ffff:240.0.0.1", false},
		{"NAT64 well-known prefix", "64:ff9b::a00:1", false},
		{"NAT64 well-known prefix with a zone", "64:ff9b::a00:1%eth0", false},
		{"NAT64 local-use prefix", "64:ff9b:1::a00:1", false},
		{"6to4", "2002:a00:1::1", false},
		{"Teredo", "2001:0:a00:1::1", false},
		{"site-local", "fec0::1", false},
		{"IETF protocol assignments", "192.0.0.1", false},
		{"reserved class E", "240.0.0.1", false},
		{"this network", "0.1.2.3", false},
		{"IPv6 loopback", "::1", false},
		{"IPv6 unspecified", "::", false},
		{"IPv4-compatible private", "::10.0.0.1", false},
		{"IPv4-compatible low address", "::a00:1", false},
		{"discard-only", "100::1", false},
		{"6to4 relay anycast", "192.88.99.1", false},
		{"SRv6 SIDs", "5f00::1", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := checkHandoffRuntimeAddress("tcp", net.JoinHostPort(tt.host, "443"), nil)
			if tt.allowed {
				assert.NoError(t, err, tt.host)
				return
			}
			assert.EqualError(t, err, "runtime asset address is not public", tt.host)
		})
	}
}
