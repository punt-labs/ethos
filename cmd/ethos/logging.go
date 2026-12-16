package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/punt-labs/ethos/v4/internal/diagnostic"
	"github.com/spf13/cobra"
)

var processLogger = diagnostic.Discard()
var processUsage *diagnostic.Usage

// usageCommands is the binary's command tree, kept for the MCP server's capture.
var usageCommands []diagnostic.Command
var finishProcess = func(int, error) {}
var serverLogMu sync.Mutex
var stopServerOnSignal func()

func startLogging() {
	command := rootCmd
	if found, _, _ := rootCmd.Find(os.Args[1:]); found != nil {
		command = found
	}
	path := strings.TrimPrefix(command.CommandPath(), "ethos ")
	if path == "hook stdin-watchdog" || isLiveApprovalCommand(command.CommandPath()) {
		processLogger = diagnostic.Discard()
		processUsage = nil
		finishProcess = func(int, error) {}
		return
	}
	role := "cli"
	top := command
	for top.HasParent() && top.Parent().HasParent() {
		top = top.Parent()
	}
	switch top.Name() {
	case "serve":
		role = "mcp"
	case "hook":
		role = "hook"
	case "ui":
		role = "ui"
	}
	logger, closeLog, err := diagnostic.Open(role)
	if err != nil {
		fmt.Fprintln(os.Stderr, "ethos: private diagnostics unavailable")
	}
	processLogger = logger
	var commands []diagnostic.Command
	var collect func(*cobra.Command)
	collect = func(cmd *cobra.Command) {
		commands = append(commands, diagnostic.Command(strings.TrimPrefix(cmd.CommandPath(), "ethos ")))
		for _, child := range cmd.Commands() {
			collect(child)
		}
	}
	collect(rootCmd)
	usageCommands = commands
	// The MCP server builds its usage capture once its tools are registered
	// (startUsageForServer): its tool and action enums come from them.
	if role != "mcp" {
		processUsage = diagnostic.NewUsage(logger.With("component", "ethos.telemetry"), commands, nil)
	}
	ctx := diagnostic.WithLogger(context.Background(), logger)
	var hookInvocation *diagnostic.HookInvocation
	if role == "hook" {
		ctx, hookInvocation = diagnostic.WithHookInvocation(ctx)
	}
	rootCmd.SetContext(ctx)
	started := time.Now()
	termination := newTerminationWatcher(role)
	var once sync.Once
	finishProcess = func(code int, err error) {
		once.Do(func() {
			termination.Close()
			if role == "cli" || role == "hook" {
				outcome := "completed"
				if code != 0 {
					outcome = "failed"
				}
				attrs := []any{"command", path, "outcome", outcome, "exit_code", code, "duration_ms", time.Since(started).Milliseconds()}
				if err != nil {
					attrs = append(attrs, "error_type", diagnostic.ErrorType(err))
				}
				if hookInvocation != nil {
					attrs = append(attrs, hookInvocation.Attrs()...)
				}
				logger.Info("Invocation finished", attrs...)
			}
			if role != "mcp" {
				processUsage.Invocation(role, diagnostic.Invocation{Command: diagnostic.Command(path), ExitCode: code, Duration: time.Since(started)})
			}
			// Only feature-use counts a feature: pre-tool-use sees the same
			// Skill call, and counting it there too would count one use twice.
			if hookInvocation != nil && path == "hook feature-use" {
				processUsage.FeatureUse(hookInvocation.Feature())
			}
			processUsage.Close()
			closeLog()
		})
	}
	termination.Start(finishProcess)
}

func exitProcess(code int, err error) {
	finishProcess(code, err)
	os.Exit(code)
}

func logServerStop(logger *slog.Logger, started time.Time, err error) {
	reason := "completed"
	if err != nil {
		reason = "failed"
	}
	recordServerStop(logger, started, reason, err)
}

func recordServerStop(logger *slog.Logger, started time.Time, reason string, err error) {
	logger.Info("Server stopped", "reason", reason, "error_type", diagnostic.ErrorType(err), "duration_ms", time.Since(started).Milliseconds())
}

func beginServerLogging(logger *slog.Logger) func(error) {
	serverLogMu.Lock()
	defer serverLogMu.Unlock()
	started := time.Now()
	var once sync.Once
	stopServerOnSignal = func() {
		once.Do(func() { recordServerStop(logger, started, "signal", nil) })
	}
	logger.Info("Server started")
	return func(err error) { once.Do(func() { logServerStop(logger, started, err) }) }
}

func logServerTermination() {
	serverLogMu.Lock()
	stop := stopServerOnSignal
	serverLogMu.Unlock()
	if stop != nil {
		stop()
	}
}
