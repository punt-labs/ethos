package hook

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/punt-labs/ethos/v4/internal/attribute"
	"github.com/punt-labs/ethos/v4/internal/layout"
	"github.com/punt-labs/ethos/v4/internal/resolve"
)

// FetchHandoffRuntimes installs the current platform's pinned bundles for the
// selected handoff policy. The handoff gate does not call it.
func FetchHandoffRuntimes(ctx context.Context, loc resolve.Located, agent string) ([]string, error) {
	bundles, err := handoffRuntimeBundles(loc, agent)
	if err != nil {
		return nil, err
	}
	client := handoffRuntimeHTTPClient()
	var installed []string
	for _, bundle := range bundles {
		if err := bundle.fetch(ctx, client); err != nil {
			return nil, err
		}
		installed = append(installed, bundle.archive)
	}
	return installed, nil
}

// InstallHandoffRuntimeFile verifies a local archive against the selected pin without downloading.
func InstallHandoffRuntimeFile(ctx context.Context, loc resolve.Located, agent, path string) ([]string, error) {
	bundles, err := handoffRuntimeBundles(loc, agent)
	if err != nil {
		return nil, err
	}
	if len(bundles) != 1 {
		return nil, errors.New("--file requires a handoff policy with a single distinct runtime digest")
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("--file requires a regular runtime archive")
	}
	input, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer input.Close()
	bundle := bundles[0]
	if err := bundle.install(ctx, input, "local"); err != nil {
		return nil, err
	}
	return []string{bundle.archive}, nil
}

func handoffRuntimeBundles(loc resolve.Located, agent string) ([]handoffRuntime, error) {
	if agent != "" {
		if err := attribute.ValidateSlug(agent); err != nil {
			return nil, err
		}
	}
	checks, _, err := stageChecksForLocation(loc, agent, "handoff")
	if err != nil {
		return nil, err
	}
	global, err := layout.MachineRoot()
	if err != nil {
		return nil, err
	}
	key := runtime.GOOS + "-" + runtime.GOARCH
	var bundles []handoffRuntime
	seen := make(map[string]int)
	for _, check := range checks {
		if check.InvalidSnapshotSidecar {
			return nil, errors.New(check.InvalidSnapshotSidecarMessage())
		}
		profile := check.WorktreeSnapshot
		if profile == nil || profile.Runtime == nil {
			continue
		}
		platform, ok := profile.Runtime.Platforms[key]
		if !ok {
			return nil, fmt.Errorf("runtime-missing: check %q has no pinned bundle for %s", check.Name, key)
		}
		bundle := newHandoffRuntime(global, platform, agent)
		if i, ok := seen[bundle.archive]; !ok {
			seen[bundle.archive] = len(bundles)
			bundles = append(bundles, bundle)
		} else if bundles[i].platform.URL == "" && bundle.platform.URL != "" {
			bundles[i] = bundle
		}
	}
	if len(bundles) == 0 {
		return nil, errors.New("selected handoff policy declares no runtime bundles")
	}
	return bundles, nil
}

func handoffRuntimeHTTPClient() *http.Client {
	dialer := &net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second, Control: checkHandoffRuntimeAddress}
	transport := &http.Transport{
		DialContext: handoffRuntimeProxyDial(dialer), ForceAttemptHTTP2: true,
		TLSHandshakeTimeout: 10 * time.Second, IdleConnTimeout: 90 * time.Second,
	}
	return &http.Client{
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 || req.URL.Scheme != "https" || req.URL.User != nil {
				return errors.New("runtime asset redirect refused")
			}
			if !runtimeGitHubHost(req.URL) {
				req.Header.Del("Authorization")
			}
			return nil
		},
	}
}

// handoffNonPublicPrefixes are the ranges that netip counts as global unicast
// and not private, but that are not public destinations. 198.18.0.0/15 (RFC
// 2544) is absent on purpose: some local proxies answer DNS from it. So are
// the documentation ranges (RFC 5737, 3849, 9637): they are not routed, so
// they reach no private or translated host.
//
// Each range is built from its numbers, with the CIDR form in the comment.
// SonarCloud's go:S1313 reads a range written as a string as the address of a
// host that could move.
var handoffNonPublicPrefixes = []netip.Prefix{
	handoffPrefix4(8, 0, 0, 0, 0),      // 0.0.0.0/8, RFC 791: this network
	handoffPrefix4(10, 100, 64, 0, 0),  // 100.64.0.0/10, RFC 6598: carrier-grade NAT
	handoffPrefix4(24, 192, 0, 0, 0),   // 192.0.0.0/24, RFC 6890: IETF protocol assignments
	handoffPrefix4(24, 192, 88, 99, 0), // 192.88.99.0/24, RFC 7526: 6to4 relay anycast, deprecated
	handoffPrefix4(4, 240, 0, 0, 0),    // 240.0.0.0/4, RFC 1112: reserved
	handoffPrefix6(96),                 // ::/96, RFC 4291: IPv4-compatible, deprecated
	// The /96 of this range in handoffIPv4Prefixes is judged first. Other
	// layouts put the IPv4 address elsewhere, so the rest is refused.
	handoffPrefix6(48, 0x64, 0xff9b, 1), // 64:ff9b:1::/48, RFC 8215: NAT64 local use
	handoffPrefix6(64, 0x100),           // 100::/64, RFC 6666: discard only
	handoffPrefix6(32, 0x2001),          // 2001::/32, RFC 4380: Teredo
	handoffPrefix6(16, 0x2002),          // 2002::/16, RFC 3056: 6to4
	handoffPrefix6(16, 0x5f00),          // 5f00::/16, RFC 9602: SRv6 SIDs
	handoffPrefix6(10, 0xfec0),          // fec0::/10, RFC 3879: site-local, deprecated
}

// handoffIPv4Prefixes are the ranges whose addresses stand for the IPv4
// address in their last 32 bits. An IPv6-only network with DNS64 reaches an
// IPv4-only host through them, so the IPv4 address decides.
var handoffIPv4Prefixes = []netip.Prefix{
	handoffPrefix6(96, 0x64, 0xff9b),          // 64:ff9b::/96, RFC 6052: NAT64 well-known prefix
	handoffPrefix6(96, 0x64, 0xff9b, 1),       // 64:ff9b:1::/96, RFC 8215: NAT64 local use, /96 layout only
	handoffPrefix6(96, 0, 0, 0, 0, 0xffff, 0), // ::ffff:0:0:0/96, RFC 2765: SIIT IPv4-translated
}

// handoffPrefix4 is the IPv4 range a.b.c.d/bits.
func handoffPrefix4(bits int, a, b, c, d byte) netip.Prefix {
	return netip.PrefixFrom(netip.AddrFrom4([4]byte{a, b, c, d}), bits)
}

// handoffPrefix6 is the IPv6 range whose leading 16-bit groups are given and
// whose remaining groups are zero.
func handoffPrefix6(bits int, groups ...uint16) netip.Prefix {
	var b [16]byte
	for i, g := range groups {
		b[2*i], b[2*i+1] = byte(g>>8), byte(g)
	}
	return netip.PrefixFrom(netip.AddrFrom16(b), bits)
}

func checkHandoffRuntimeAddress(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return err
	}
	if !publicHandoffRuntimeIP(ip) {
		return refusedHandoffRuntimeAddress(ip)
	}
	return nil
}

func refusedHandoffRuntimeAddress(ip netip.Addr) error {
	return fmt.Errorf("runtime asset address is not public: %s", ip)
}

// handoffRuntimeFetchCause keeps the cause of a failed request and drops the
// URL. A release asset redirects to a signed URL, which is a credential.
func handoffRuntimeFetchCause(err error) error {
	var request *url.Error
	if errors.As(err, &request) {
		err = request.Err
	}
	if msg := err.Error(); strings.Contains(msg, "://") || strings.Contains(msg, "?") {
		return errors.New("request failed; detail withheld because it quotes a URL")
	}
	return err
}

func publicHandoffRuntimeIP(ip netip.Addr) bool {
	// Prefix.Contains never matches an address that carries a zone.
	ip = ip.Unmap().WithZone("")
	for _, prefix := range handoffIPv4Prefixes {
		if prefix.Contains(ip) {
			// The embedded address is IPv4, so this recurses once.
			b := ip.As16()
			return publicHandoffRuntimeIP(netip.AddrFrom4([4]byte(b[12:])))
		}
	}
	if !ip.IsGlobalUnicast() || ip.IsPrivate() {
		return false
	}
	for _, prefix := range handoffNonPublicPrefixes {
		if prefix.Contains(ip) {
			return false
		}
	}
	return true
}

func (b handoffRuntime) fetch(ctx context.Context, client *http.Client) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	if err := b.verify(ctx); err == nil {
		return nil
	}
	if b.platform.URL == "" {
		return fmt.Errorf("runtime-missing: no asset URL for %q; %s", b.platform.Bundle, b.remedy())
	}
	assetURL, token := b.platform.URL, ""
	if releaseURL, assetName, ok := runtimeGitHubRelease(assetURL); ok {
		token = runtimeGitHubToken(ctx)
		if token != "" {
			var err error
			assetURL, err = runtimeGitHubAsset(ctx, client, releaseURL, assetName, token)
			if err != nil {
				return err
			}
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, assetURL, nil)
	if err != nil {
		return errors.New("invalid published runtime asset URL")
	}
	if token != "" && runtimeGitHubHost(req.URL) {
		req.Header.Set("Accept", "application/octet-stream")
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("Accept-Encoding", "identity")
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("could not fetch published runtime bundle %q: %w", b.platform.Bundle, handoffRuntimeFetchCause(err))
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("could not fetch published runtime bundle %q: HTTP %d", b.platform.Bundle, resp.StatusCode)
	}
	return b.install(ctx, resp.Body, "published")
}

func (b handoffRuntime) install(ctx context.Context, input io.Reader, source string) error {
	dir := filepath.Dir(b.archive)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	stage, err := os.CreateTemp(dir, layout.DotTempPattern("fetch-runtime"))
	if err != nil {
		return err
	}
	defer os.Remove(stage.Name())
	defer stage.Close()
	h := sha256.New()
	if _, err := io.Copy(&gateHashBudget{ctx: ctx, dst: io.MultiWriter(stage, h), remaining: handoffRuntimeArchiveBytes}, input); err != nil {
		return fmt.Errorf("could not read %s runtime bundle %q: %w", source, b.platform.Bundle, err)
	}
	if actual := hex.EncodeToString(h.Sum(nil)); actual != b.platform.SHA256 {
		return fmt.Errorf("%w (expected SHA-256 %s, got %s)", b.digestMismatch(), b.platform.SHA256, actual)
	}
	if err := errors.Join(stage.Sync(), stage.Close()); err != nil {
		return err
	}
	return os.Rename(stage.Name(), b.archive)
}
