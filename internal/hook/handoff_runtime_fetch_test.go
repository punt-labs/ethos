package hook

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"testing"

	"github.com/punt-labs/ethos/v4/internal/checkset"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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

		{"NAT64 of a public address", "64:ff9b::8c52:7003", true},
		{"local-use NAT64 of a public address", "64:ff9b:1::8c52:7003", true},
		{"SIIT of a public address", "::ffff:0:140.82.112.3", true},

		{"loopback", "127.0.0.1", false},
		{"NAT64 of loopback", "64:ff9b::7f00:1", false},
		{"NAT64 of carrier-grade NAT", "64:ff9b::6440:1", false},
		{"NAT64 of link-local metadata", "64:ff9b::a9fe:a9fe", false},
		{"SIIT of a private address", "::ffff:0:10.0.0.1", false},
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
			assert.EqualError(t, err, "runtime asset address is not public: "+netip.MustParseAddr(tt.host).String())
		})
	}
}

// A fetch error names its cause, but never a URL or a credential: a release
// asset redirects to a signed URL.
func TestHandoffRuntimeFetchErrorCause(t *testing.T) {
	const token, signature = "token-fixture", "signature-fixture"
	t.Setenv("GH_TOKEN", token)
	refused := func() http.RoundTripper {
		dialer := &net.Dialer{Control: checkHandoffRuntimeAddress}
		return &http.Transport{DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return dialer.DialContext(ctx, network, "10.0.0.1:443")
		}}
	}
	badRedirect := runtimeRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		h := http.Header{"Location": {"https://assets.example/%zz?sig=" + signature}}
		return &http.Response{StatusCode: http.StatusFound, Header: h, Body: io.NopCloser(strings.NewReader("")), Request: req}, nil
	})
	for _, tc := range []struct {
		name, url, want string
		transport       http.RoundTripper
	}{
		{"asset download", "https://assets.example/demo?sig=" + signature,
			"could not fetch published runtime bundle \"demo\": ", refused()},
		{"release lookup", "https://github.com/example/project/releases/download/v1/demo",
			"could not look up GitHub runtime release: ", refused()},
		{"redirect that quotes a URL", "https://assets.example/demo",
			"detail withheld", badRedirect},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := handoffRuntimeHTTPClient()
			client.Transport = tc.transport
			bundle := newHandoffRuntime(t.TempDir(), checkset.SnapshotPlatform{Bundle: "demo", URL: tc.url, SHA256: strings.Repeat("0", 64)}, "")
			err := bundle.fetch(context.Background(), client)
			require.ErrorContains(t, err, tc.want)
			if tc.transport != nil && tc.want != "detail withheld" {
				assert.ErrorContains(t, err, "runtime asset address is not public: 10.0.0.1")
			}
			for _, secret := range []string{token, signature, "Authorization", "://"} {
				assert.NotContains(t, err.Error(), secret)
			}
		})
	}
}

type runtimeRoundTripFunc func(*http.Request) (*http.Response, error)

func (f runtimeRoundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestPinHandoffRuntimeTargetsNamesTheRefusedAddress(t *testing.T) {
	lookup := func(context.Context, string, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("64:ff9b::a00:1")}, nil
	}
	_, err := pinHandoffRuntimeTargets(context.Background(), "assets.example:443", lookup)
	assert.EqualError(t, err, "runtime asset address is not public: 64:ff9b::a00:1")
}
