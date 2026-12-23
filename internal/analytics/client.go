// Package analytics is a read-only, GET-only HTTP client for the Analytics API read API that analytics-mcp proxies. It exposes a single
// generic Get over {baseURL}{path}?{query} — the tool layer (driven by the
// generated roster in internal/tools) decides paths and parameters.
//
// Every request is authorized with a short-lived token from a TokenSource
// (which exchanges the configured api key — see tokensource.go) and never
// mutates anything. The contract (the {"data": ...} success envelope and the
// {"error": {code,message,details}} error envelope) is verified against
// the Analytics API's openapi/analytics-query.v1.yaml and
// openapi/analytics-metadata.v1.yaml (vendored under openapi/ in this repo).
package analytics

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strings"

	"github.com/shardpilot/analytics-mcp/internal/config"
)

// maxErrorBodyBytes caps how much of a non-2xx body we read when building an error
// message, so a misbehaving upstream cannot make us buffer unbounded output.
const maxErrorBodyBytes = 8 << 10

// TokenProvider supplies the bearer token for each read. *TokenSource is the
// production implementation; the indirection exists so client tests can fake
// token behavior. The token values are SECRET and never logged.
type TokenProvider interface {
	// Token returns a token expected to be valid for the next request.
	Token(ctx context.Context) (string, error)
	// ForceRefresh discards stale (the token that just got a 401) and returns a
	// replacement, re-exchanging unless another caller already refreshed.
	ForceRefresh(ctx context.Context, stale string) (string, error)
}

// Client talks to the Analytics API's read API. It is safe for concurrent use.
type Client struct {
	baseURL          string
	tokens           TokenProvider
	httpClient       *http.Client
	maxResponseBytes int64
}

// NewClient builds a client. baseURL must be a normalized http(s) base (no
// trailing slash); tokens supplies the per-request bearer token (see
// NewTokenSource). httpClient may be nil, in which case http.DefaultClient is
// used (tests inject an httptest-backed client). maxResponseBytes bounds how
// much of a success body Get reads into memory ; zero or negative
// falls back to config.DefaultMaxResponseBytes.
func NewClient(baseURL string, tokens TokenProvider, httpClient *http.Client, maxResponseBytes int64) *Client {
	if maxResponseBytes <= 0 {
		maxResponseBytes = config.DefaultMaxResponseBytes
	}
	return &Client{
		baseURL:          strings.TrimRight(baseURL, "/"),
		tokens:           tokens,
		httpClient:       withoutRedirects(httpClient),
		maxResponseBytes: maxResponseBytes,
	}
}

// withoutRedirects returns a copy of client that hands a redirect back in place
// of following it. Go takes X-Api-Key along to any host that a redirect names,
// and Authorization to the same host whatever the port or the scheme, so
// following one could carry the key or a token to a listener that nobody named.
// The rule is set here and not by the caller, so nobody can leave it out.
func withoutRedirects(client *http.Client) *http.Client {
	if client == nil {
		client = http.DefaultClient
	}
	own := *client
	own.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &own
}

// redirected is the error of an answer that is a redirect. It says what to
// change and does not repeat the target, which is not ours.
func redirected(req *http.Request, resp *http.Response) error {
	if resp.StatusCode < 300 || resp.StatusCode >= 400 {
		return nil
	}
	return fmt.Errorf(
		"%s answered %s %s with a redirect (HTTP %d); redirects are not followed, so the key goes only to the host in %s: set it to the address of the analytics API itself",
		req.URL.Host, req.Method, req.URL.EscapedPath(), resp.StatusCode, config.EnvAnalyticsBaseURL)
}

// APIError is a mapped Analytics API error response. The original HTTP status
// is preserved so callers (the MCP tool layer) can present a clean, non-panicking
// tool error.
type APIError struct {
	StatusCode int
	Code       string
	Message    string
}

func (e *APIError) Error() string {
	switch {
	case e.Code != "" && e.Message != "":
		return fmt.Sprintf("analytics API %d: %s (%s)", e.StatusCode, e.Message, e.Code)
	case e.Message != "":
		return fmt.Sprintf("analytics API %d: %s", e.StatusCode, e.Message)
	default:
		return fmt.Sprintf("analytics API returned HTTP %d", e.StatusCode)
	}
}

// errorEnvelope mirrors the Analytics API's ErrorResponse schema.
type errorEnvelope struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// Get performs a GET against {baseURL}{path}?{query}, authorized with a token
// from the TokenProvider, and returns the raw JSON response body on 2xx
// (passed through verbatim so MCP tools surface the exact upstream envelope)
// or a mapped *APIError otherwise. path must already have its {placeholder}
// segments substituted (and escaped) by the caller.
//
// A 401 triggers EXACTLY one forced token refresh + retry (the cached token
// may have expired or been revoked server-side); a second 401 surfaces as
// ErrAPIKeyRejected — never echoing the key or token.
func (c *Client) Get(ctx context.Context, path string, query url.Values) (json.RawMessage, error) {
	endpoint := c.baseURL + path
	if encoded := query.Encode(); encoded != "" {
		endpoint += "?" + encoded
	}

	token, err := c.tokens.Token(ctx)
	if err != nil {
		return nil, err
	}

	resp, err := c.doGet(ctx, endpoint, token)
	if err != nil {
		return nil, err
	}

	if resp.StatusCode == http.StatusUnauthorized {
		// Discard the first response entirely before retrying once.
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxErrorBodyBytes))
		_ = resp.Body.Close()

		token, err = c.tokens.ForceRefresh(ctx, token)
		if err != nil {
			return nil, err
		}
		resp, err = c.doGet(ctx, endpoint, token)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode == http.StatusUnauthorized {
			_ = resp.Body.Close()
			return nil, ErrAPIKeyRejected
		}
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, mapErrorResponse(resp)
	}

	// Read one byte past the cap so an exactly-at-cap body still passes while
	// anything larger fails deterministically instead of buffering unbounded
	// upstream output . The increment is overflow-guarded: with the
	// cap at math.MaxInt64 a bare +1 would wrap negative and make LimitReader
	// return instant EOF — silently truncating every response to empty. At
	// that cap the sentinel byte is unrepresentable (and a body that large is
	// unbufferable anyway), so the cap simply reads as unlimited.
	limit := c.maxResponseBytes
	if limit < math.MaxInt64 {
		limit++
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit))
	if err != nil {
		return nil, fmt.Errorf("read analytics API response: %w", err)
	}
	if int64(len(body)) > c.maxResponseBytes {
		return nil, fmt.Errorf(
			"analytics API response exceeded the %d-byte cap; raise %s if larger responses are expected",
			c.maxResponseBytes, config.EnvMaxResponseBytes)
	}
	return json.RawMessage(body), nil
}

// doGet issues one authorized GET. The token rides only in the Authorization
// header — never in the URL, so it cannot leak through error strings that
// embed the endpoint.
func (c *Client) doGet(ctx context.Context, endpoint, token string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("call analytics API: %w", err)
	}
	if err := redirected(req, resp); err != nil {
		_ = resp.Body.Close()
		return nil, err
	}
	return resp, nil
}

// mapErrorResponse turns a non-2xx response into an *APIError, decoding the
// {"error": {...}} envelope when present and falling back to a status-only message.
func mapErrorResponse(resp *http.Response) error {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodyBytes))
	apiErr := &APIError{StatusCode: resp.StatusCode}

	var envelope errorEnvelope
	if err := json.Unmarshal(bytes.TrimSpace(body), &envelope); err == nil {
		apiErr.Code = envelope.Error.Code
		apiErr.Message = envelope.Error.Message
	}
	return apiErr
}
