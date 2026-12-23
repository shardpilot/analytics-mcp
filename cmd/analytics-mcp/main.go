// Command analytics-mcp is a read-only Model Context Protocol (MCP) server over
// stdio (for local Claude Desktop). It exposes ShardPilot analytics as MCP tools
// by proxying GET requests to the analytics service's read endpoints. It makes ZERO
// changes to the analytics service, performs no writes, and stores nothing.
//
// IMPORTANT: stdout carries the MCP JSON-RPC protocol. All logs go to STDERR.
// Never write anything to stdout outside the MCP transport.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/shardpilot/analytics-mcp/internal/analytics"
	"github.com/shardpilot/analytics-mcp/internal/buildinfo"
	"github.com/shardpilot/analytics-mcp/internal/config"
	"github.com/shardpilot/analytics-mcp/internal/mcpserver"
)

// usage is for a person who starts the server by hand.
const usage = `usage: analytics-mcp [help | version]

Read-only MCP server for ShardPilot analytics. Without an argument it serves
an MCP client over stdin and stdout; the client starts it.

environment:
  ANALYTICS_BASE_URL            address of the analytics API (required):
                                https://app.shardpilot.com/api/analytics
                                (plain http only to this machine)
  ANALYTICS_API_KEY             analytics read key (required, never an argument):
                                Console, Integrations, Agent & keys
  ANALYTICS_WORKSPACE_ID        scope of a call that names none
  ANALYTICS_APP_ID
  ANALYTICS_ENVIRONMENT_ID
  LOG_LEVEL                     debug, info (default), warn or error
  ANALYTICS_HTTP_TIMEOUT        timeout of one request (default 15s)
  ANALYTICS_MAX_RESPONSE_BYTES  largest answer it reads (default 32 MiB)
`

func main() {
	if len(os.Args) > 1 {
		// No client is connected yet, so stdout is free for these two.
		switch strings.TrimLeft(os.Args[1], "-") {
		case "help", "h":
			fmt.Print(usage)
			return
		case "version":
			fmt.Println(buildinfo.ServiceName, buildinfo.Current().VersionString())
			return
		}
	}

	cfg, err := config.Load()
	if err != nil {
		// log.Fatal writes to stderr (log's default), keeping stdout clean for the
		// MCP protocol even on a startup failure.
		log.Fatalf("failed to load config: %v (analytics-mcp help lists the settings)", err)
	}

	logger := loggerFromLevel(cfg.LogLevel)
	info := buildinfo.Current()
	logger.Info("starting analytics-mcp",
		"service", info.Service,
		"version", info.VersionString(),
		"analytics_base_url", cfg.AnalyticsBaseURL,
		"default_workspace_id", cfg.DefaultWorkspaceID,
		"default_app_id", cfg.DefaultAppID,
		"default_environment_id", cfg.DefaultEnvironmentID,
		// Deliberately omit the api key — it is secret and must never be logged
		// (and neither may the short-lived tokens exchanged from it).
	)

	httpClient := &http.Client{Timeout: cfg.HTTPTimeout}
	tokenSource := analytics.NewTokenSource(cfg.AnalyticsBaseURL, cfg.APIKey, httpClient)
	client := analytics.NewClient(cfg.AnalyticsBaseURL, tokenSource, httpClient, cfg.MaxResponseBytes)

	server := mcpserver.New(client, mcpserver.DefaultScope{
		WorkspaceID:   cfg.DefaultWorkspaceID,
		AppID:         cfg.DefaultAppID,
		EnvironmentID: cfg.DefaultEnvironmentID,
	})

	// Cancel the serve loop on SIGINT/SIGTERM. The serve loop also ends on stdin
	// EOF, which is how Claude Desktop signals a clean disconnect — so both
	// shutdown paths are handled.
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	logger.Info("serving MCP over stdio")
	if err := serve(ctx, server, logger); err != nil {
		log.Fatalf("MCP server stopped with error: %v", err)
	}
}

// serve connects the server over stdio and waits for the session to end. It
// distinguishes:
//   - a connect failure (returned as an error -> fatal in main);
//   - a signal-triggered shutdown (ctx cancelled -> clean);
//   - a stdin-EOF disconnect (the normal stdio lifecycle -> clean);
//
// and returns nil for the clean cases so the process exits 0.
func serve(ctx context.Context, server *mcp.Server, logger *slog.Logger) error {
	session, err := server.Connect(ctx, &mcp.StdioTransport{}, nil)
	if err != nil {
		return err
	}

	waitErr := make(chan error, 1)
	go func() { waitErr <- session.Wait() }()

	select {
	case <-ctx.Done():
		// Signal received: close the session and drain the waiter.
		_ = session.Close()
		<-waitErr
		logger.Info("shutdown completed", "reason", "signal")
		return nil
	case err := <-waitErr:
		// A signal can cancel ctx and let this branch win the race instead of
		// <-ctx.Done(); the wait then surfaces context.Canceled, which is a clean
		// shutdown, not a failure.
		if errors.Is(err, context.Canceled) {
			logger.Info("shutdown completed", "reason", "signal")
			return nil
		}
		if isCleanDisconnect(err) {
			logger.Info("shutdown completed", "reason", "stdin EOF")
			return nil
		}
		return err
	}
}

// isCleanDisconnect reports whether a session-end error represents the normal
// stdio lifecycle (client closed stdin / connection ended) rather than a real
// failure. The SDK already swallows io.EOF in most paths (returning nil), but the
// stdio transport can surface an EOF-wrapped "closing" error on a clean
// disconnect, so we treat any EOF-chained error as clean too.
func isCleanDisconnect(err error) bool {
	if err == nil {
		return true
	}
	if errors.Is(err, io.EOF) {
		return true
	}
	return strings.Contains(err.Error(), io.EOF.Error())
}

func loggerFromLevel(raw string) *slog.Logger {
	var level slog.Level
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "debug":
		level = slog.LevelDebug
	case "warn", "warning":
		level = slog.LevelWarn
	case "error":
		level = slog.LevelError
	default:
		level = slog.LevelInfo
	}
	// Logs go to STDERR so they never corrupt the MCP JSON-RPC stream on stdout.
	return slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: level}))
}
