// Package config loads and validates the analytics-mcp server configuration from
// environment variables. The configuration is intentionally small: a stdio MCP
// server has no listen address. Everything it needs to reach the analytics service is
// supplied via env, and the api key is treated as a secret (never logged, never
// accepted as a tool parameter).
package config

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	// EnvAnalyticsBaseURL is the address of the read API. The key is exchanged at
	// the root of its host. Plain http is refused unless the host is this machine.
	EnvAnalyticsBaseURL = "ANALYTICS_BASE_URL"
	// EnvAnalyticsAPIKey is a secret, read-enabled key from Agent & keys.
	// The server exchanges it for a short-lived bearer token.
	EnvAnalyticsAPIKey = "ANALYTICS_API_KEY"

	// Optional default scope, applied when a tool call omits the corresponding
	// scope parameter. All three are independent; a tool call may override any of
	// them individually.
	EnvAnalyticsWorkspaceID   = "ANALYTICS_WORKSPACE_ID"
	EnvAnalyticsAppID         = "ANALYTICS_APP_ID"
	EnvAnalyticsEnvironmentID = "ANALYTICS_ENVIRONMENT_ID"

	// EnvLogLevel controls the slog level (debug|info|warn|error). Optional.
	EnvLogLevel = "LOG_LEVEL"
	// EnvHTTPTimeout overrides the analytics HTTP client timeout (a Go duration
	// string such as "10s"). Optional.
	EnvHTTPTimeout = "ANALYTICS_HTTP_TIMEOUT"
	// EnvMaxResponseBytes overrides the per-response byte cap applied to
	// analytics service response bodies (a positive integer, e.g. "8388608").
	// Optional. The default is deliberately generous — real read responses are
	// orders of magnitude smaller — so the cap only ever bites a misbehaving
	// upstream instead of a legitimate query.
	EnvMaxResponseBytes = "ANALYTICS_MAX_RESPONSE_BYTES"

	defaultHTTPTimeout = 15 * time.Second

	// DefaultMaxResponseBytes is the default EnvMaxResponseBytes value: 32 MiB.
	// Exported so the analytics client can fall back to the same bound when it
	// is constructed without an explicit cap.
	DefaultMaxResponseBytes int64 = 32 << 20
)

// Config is the validated server configuration. APIKey is secret and must
// never be logged.
type Config struct {
	AnalyticsBaseURL string
	APIKey           string

	DefaultWorkspaceID   string
	DefaultAppID         string
	DefaultEnvironmentID string

	LogLevel    string
	HTTPTimeout time.Duration
	// MaxResponseBytes bounds how much of an analytics service response body is
	// read into memory per request.
	MaxResponseBytes int64
}

// Load reads the configuration from the environment and validates it, failing
// fast when a required variable is missing. The returned error never contains the
// secret api key value.
func Load() (Config, error) {
	cfg := Config{
		AnalyticsBaseURL:     strings.TrimSpace(os.Getenv(EnvAnalyticsBaseURL)),
		APIKey:               strings.TrimSpace(os.Getenv(EnvAnalyticsAPIKey)),
		DefaultWorkspaceID:   strings.TrimSpace(os.Getenv(EnvAnalyticsWorkspaceID)),
		DefaultAppID:         strings.TrimSpace(os.Getenv(EnvAnalyticsAppID)),
		DefaultEnvironmentID: strings.TrimSpace(os.Getenv(EnvAnalyticsEnvironmentID)),
		LogLevel:             firstNonEmpty(strings.TrimSpace(os.Getenv(EnvLogLevel)), "info"),
		HTTPTimeout:          defaultHTTPTimeout,
		MaxResponseBytes:     DefaultMaxResponseBytes,
	}

	if raw := strings.TrimSpace(os.Getenv(EnvHTTPTimeout)); raw != "" {
		parsed, err := time.ParseDuration(raw)
		if err != nil {
			return Config{}, fmt.Errorf("invalid %s %q: %w", EnvHTTPTimeout, raw, err)
		}
		if parsed <= 0 {
			return Config{}, fmt.Errorf("invalid %s %q: must be positive", EnvHTTPTimeout, raw)
		}
		cfg.HTTPTimeout = parsed
	}

	if raw := strings.TrimSpace(os.Getenv(EnvMaxResponseBytes)); raw != "" {
		parsed, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return Config{}, fmt.Errorf("invalid %s %q: %w", EnvMaxResponseBytes, raw, err)
		}
		if parsed <= 0 {
			return Config{}, fmt.Errorf("invalid %s %q: must be positive", EnvMaxResponseBytes, raw)
		}
		cfg.MaxResponseBytes = parsed
	}

	if err := cfg.validate(); err != nil {
		return Config{}, err
	}

	// Normalize the base URL so downstream path joins are predictable.
	cfg.AnalyticsBaseURL = strings.TrimRight(cfg.AnalyticsBaseURL, "/")

	return cfg, nil
}

func (c Config) validate() error {
	if c.AnalyticsBaseURL == "" {
		return fmt.Errorf("%s is required", EnvAnalyticsBaseURL)
	}
	// Parse rather than prefix-check so a malformed value with no host (e.g.
	// "https://") fails fast here instead of on every later tool call.
	parsed, err := url.Parse(c.AnalyticsBaseURL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Hostname() == "" {
		return fmt.Errorf("%s must be an http(s) URL with a host", EnvAnalyticsBaseURL)
	}
	if parsed.User != nil || parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" {
		return fmt.Errorf("%s must have no credentials, query or fragment", EnvAnalyticsBaseURL)
	}
	if parsed.Scheme == "http" && !isThisMachine(parsed.Hostname()) {
		return fmt.Errorf("%s: refusing plain http to %s: the key would be sent unencrypted; use https (http is allowed only to this machine)", EnvAnalyticsBaseURL, parsed.Host)
	}
	if c.APIKey == "" {
		// Deliberately reports only the variable name, never any partial value.
		return fmt.Errorf("%s is required", EnvAnalyticsAPIKey)
	}
	return nil
}

// isThisMachine reports whether host is a loopback address, or a name that leads
// to nothing else. A name with a dot is not asked for: somebody else may answer,
// and answer otherwise the next time.
func isThisMachine(host string) bool {
	if strings.Contains(host, ".") && net.ParseIP(host) == nil {
		return false
	}
	addresses, err := net.LookupIP(host)
	return err == nil && len(addresses) > 0 && !slices.ContainsFunc(addresses, func(ip net.IP) bool { return !ip.IsLoopback() })
}

func firstNonEmpty(value, fallback string) string {
	if value != "" {
		return value
	}
	return fallback
}
