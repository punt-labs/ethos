package main

import (
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"runtime"

	"github.com/punt-labs/ethos/v4/internal/ui"
	"github.com/spf13/cobra"
)

var uiPort int

var uiCmd = &cobra.Command{
	Use:   "ui",
	Short: "Open the traceability dashboard in a browser",
	Long: `Start a localhost HTTP server that renders mission contracts,
delegation records, and audit trails as an interactive web UI.
Opens the default browser automatically. Ctrl-C stops the server.

The UI is read-only — it never modifies on-disk state.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		return runUI()
	},
}

func init() {
	uiCmd.Flags().IntVar(&uiPort, "port", 0, "Port to listen on (default: random free port)")
	rootCmd.AddCommand(uiCmd)
}

// browserLauncher names the program that opens a URL on goos, or "" when
// ethos knows none. The macOS one is a fixed system path, so no directory
// earlier in PATH can supply another program named open.
func browserLauncher(goos string) string {
	switch goos {
	case "darwin":
		return "/usr/bin/open"
	case "linux":
		return "xdg-open"
	}
	return ""
}

func runUI() (uiErr error) {
	loc := currentRoots()
	if loc.CheckoutErr != nil {
		return fmt.Errorf("ethos ui: locating the checkout: %w", loc.CheckoutErr)
	}
	repoRoot := loc.Checkout
	if repoRoot == "" {
		return fmt.Errorf("ethos ui must run inside a repo (no .git found)")
	}
	// storeRoot resolves the mission store through the git common dir, so the
	// dashboard shows the main work tree's missions when run from a linked
	// worktree (CR#2). Take it VERBATIM — no fallback to repoRoot. repoRoot
	// (CheckoutRootIfAny, requireStore=false) would re-accept an ETHOS_REPO_ROOT
	// that StoreRootIfAny deliberately refused (F1 fail-closed), resurrecting
	// the very override the store resolver rejected (Bugbot MED on PR #370,
	// same class as tierBStoreRoot's dropped Getwd fallback). When the store
	// root cannot be resolved — a refused override — fail loud rather than
	// serve a repo-scoped dashboard off a relative or wrong tree.
	if err := loc.StoreFailure(); err != nil {
		return fmt.Errorf("ui: cannot resolve the mission store root: %w", err)
	}
	storeRoot := loc.Store
	if storeRoot == "" {
		return fmt.Errorf("ui: cannot resolve the mission store root: not inside a repository")
	}

	srv, err := ui.NewServer(repoRoot, storeRoot)
	if err != nil {
		return fmt.Errorf("creating UI server: %w", err)
	}

	addr := fmt.Sprintf("127.0.0.1:%d", uiPort)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("listening on %s: %w", addr, err)
	}

	url := fmt.Sprintf("http://%s", ln.Addr()) // NOSONAR: a loopback-only listener; no certificate exists for 127.0.0.1
	stopLogging := beginServerLogging(processLogger)
	defer func() { stopLogging(uiErr) }()
	fmt.Fprintf(os.Stdout, "ethos ui: %s\n", url)

	if launcher := browserLauncher(runtime.GOOS); launcher != "" {
		// NOSONAR below: on Linux xdg-open has no one fixed location, so it is
		// found on the user's own PATH; the URL is this process's loopback
		// address, never input.
		if err := exec.Command(launcher, url).Start(); err != nil { // NOSONAR
			fmt.Fprintf(os.Stderr, "ethos ui: could not open a browser (%v); open %s yourself\n", err, url)
		}
	}

	// Graceful shutdown on Ctrl-C.
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt)
	go func() {
		<-sig
		fmt.Fprintln(os.Stderr, "\nethos ui: shutting down")
		_ = ln.Close()
	}()

	if err := http.Serve(ln, srv); err != nil {
		if opErr, ok := err.(*net.OpError); ok && opErr.Op == "accept" {
			return nil // listener closed by signal handler
		}
		return err
	}
	return nil
}
