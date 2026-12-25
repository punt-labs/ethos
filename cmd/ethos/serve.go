package main

import (
	"errors"
	"fmt"
	"os"

	"path/filepath"

	"github.com/punt-labs/ethos/v4/internal/adr"
	"github.com/punt-labs/ethos/v4/internal/attribute"
	"github.com/punt-labs/ethos/v4/internal/layout"
	"github.com/punt-labs/ethos/v4/internal/mcp"
	"github.com/punt-labs/ethos/v4/internal/resolve"

	"github.com/mark3labs/mcp-go/server"
)

func runServeImpl(opencodeSessionMetadata bool) (serveErr error) {
	loc := locateServeStore()
	globalRoot, err := layout.MachineRoot()
	if err != nil {
		return fmt.Errorf("cannot determine home directory: %w", err)
	}
	if loc.Err != nil {
		fmt.Fprintf(os.Stderr, "ethos serve: %v; guarded tools refuse writes (and, for identity, ADRs, and a bundle or policy failure, reads) until it is repaired\n", loc.Err)
	}
	metadata := mcp.WithOpenCodeSessionMetadata(opencodeSessionMetadata)
	// The handler is built first so the instructions see every store error,
	// including one found while building the stores (an ADR store collision
	// when the checkout is rooted at HOME), not only the location's.
	h := buildServeHandler(globalRoot, loc, metadata)

	var s *server.MCPServer
	hooks := toolLoggingHooks(processLogger, func(name string) *server.ServerTool { return s.GetTool(name) })
	s = server.NewMCPServer(
		"ethos",
		// resolveVersion, not the raw `version` var: `version` is only
		// non-empty when the Makefile's ldflags set it (main.go,
		// ethos-vqbk), and this server is exactly as reachable from a
		// `go install`-built binary as `ethos version` is.
		resolveVersion(),
		server.WithToolCapabilities(true),
		server.WithHooks(hooks),
		server.WithInstructions(serveInstructionsFor(loc.Checkout, h.StoreErr())),
	)
	// The store is located again on every tool call, and the stores rebuilt
	// when the answer changes: repairing .git, entering a repository, or a
	// store created by enable or setup takes effect without a restart.
	h.RelocateStore(loc, locateServeStore, func(loc mcp.StoreLocation) *mcp.Handler {
		return buildServeHandler(globalRoot, loc, metadata)
	})
	h.RegisterTools(s)
	startUsageForServer(s)
	stopLogging := beginServerLogging(processLogger)
	defer func() { stopLogging(serveErr) }()

	if err := server.ServeStdio(s); err != nil {
		return fmt.Errorf("MCP server error: %w", err)
	}
	return nil
}

// locateServeStore is where the repository is for the working directory now,
// located once (locateRoots): the store root, its .punt-labs/ethos, the
// checkout, and why any of them cannot be located. Outside any repository the
// roots are "" and there is no error; any other failure — a dangling store
// symlink included — is the error.
func locateServeStore() mcp.StoreLocation {
	r := locateRoots()
	err := r.Err()
	if err == nil {
		// A bundle or policy that cannot be honoured is told the same way: reads
		// carry its note, writes refuse (they would land in the wrong layer).
		err = r.configIssue()
	}
	loc := mcp.StoreLocation{
		Root: r.Store, EthosRoot: r.Ethos, Checkout: r.Checkout,
		Err: err,
	}
	if r.Config != nil {
		loc.Config = *r.Config
		loc.HasConfig = true
	}
	return loc
}

// locatedFrom is the located repository a StoreLocation describes, as the
// stores and the repair gate consume it. A policy failure keeps the store:
// its layer is used, without the policy.
func locatedFrom(loc mcp.StoreLocation) resolve.Located {
	var cfg *resolve.RepoConfig
	if loc.HasConfig {
		snapshot := loc.Config
		cfg = &snapshot
	}
	located := resolve.Located{Store: loc.Root, Ethos: loc.EthosRoot, Checkout: loc.Checkout, Config: cfg, StoreErr: loc.Err}
	var ce *resolve.ConfigError
	if errors.As(loc.Err, &ce) && ce.Policy {
		located.StoreErr = nil
	}
	return located
}

// buildServeHandler builds the MCP handler with every store built from loc,
// the one location it was triggered with: nothing here locates again. A
// non-nil loc.Err makes the guarded tools refuse writes; their reads carry a
// note that they come from the global store only, except identity and ADRs (every method
// refuses) and a bundle or policy failure (every guarded read and write
// refuses). Doctor and session are unguarded; ethos serve is a command that handles the
// error itself, so its constructors take the global stores for it. extra options
// (the OpenCode session metadata opt-in) are applied to every handler built, so a
// relocated handler keeps them.
func buildServeHandler(globalRoot string, loc mcp.StoreLocation, extra ...mcp.Option) *mcp.Handler {
	storeErr := loc.Err
	located := locatedFrom(loc)
	cmdRoots.Store(&repoRoots{Located: located, Global: true})
	is := identityStore()
	talents := layeredAttributeStore(is, attribute.Talents)
	personalities := layeredAttributeStore(is, attribute.Personalities)
	writingStyles := layeredAttributeStore(is, attribute.WritingStyles)
	legacyADRDir := filepath.Join(globalRoot, "adrs")
	adrStore := adr.NewStore(legacyADRDir)
	if storeErr == nil && located.Store != "" {
		policy, err := located.Layout()
		if err == nil {
			adrStore, err = adr.NewRepositoryStore(policy, legacyADRDir)
		}
		if err != nil {
			storeErr = fmt.Errorf("constructing repository ADR store: %w", err)
		}
	}
	// MCP shares one Store instance across every mission tool method
	// (create, list, show, close, reflect, advance, reflections). A
	// `mission create` call made via MCP must see the same role-
	// overlap gate as the CLI, so wire the lister here — the read-only
	// methods don't use it, but they still resolve against the same
	// store.
	opts := []mcp.Option{
		mcp.WithSessionStore(sessionStore()),
		mcp.WithRoleStore(layeredRoleStore(is)),
		mcp.WithTeamStore(layeredTeamStore(is)),
		mcp.WithMissionStore(missionStoreForCreate()),
		mcp.WithADRStore(adrStore),
		// Vendor gets its own full-chain stores for the same reason the
		// CLI does: it copies from global into the repo layer.
		mcp.WithVendorRunner(vendorRunner()),
	}
	if storeErr != nil {
		opts = append(opts, mcp.WithStoreError(storeErr))
	}
	opts = append(opts, mcp.WithEnsure(ensureForServe))
	opts = append(opts, extra...)
	return mcp.NewHandlerWithOptions(is, talents, personalities, writingStyles, opts...)
}
