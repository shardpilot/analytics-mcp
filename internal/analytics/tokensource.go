// This file implements the api-key exchange: TokenSource trades the configured
// ShardPilot analytics api key (ANALYTICS_API_KEY, a secret) for a
// short-lived bearer token via the analytics service's POST
// /v1/auth/api-key/exchange and hands that token to the Client for
// `Authorization: Bearer` on every read.
//
// SECRET HYGIENE: neither the raw api key nor a minted token may ever appear
// in logs, error strings, or panics. Every error here names the env var or
// "api key" only — never any partial value.

package analytics

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/shardpilot/analytics-mcp/internal/config"
)

const (
	// exchangePath is the analytics service's JWT-unauthenticated exchange route.
	// The only credential is the raw key in the X-Api-Key header; the body is
	// empty. The service has it at the root of its host alone, also when the
	// reads are behind a path of that host.
	exchangePath = "/v1/auth/api-key/exchange"
	// #nosec G101 -- the HEADER NAME carrying the credential, not a credential.
	exchangeHeader = "X-Api-Key"

	// refreshMargin is how close to expires_at a cached token is still trusted.
	// Inside the margin the source refreshes proactively, BEFORE the request
	// that would ride a stale token. The exchange contract mints 1-hour tokens,
	// so the margin is comfortably smaller than the TTL.
	refreshMargin = 5 * time.Minute

	// defaultExchangeRetryAfter is the cooldown applied when a 429 arrives
	// without a parseable Retry-After header. The server's throttle window is
	// one minute, so a minute is the conservative bound.
	defaultExchangeRetryAfter = time.Minute
)

// ErrAPIKeyRejected reports that the analytics service refused the configured api
// key (invalid or revoked). The message deliberately names the env var only.
var ErrAPIKeyRejected = errors.New(
	"analytics api key was rejected by the analytics API (check " + config.EnvAnalyticsAPIKey + ")")

// ErrExchangeDisabled reports that the analytics service has the api key exchange
// disabled server-side (HTTP 503: no token secret configured there).
var ErrExchangeDisabled = errors.New(
	"the analytics API has api key exchange disabled server-side; the api key cannot be exchanged until the server is configured")

// ExchangeRateLimitedError reports an exchange 429. RetryAfter is the delay
// the analytics service asked for (its Retry-After header); the source also
// remembers it as a cooldown so repeated calls do not hammer the endpoint.
type ExchangeRateLimitedError struct {
	RetryAfter time.Duration
}

func (e *ExchangeRateLimitedError) Error() string {
	return fmt.Sprintf("api key exchange was rate limited by the analytics API; retry after %s", e.RetryAfter)
}

// TokenSource lazily exchanges the api key and caches the minted token. It is
// safe for concurrent use: one mutex serializes exchanges (single-flight), so
// concurrent reads never stampede the exchange endpoint — blocked callers
// reuse the token minted by the caller that held the lock.
type TokenSource struct {
	// root is the scheme and the host of the base URL, without its path.
	root       string
	apiKey     string
	httpClient *http.Client

	// now is the clock, injectable for tests.
	now func() time.Time

	mu            sync.Mutex
	token         string
	expiresAt     time.Time
	cooldownUntil time.Time // set on exchange 429; no exchange attempts until then
}

// NewTokenSource builds a token source. baseURL must be a normalized http(s)
// base (no trailing slash); apiKey is the secret exchanged for tokens.
// httpClient may be nil, in which case http.DefaultClient is used.
func NewTokenSource(baseURL, apiKey string, httpClient *http.Client) *TokenSource {
	root := strings.TrimRight(baseURL, "/")
	if address, err := url.Parse(root); err == nil && address.Host != "" {
		root = address.Scheme + "://" + address.Host
	}
	return &TokenSource{
		root:       root,
		apiKey:     apiKey,
		httpClient: withoutRedirects(httpClient),
		now:        time.Now,
	}
}

// Token returns a bearer token for the next read: the cached one while it is
// comfortably fresh, otherwise (first use, or within refreshMargin of
// expires_at) the result of a new exchange.
//
// The refresh margin is an OPTIMIZATION, not a validity boundary: when a
// proactive refresh fails while the cached token is still before its real
// expires_at, the cached token is returned instead of the exchange error —
// reads must not fail during a transient exchange outage (429 cooldown /
// 5xx / network) while a perfectly valid token is in hand. A genuinely stale
// token is covered by the read-401 ForceRefresh path, and a revoked key's
// token staying usable until expiry is exactly the documented
// revocation bound (≤1h token TTL).
func (s *TokenSource) Token(ctx context.Context) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tokenFreshLocked() {
		return s.token, nil
	}

	token, err := s.exchangeLocked(ctx)
	if err != nil && s.tokenValidLocked() {
		return s.token, nil
	}
	return token, err
}

// ForceRefresh discards the cached token and exchanges again. stale is the
// token the caller just saw fail with a 401: when another caller already
// replaced it, the replacement is returned without a second exchange.
func (s *TokenSource) ForceRefresh(ctx context.Context, stale string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.token != stale && s.tokenFreshLocked() {
		return s.token, nil
	}
	s.token = ""
	s.expiresAt = time.Time{}
	return s.exchangeLocked(ctx)
}

// tokenFreshLocked reports whether the cached token exists and is outside the
// proactive-refresh margin. Callers must hold s.mu.
func (s *TokenSource) tokenFreshLocked() bool {
	return s.token != "" && s.now().Before(s.expiresAt.Add(-refreshMargin))
}

// tokenValidLocked reports whether the cached token exists and is before its
// REAL expiry — the fallback boundary when a proactive refresh fails.
// Callers must hold s.mu.
func (s *TokenSource) tokenValidLocked() bool {
	return s.token != "" && s.now().Before(s.expiresAt)
}

// exchangeResponse mirrors the ExchangeApiKeyResponse contract
// (openapi/analytics-metadata.v1.yaml, operationId exchangeApiKey).
type exchangeResponse struct {
	Data struct {
		Token     string `json:"token"`
		ExpiresAt string `json:"expires_at"`
	} `json:"data"`
}

// exchangeLocked performs one POST to the exchange endpoint and caches the
// minted token. Callers must hold s.mu — that mutex IS the single-flight
// guarantee. Error strings never carry the key or any token material.
func (s *TokenSource) exchangeLocked(ctx context.Context) (string, error) {
	if now := s.now(); now.Before(s.cooldownUntil) {
		// A recent 429 asked us to back off: fail fast with the remaining
		// delay instead of hammering the endpoint (no hot-loop).
		return "", &ExchangeRateLimitedError{RetryAfter: ceilSeconds(s.cooldownUntil.Sub(now))}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.root+exchangePath, nil)
	if err != nil {
		return "", fmt.Errorf("build api key exchange request: %w", err)
	}
	req.Header.Set(exchangeHeader, s.apiKey)
	req.Header.Set("Accept", "application/json")

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("call api key exchange: %w", err)
	}
	defer resp.Body.Close()
	if err := redirected(req, resp); err != nil {
		return "", err
	}

	switch resp.StatusCode {
	case http.StatusOK:
		// Fall through to decoding below.
	case http.StatusUnauthorized:
		// Uniform invalid/revoked-key failure; the configured key is bad.
		return "", ErrAPIKeyRejected
	case http.StatusTooManyRequests:
		retryAfter := parseRetryAfter(resp.Header.Get("Retry-After"))
		s.cooldownUntil = s.now().Add(retryAfter)
		return "", &ExchangeRateLimitedError{RetryAfter: retryAfter}
	case http.StatusServiceUnavailable:
		return "", ErrExchangeDisabled
	default:
		// The body is deliberately NOT echoed: status only, so no upstream
		// payload can smuggle material into our error strings.
		return "", fmt.Errorf("api key exchange failed: the analytics API returned HTTP %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodyBytes))
	if err != nil {
		return "", fmt.Errorf("read api key exchange response: %w", err)
	}
	var decoded exchangeResponse
	if err := json.Unmarshal(bytes.TrimSpace(body), &decoded); err != nil {
		// Never include the body: a half-valid payload could contain the token.
		return "", errors.New("api key exchange returned an unparseable response body")
	}
	if decoded.Data.Token == "" {
		return "", errors.New("api key exchange returned an empty token")
	}
	expiresAt, err := time.Parse(time.RFC3339, decoded.Data.ExpiresAt)
	if err != nil {
		// Name the field only — never the raw value (it sits next to the token).
		return "", errors.New("api key exchange returned an invalid expires_at timestamp")
	}

	s.token = decoded.Data.Token
	s.expiresAt = expiresAt
	s.cooldownUntil = time.Time{}
	return s.token, nil
}

// parseRetryAfter reads a Retry-After header in delta-seconds form (what
// the analytics service sends). Anything absent or unparseable falls back to the
// conservative one-minute window so we still never hot-loop.
func parseRetryAfter(raw string) time.Duration {
	seconds, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || seconds < 1 {
		return defaultExchangeRetryAfter
	}
	return time.Duration(seconds) * time.Second
}

// ceilSeconds rounds a positive duration up to whole seconds so a surfaced
// "retry after" never reads as 0s while time actually remains.
func ceilSeconds(d time.Duration) time.Duration {
	if d <= 0 {
		return time.Second
	}
	whole := d.Truncate(time.Second)
	if whole == d {
		return d
	}
	return whole + time.Second
}
