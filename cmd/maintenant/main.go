// Copyright 2026 Benjamin Touchard (Kolapsis)
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/kolapsis/maintenant/internal/agent"
	"github.com/kolapsis/maintenant/internal/app"
	"github.com/kolapsis/maintenant/internal/commercial"
	_ "github.com/kolapsis/maintenant/internal/kubernetes"
	"github.com/kolapsis/maintenant/internal/mcp"
	"github.com/kolapsis/maintenant/internal/resource"
	"github.com/kolapsis/maintenant/internal/trust"
)

var (
	version      = "dev"
	commit       = "unknown"
	buildDate    = "unknown"
	publicKeyB64 = ""
	demoMode     = ""
)

// defaultAgentDataDir is where an agent keeps its identity and liveness file
// when MAINTENANT_DATA_DIR is unset.
const defaultAgentDataDir = "/var/lib/maintenant"

func main() {
	if len(os.Args) > 1 && os.Args[1] == "healthcheck" {
		os.Exit(runHealthcheck())
	}

	args := os.Args[1:]

	// --mcp-stdio is a mode, not a configuration option: it is read here and
	// dropped from the args so the flag registry never sees an unknown flag.
	mcpStdio := len(args) > 0 && args[0] == "--mcp-stdio"
	if mcpStdio {
		args = args[1:]
	}

	answerHelpOrVersion(args)
	cfg, visited := loadConfig(args)

	logOutput := os.Stdout
	if mcpStdio {
		logOutput = os.Stderr
	}
	logger := slog.New(slog.NewJSONHandler(logOutput, &slog.HandlerOptions{
		Level: slogLevelFrom(cfg.LogLevel),
	}))
	if mcpStdio {
		runMCPStdio(cfg, logger)
		return
	}

	if cfg.MultiHost.InsecureSkipVerify {
		logger.Warn("insecure TLS verification disabled — do not use in production")
	}
	logger.Info("maintenant starting", "version", version, "commit", commit, "build_date", buildDate, "mode", cfg.Mode)
	if cfg.DemoMode {
		logger.Info("demo mode enabled: instance is read-only")
	}

	warnIgnoredSettings(cfg, logger)
	validateStartup(cfg, logger)

	// --copy-store-to runs the copy and exits: the binary has
	// no subcommands and this feature does not introduce any.
	if target := visited["copy-store-to"]; target != "" {
		if cfg.Mode == "agent" {
			logger.Error("--copy-store-to is not accepted in agent mode",
				"fix", "an agent has no server data set to carry")
			os.Exit(copyExitAgentBad)
		}
		root, err := app.ResolveStateRoot(cfg)
		if err != nil {
			logger.Error("invalid state directory", "error", err)
			os.Exit(1)
		}
		os.Exit(runCopy(root.DBPath, target, visited["yes"] == "true", os.Stdout, os.Stdin, logger))
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if cfg.Mode == "agent" {
		runAgent(ctx, cfg, logger)
		return
	}
	runServer(ctx, cfg, logger)
}

// answerHelpOrVersion prints --help or --version and exits, before the logger
// exists, so slog JSON does not land in the middle of human-readable output.
func answerHelpOrVersion(args []string) {
	for _, arg := range args {
		switch arg {
		case "--help", "-h":
			cfg := app.ConfigFromEnv()
			app.PrintHelp(os.Stdout, cfg)
			os.Exit(0)
		case "--version", "-v":
			fmt.Printf("maintenant version %s commit %s build %s\n", version, commit, buildDate)
			os.Exit(0)
		}
	}
}

// loadConfig builds the configuration from the environment then the flags, exiting 2 on an unknown flag or a bad value.
func loadConfig(args []string) (app.Config, map[string]string) {
	// One parser for every option: app.Registry holds the flag, its environment
	// variable and how it lands in Config, so --help cannot advertise a flag the
	// binary would then refuse. Unknown flag or bad value exits 2.
	visited, err := app.ParseFlagsOrDie(args)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(2)
	}

	// A flag replaces its variable before the environment is read, so one parser judges both.
	for _, spec := range app.Registry {
		if v, ok := visited[spec.FlagName]; ok && !spec.NoEnv {
			if err := os.Setenv(spec.EnvName, v); err != nil {
				fmt.Fprintf(os.Stderr, "error: flag --%s: %v\n", spec.FlagName, err)
				os.Exit(2)
			}
		}
	}

	fromEnv := app.ConfigFromEnv()
	cfg := fromEnv
	cfg.Version = version
	cfg.Commit = commit
	cfg.BuildDate = buildDate
	cfg.PublicKeyB64 = publicKeyB64
	cfg.DemoMode = demoMode == "true"
	if err := app.MergeArgsIntoConfig(&cfg, visited); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(2)
	}
	// A flag value the environment parser normalised or replaced by its default must not come back through the merge.
	cfg.Mode = fromEnv.Mode
	cfg.Retention = fromEnv.Retention
	cfg.MultiHost.AgentRateLimitPerSecond = fromEnv.MultiHost.AgentRateLimitPerSecond
	cfg.MultiHost.AgentStaleThresholdSeconds = fromEnv.MultiHost.AgentStaleThresholdSeconds
	return cfg, visited
}

func runMCPStdio(cfg app.Config, logger *slog.Logger) {
	if cfg.Mode == "agent" {
		logger.Error("--mcp-stdio is not accepted in agent mode", "fix", "run it against the server")
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	err := mcp.Relay(ctx, mcp.SocketPath(cfg.DBPath), os.Stdin, os.Stdout)
	stop()
	if err != nil {
		logger.Error("MCP stdio relay failed", "error", err)
		os.Exit(1)
	}
}

func warnIgnoredSettings(cfg app.Config, logger *slog.Logger) {
	for _, s := range cfg.InvalidSettings {
		logger.Warn("setting is not a usable value, the default is used instead",
			"variable", s.Name, "value", s.Raw, "default", s.Default,
			"accepted", "a positive Go duration such as 30m or 48h (no day unit), or a positive whole number")
	}
	for _, s := range cfg.MistypedBooleans {
		logger.Warn("boolean setting is not a recognised value and is read as false",
			"variable", s.Name, "value", s.Raw,
			"accepted", "1, t, true, y, yes, on, 0, f, false, n, no, off")
	}
}

// validateStartup loads the extra CA bundle and checks the configuration, exiting 1 on the first failure.
func validateStartup(cfg app.Config, logger *slog.Logger) {
	// Loaded before anything can probe: both server and agent modes run from
	// here, and a bad path must stop the process rather than turn every TLS
	// check into a misleading "unknown authority".
	if err := trust.Load(cfg.CACertFile); err != nil {
		logger.Error("failed to load extra CA bundle", "error", err)
		os.Exit(1)
	}
	if cfg.CACertFile != "" {
		logger.Info("extra CA bundle trusted", "path", cfg.CACertFile)
	}

	if err := cfg.ValidateDemo(os.Getenv); err != nil {
		logger.Error("invalid demo configuration", "error", err)
		os.Exit(1)
	}

	// Checked before the agent branch: an agent handed a connection string
	// must refuse it, not ignore it (FR-003, FR-030).
	if err := cfg.ValidateStorage(); err != nil {
		if !logStorageStartupError(logger, err, cfg.DatabaseURL) {
			logger.Error("invalid storage configuration", "error", err)
		}
		os.Exit(1)
	}

	// A trusted-proxy list that does not parse must stop startup: falling back
	// to "trust nothing" would count every quota against the proxy.
	if err := cfg.ValidateProxies(); err != nil {
		logger.Error("invalid proxy configuration", "error", err)
		os.Exit(1)
	}

	if err := cfg.ValidateBodySize(); err != nil {
		logger.Error("invalid HTTP configuration", "error", err)
		os.Exit(1)
	}

	// A threshold that does not parse must stop startup: falling back to "off"
	// would leave the operator believing the check runs.
	if err := cfg.ValidateAlerting(); err != nil {
		logger.Error("invalid alerting configuration", "error", err)
		os.Exit(1)
	}

	if err := cfg.ValidateBooleans(); err != nil {
		logger.Error("invalid configuration", "error", err)
		os.Exit(1)
	}

	if err := cfg.ValidateMode(); err != nil {
		logger.Error("invalid configuration", "error", err)
		os.Exit(1)
	}

	// A spool budget that does not parse must stop startup: falling back to the
	// default would leave the operator believing their value is applied.
	if err := cfg.ValidateAgentSpool(); err != nil {
		logger.Error("invalid agent spool configuration", "error", err)
		os.Exit(1)
	}
}

func runAgent(ctx context.Context, cfg app.Config, logger *slog.Logger) {
	dataDir := os.Getenv("MAINTENANT_DATA_DIR")
	if dataDir == "" {
		dataDir = defaultAgentDataDir
	}
	agentCfg := agent.AgentConfig{
		DataDir:             dataDir,
		ServerURL:           cfg.MultiHost.ServerURL,
		EnrollmentToken:     cfg.MultiHost.EnrollmentToken,
		RuntimeOverride:     cfg.MultiHost.RuntimeOverride,
		Label:               cfg.MultiHost.Label,
		NodeName:            cfg.MultiHost.NodeName,
		AgentVersion:        version,
		InsecureSkipVerify:  cfg.MultiHost.InsecureSkipVerify,
		ServerFingerprint:   cfg.MultiHost.ServerFingerprint,
		ProxyLabels:         cfg.ProxyLabels,
		SpoolMaxMemoryBytes: cfg.MultiHost.AgentSpoolMaxMemoryBytes,
		SpoolMaxDiskBytes:   cfg.MultiHost.AgentSpoolMaxDiskBytes,
		SpoolMaxAgeSeconds:  cfg.MultiHost.AgentSpoolMaxAgeSeconds,
	}
	if window := int64(resource.DefaultSnapshotRetention.Seconds()); agentCfg.SpoolMaxAgeSeconds > window {
		logger.Warn("agent spool max age is past the server raw-sample window, older events are replayed after their purge",
			"maxAgeSeconds", agentCfg.SpoolMaxAgeSeconds, "windowSeconds", window)
	}
	if err := agent.Run(ctx, agentCfg, logger); err != nil {
		logger.Error("agent run failed", "error", err)
		os.Exit(1)
	}
}

func runServer(ctx context.Context, cfg app.Config, logger *slog.Logger) {
	commercial.Register()
	application, err := app.New(cfg, logger, app.WithExtensions(commercial.Extensions()))
	if err != nil {
		if !logStorageStartupError(logger, err, cfg.DatabaseURL) {
			logger.Error("failed to initialize application", "error", err)
		}
		os.Exit(1)
	}

	if err := application.Start(ctx); err != nil {
		logger.Error("application error", "error", err)
		os.Exit(1)
	}
}

func slogLevelFrom(level string) slog.Level {
	switch level {
	case "debug", "DEBUG":
		return slog.LevelDebug
	case "warn", "WARN", "warning", "WARNING":
		return slog.LevelWarn
	case "error", "ERROR":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}
