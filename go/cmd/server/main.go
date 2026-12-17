package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Sma-Das/synthient-mcp/go/internal/buildinfo"
	"github.com/Sma-Das/synthient-mcp/go/internal/config"
	"github.com/Sma-Das/synthient-mcp/go/internal/httpserver"
	"github.com/Sma-Das/synthient-mcp/go/internal/mcpserver"
	"github.com/Sma-Das/synthient-mcp/go/internal/synthient"
)

func main() {
	if len(os.Args) >= 2 && os.Args[1] == "stdio" {
		if err := runStdioCommand(os.Args[2:]); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return
			}
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 {
		switch os.Args[1] {
		case "--version", "version":
			fmt.Printf("synthient-mcp %s (commit %s, built %s)\n", buildinfo.Version, buildinfo.Commit, buildinfo.Date)
			return
		case "healthcheck":
			if err := healthcheck(); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			return
		}
	}

	cfg, err := config.Load()
	if err != nil {
		slog.Error("invalid configuration", "error", err)
		os.Exit(1)
	}
	logger := newLogger(cfg)
	slog.SetDefault(logger)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, cfg, logger); err != nil {
		logger.Error("server failed", "error", err)
		os.Exit(1)
	}
}

// stdioFlags are the optional `stdio` command flags. They narrow the
// environment configuration and can never widen it. Nil slices mean the
// flag was not given.
type stdioFlags struct {
	readOnly   bool
	toolsets   []mcpserver.Toolset
	feedScopes []string
}

// parseStdioFlags parses `stdio` command arguments, failing closed on unknown
// flags, repeated list flags, invalid values, and positional arguments.
func parseStdioFlags(args []string, output io.Writer) (stdioFlags, error) {
	var parsed stdioFlags
	var toolsetsSet, feedScopesSet bool
	flags := flag.NewFlagSet("stdio", flag.ContinueOnError)
	// Parse errors are returned once to the caller rather than printed here;
	// only --help prints usage.
	flags.SetOutput(io.Discard)
	flags.Usage = func() {}
	flags.BoolVar(&parsed.readOnly, "read-only", false, "hide tools that are not read-only, such as metered lookups")
	flags.Func("toolsets", "comma-separated toolsets to expose: "+joinToolsets(mcpserver.AllToolsets), func(value string) error {
		if toolsetsSet {
			return errors.New("may be given only once")
		}
		toolsets, err := mcpserver.ParseToolsets(value)
		if err != nil {
			return err
		}
		parsed.toolsets, toolsetsSet = toolsets, true
		return nil
	})
	flags.Func("feed-scopes", "comma-separated Synthient feed scopes to allow: "+strings.Join(mcpserver.SupportedFeedScopes(), ","), func(value string) error {
		if feedScopesSet {
			return errors.New("may be given only once")
		}
		scopes, err := mcpserver.ParseFeedScopes(value)
		if err != nil {
			return err
		}
		parsed.feedScopes, feedScopesSet = scopes, true
		return nil
	})
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprintln(output, "Usage: synthient-mcp stdio [--read-only] [--toolsets=<csv>] [--feed-scopes=<csv>]")
			flags.SetOutput(output)
			flags.PrintDefaults()
			return stdioFlags{}, err
		}
		return stdioFlags{}, fmt.Errorf("stdio: %w (see synthient-mcp stdio --help)", err)
	}
	if flags.NArg() > 0 {
		return stdioFlags{}, fmt.Errorf("stdio: unexpected argument %q", flags.Arg(0))
	}
	return parsed, nil
}

// narrow applies the flags to cfg; each setting can only narrow.
func (f stdioFlags) narrow(cfg config.Config) config.Config {
	cfg.EnabledToolsets = mcpserver.NarrowToolsets(cfg.EnabledToolsets, f.toolsets)
	cfg.ReadOnly = cfg.ReadOnly || f.readOnly
	cfg.AllowedFeedScopes = mcpserver.NarrowFeedScopes(cfg.AllowedFeedScopes, f.feedScopes)
	return cfg
}

func joinToolsets(toolsets []mcpserver.Toolset) string {
	names := make([]string, len(toolsets))
	for index, toolset := range toolsets {
		names[index] = string(toolset)
	}
	return strings.Join(names, ",")
}

func runStdioCommand(args []string) error {
	flags, err := parseStdioFlags(args, os.Stderr)
	if err != nil {
		return err
	}
	apiKey := strings.TrimSpace(os.Getenv("SYNTHIENT_API_KEY"))
	if apiKey == "" || len(apiKey) > 1024 {
		return fmt.Errorf("stdio: SYNTHIENT_API_KEY must contain a bounded Synthient API key")
	}
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("stdio: invalid configuration: %w", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	return runStdio(ctx, flags.narrow(cfg), apiKey)
}

func runStdio(ctx context.Context, cfg config.Config, apiKey string) error {
	httpClient := &http.Client{Timeout: cfg.RequestTimeout}
	client := synthient.NewClient(cfg.SynthientBaseURL, apiKey, "", httpClient).WithGRPCEndpoint(cfg.SynthientGRPCEndpoint)
	server := mcpserver.New(client, mcp.NewSchemaCache(), stdioOptions(cfg))
	if err := server.Run(ctx, &mcp.StdioTransport{}); err != nil && !errors.Is(err, context.Canceled) {
		return fmt.Errorf("stdio MCP server: %w", err)
	}
	return nil
}

// stdioOptions builds the MCP server options for a stdio session from the
// (already flag-narrowed) configuration.
func stdioOptions(cfg config.Config) mcpserver.Options {
	return mcpserver.Options{
		LegacyToolNames:   cfg.LegacyToolNames,
		SampleTimeout:     cfg.StreamTimeout,
		ReadOnly:          cfg.ReadOnly,
		Toolsets:          cfg.EnabledToolsets,
		AllowedFeedScopes: cfg.AllowedFeedScopes,
	}
}

func run(ctx context.Context, cfg config.Config, logger *slog.Logger) error {
	listener, err := net.Listen("tcp", cfg.Address())
	if err != nil {
		return fmt.Errorf("listen on %s: %w", cfg.Address(), err)
	}
	defer listener.Close()
	server := newHTTPServer(cfg, httpserver.NewHandlerWithLogger(cfg, logger))
	logger.Info("Synthient MCP server listening",
		"url", httpserver.ListenAddress(cfg),
		"version", buildinfo.Version,
		"commit", buildinfo.Commit,
		"max_concurrent_requests", cfg.MaxConcurrentRequests,
	)
	return serve(ctx, server, listener, cfg.ShutdownTimeout, logger)
}

func newHTTPServer(cfg config.Config, handler http.Handler) *http.Server {
	readTimeout := cfg.ReadTimeout
	if readTimeout <= 0 {
		readTimeout = 20 * time.Second
	}
	writeTimeout := cfg.WriteTimeout
	if writeTimeout <= 0 {
		writeTimeout = 20 * time.Second
	}
	idleTimeout := cfg.IdleTimeout
	if idleTimeout <= 0 {
		idleTimeout = 60 * time.Second
	}
	maxHeaderBytes := cfg.MaxHeaderBytes
	if maxHeaderBytes <= 0 {
		maxHeaderBytes = 32768
	}
	return &http.Server{
		Addr:              cfg.Address(),
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       readTimeout,
		WriteTimeout:      writeTimeout,
		IdleTimeout:       idleTimeout,
		MaxHeaderBytes:    maxHeaderBytes,
	}
}

func serve(ctx context.Context, server *http.Server, listener net.Listener, shutdownTimeout time.Duration, logger *slog.Logger) error {
	if shutdownTimeout <= 0 {
		shutdownTimeout = 10 * time.Second
	}
	serveErrors := make(chan error, 1)
	go func() {
		serveErrors <- server.Serve(listener)
	}()

	select {
	case err := <-serveErrors:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
		logger.Info("shutting down")
	}

	shutdownContext, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	shutdownErr := server.Shutdown(shutdownContext)
	serveErr := <-serveErrors
	if shutdownErr != nil {
		_ = server.Close()
		return fmt.Errorf("graceful shutdown: %w", shutdownErr)
	}
	if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
		return serveErr
	}
	return nil
}

func newLogger(cfg config.Config) *slog.Logger {
	options := &slog.HandlerOptions{Level: cfg.LogLevel}
	if cfg.LogJSON {
		return slog.New(slog.NewJSONHandler(os.Stdout, options))
	}
	return slog.New(slog.NewTextHandler(os.Stdout, options))
}

// healthcheckHost returns the loopback or bound address to probe for a HOST
// setting: wildcard binds are probed on loopback of the same family, and a
// specific bind address is probed directly.
func healthcheckHost(bind string) string {
	host := strings.Trim(strings.TrimSpace(bind), "[]")
	switch host {
	case "", "0.0.0.0":
		return "127.0.0.1"
	case "::":
		return "::1"
	}
	return host
}

func healthcheck() error {
	port := 3000
	if value := os.Getenv("PORT"); value != "" {
		parsed, err := strconv.Atoi(value)
		if err != nil || parsed < 1 || parsed > 65535 {
			return fmt.Errorf("healthcheck: invalid PORT")
		}
		port = parsed
	}
	// Never route the liveness probe through HTTP_PROXY: it must reach this
	// process, not whatever a proxy answers for the bind address.
	client := &http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{Proxy: nil}}
	response, err := client.Get("http://" + net.JoinHostPort(healthcheckHost(os.Getenv("HOST")), strconv.Itoa(port)) + "/healthz")
	if err != nil {
		return fmt.Errorf("healthcheck: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("healthcheck: HTTP %d", response.StatusCode)
	}
	return nil
}
