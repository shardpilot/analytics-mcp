// Package mcpserver wires the generated analytics read-tool roster onto a
// Model Context Protocol server using the official Go SDK
// (github.com/modelcontextprotocol/go-sdk).
//
// Why the SDK rather than a hand-rolled JSON-RPC loop: MCP is a non-trivial
// protocol (the initialize / notifications/initialized handshake, capability
// negotiation, tools/list, tools/call, content typing). The official SDK is a
// stable v1.x release with a modest dependency footprint, so it is a justified
// dependency for a protocol server.
//
// The tools come from internal/tools (generated from the vendored OpenAPI
// specs by cmd/toolgen), so registration uses the SDK's LOW-LEVEL
// (*Server).AddTool with an explicitly built JSON schema per tool — the typed
// mcp.AddTool[In, Out] generic can only infer schemas from Go structs. The
// low-level path performs NO argument validation, so the generic handler here
// unmarshals and validates arguments itself (required params, scalar-only
// values, unknown-key rejection) before proxying.
//
// All tools are READ-ONLY: they proxy GET requests to the analytics service. The
// api key (and the short-lived tokens exchanged from it) lives in the
// analytics client layer (from env) and is never a tool parameter.
package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/shardpilot/analytics-mcp/internal/analytics"
	"github.com/shardpilot/analytics-mcp/internal/buildinfo"
	"github.com/shardpilot/analytics-mcp/internal/tools"
)

// AnalyticsClient is the read-only subset of the analytics client the tools need.
// Declared as an interface so tests can stub it.
type AnalyticsClient interface {
	Get(ctx context.Context, path string, query url.Values) (json.RawMessage, error)
}

// DefaultScope is the optional fallback scope applied when a tool call omits a
// scope parameter (from ANALYTICS_WORKSPACE_ID / _APP_ID / _ENVIRONMENT_ID).
type DefaultScope struct {
	WorkspaceID   string
	AppID         string
	EnvironmentID string
}

// scopeFallback returns the configured default for one of the scope-trio
// parameter names, or "" for every other parameter.
func (s DefaultScope) scopeFallback(name string) string {
	switch name {
	case tools.ScopeParamWorkspaceID:
		return s.WorkspaceID
	case tools.ScopeParamAppID:
		return s.AppID
	case tools.ScopeParamEnvironmentID:
		return s.EnvironmentID
	}
	return ""
}

// Pinned tool names that must survive regeneration byte-for-byte (enforced by
// the generator's override map and asserted in tests).
const (
	ToolListPackCatalog = "list_pack_catalog"
	ToolQueryPackMetric = "query_pack_metric"
)

// New builds a configured MCP server with the full generated tool roster
// registered. The returned *mcp.Server can be run over any transport
// (StdioTransport in production, an in-memory transport in tests).
func New(client AnalyticsClient, scope DefaultScope) *mcp.Server {
	info := buildinfo.Current()
	server := mcp.NewServer(&mcp.Implementation{
		Name:    info.Service,
		Version: info.VersionString(),
	}, nil)

	registerTools(server, client, scope)
	return server
}

// registerTools attaches every generated read-only tool to the server via the
// SDK's low-level AddTool (dynamic schema + self-validating handler).
func registerTools(server *mcp.Server, client AnalyticsClient, scope DefaultScope) {
	for _, spec := range tools.Specs {
		server.AddTool(&mcp.Tool{
			Name:        spec.Name,
			Description: spec.Description,
			InputSchema: tools.BuildInputSchema(spec),
		}, makeToolHandler(client, scope, spec))
	}
}

// makeToolHandler builds the generic handler for one generated tool. The SDK's
// low-level path hands us raw JSON arguments with no validation, so the
// handler:
//
//	(a) unmarshals the arguments into a map (absent/null tolerated as empty);
//	(b) applies the DefaultScope fallback for workspace_id/app_id/environment_id
//	    (required scope params always fill from DefaultScope when empty;
//	    optional scope params fill only when the call names no scope at all,
//	    except on all-optional scope trios like available-packs — see
//	    applyScopeFallback) and reports missing scope with the same friendly
//	    error the hand-written tools produced;
//	(c) validates required parameters are present and non-empty, coercing
//	    scalar values to strings (numbers/bools via strconv), validating
//	    integer/boolean params against their declared type, and rejecting
//	    objects/arrays and unknown keys with clean tool errors;
//	(d) substitutes {path} parameters with url.PathEscape;
//	(e) builds the query string: non-empty values always forward, and an
//	    EMPTY value forwards only for parameters the generator marked
//	    ForwardExplicitEmpty (the spec defines empty-string semantics there —
//	    the crash routes' source="" selects the bare-app component, distinct
//	    from omitting source) and only when the caller explicitly provided
//	    it; every other explicit empty is treated as omitted, and the scope
//	    trio is never marked ("" selects the default-scope fallback);
//	(f) proxies via the generic client Get;
//	(g) returns the raw JSON body, or maps upstream errors to clean tool errors.
func makeToolHandler(client AnalyticsClient, scope DefaultScope, spec tools.ToolSpec) mcp.ToolHandler {
	return func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		args, errResult := decodeArguments(req.Params.Arguments)
		if errResult != nil {
			return errResult, nil
		}
		if errResult := rejectUnknownArguments(spec, args); errResult != nil {
			return errResult, nil
		}

		values, errResult := coerceArguments(spec, args)
		if errResult != nil {
			return errResult, nil
		}

		// callerProvided records which parameters the caller explicitly
		// supplied (present and non-null), captured BEFORE the scope fallback
		// below writes filled defaults into values — a fallback fill is never
		// "caller-provided". It drives the explicit-empty forwarding rule in
		// the query build.
		callerProvided := make(map[string]bool, len(values))
		for name := range values {
			callerProvided[name] = true
		}

		// Scope fallback for the declared workspace_id/app_id/environment_id
		// params (see applyScopeFallback):
		//
		//   - All-optional scope trio (available-packs: all 3 optional):
		//     omitting all 3 keeps the scope-free platform-roster mode; naming
		//     any one selects scoped mode and fills its siblings from default.
		//   - Every other route: spec-required scope params fill from default
		//     when empty as today; spec-optional scope params fill from default
		//     ONLY when the caller named no scope at all, so a call that names
		//     a scope itself (e.g. get_runtime_usage with workspace_id only, or
		//     list_segments without environment_id) is taken as it is.
		applyScopeFallback(spec, values, scope)

		if errResult := requireParams(spec, values); errResult != nil {
			return errResult, nil
		}

		path := spec.Path
		query := url.Values{}
		for _, param := range spec.Params {
			value := values[param.Name]
			switch param.In {
			case "path":
				// Path params are always required, so value is non-empty here.
				// PathEscape keeps '/' as data on the wire (Go 1.22 ServeMux
				// treats %2F as data, never a separator), but dot segments are
				// unreserved and would pass through verbatim into upstream
				// clean-path 301s onto ancestor paths — no real key is ever a
				// dot segment, so reject them outright as defense-in-depth.
				if value == "." || value == ".." {
					return toolErrorf("%s must not be a dot segment", param.Name), nil
				}
				path = strings.ReplaceAll(path, "{"+param.Name+"}", url.PathEscape(value))
			case "query":
				// Non-empty values always forward. An EMPTY value forwards
				// ONLY for parameters the generator marked ForwardExplicitEmpty
				// — the few whose spec text gives an explicitly provided empty
				// distinct semantics (the crash routes' source="" scopes to the
				// bare-app component, distinct from omitting source for no
				// component filter) — and only when the caller actually
				// provided it (a scope-fallback fill is never caller-provided).
				// Every UNMARKED parameter treats an explicit empty as omitted,
				// the historical rule: forwarding name= where the spec gives it
				// no meaning turns "no filter" into an upstream validation
				// error (e.g. the segmentation source enum client|server|
				// backend). Scope params are never marked (toolgen rejects
				// that) and stay exempt as defense-in-depth — "" there selects
				// the default-scope fallback (see applyScopeFallback), never an
				// empty upstream value.
				if value != "" || (param.ForwardExplicitEmpty && callerProvided[param.Name] && !tools.IsScopeParam(param.Name)) {
					query.Set(param.Name, value)
				}
			}
		}

		body, err := client.Get(ctx, path, query)
		if err != nil {
			return toolError(err), nil
		}
		return rawJSONResult(body), nil
	}
}

// applyScopeFallback fills empty declared scope-trio params from the server's
// DefaultScope. On an all-optional 3-param trio (get_available_packs), omitting
// all three keeps the scope-free mode while naming any one fills its siblings.
// On every other route, required scope params always fill from DefaultScope
// when empty, and optional scope params fill only when the caller named no
// scope at all so explicit partial scopes (e.g. workspace-wide usage or
// cross-environment segment listing) are taken as supplied.
func applyScopeFallback(spec tools.ToolSpec, values map[string]string, scope DefaultScope) {
	callerNamedScope := false
	hasRequiredScope := false
	scopeCount := 0
	for _, param := range spec.Params {
		if !tools.IsScopeParam(param.Name) {
			continue
		}
		scopeCount++
		if param.Required {
			hasRequiredScope = true
		}
		if values[param.Name] != "" {
			callerNamedScope = true
		}
	}
	optionalTrio := !hasRequiredScope && scopeCount == 3
	for _, param := range spec.Params {
		if !tools.IsScopeParam(param.Name) || values[param.Name] != "" {
			continue
		}
		if param.Required {
			values[param.Name] = strings.TrimSpace(scope.scopeFallback(param.Name))
		} else if optionalTrio {
			if callerNamedScope {
				values[param.Name] = strings.TrimSpace(scope.scopeFallback(param.Name))
			}
		} else if !callerNamedScope {
			values[param.Name] = strings.TrimSpace(scope.scopeFallback(param.Name))
		}
	}
}

// decodeArguments unmarshals the raw tools/call arguments into a map. Absent
// or null arguments are tolerated as an empty map; anything that is not a JSON
// object is a clean tool error.
func decodeArguments(raw json.RawMessage) (map[string]any, *mcp.CallToolResult) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return map[string]any{}, nil
	}
	var args map[string]any
	if err := json.Unmarshal([]byte(trimmed), &args); err != nil {
		return nil, toolErrorf("arguments must be a JSON object: %v", err)
	}
	if args == nil {
		args = map[string]any{}
	}
	return args, nil
}

// rejectUnknownArguments enforces the input schema's additionalProperties:
// false, since the low-level SDK path does not validate.
func rejectUnknownArguments(spec tools.ToolSpec, args map[string]any) *mcp.CallToolResult {
	known := make(map[string]bool, len(spec.Params))
	for _, param := range spec.Params {
		known[param.Name] = true
	}
	var unknown []string
	for name := range args {
		if !known[name] {
			unknown = append(unknown, name)
		}
	}
	if len(unknown) == 0 {
		return nil
	}
	sort.Strings(unknown)
	return toolErrorf("unknown parameter(s): %s (see the tool's input schema)", strings.Join(unknown, ", "))
}

// coerceArguments converts the provided argument values into trimmed strings
// ready for path/query slots. Numbers and bools are stringified via strconv;
// objects and arrays are rejected with a clean tool error. JSON null values
// are treated as omitted.
func coerceArguments(spec tools.ToolSpec, args map[string]any) (map[string]string, *mcp.CallToolResult) {
	values := make(map[string]string, len(spec.Params))
	for _, param := range spec.Params {
		raw, ok := args[param.Name]
		if !ok || raw == nil {
			continue
		}
		value, err := coerceToString(param, raw)
		if err != nil {
			return nil, toolErrorf("%s", err.Error())
		}
		values[param.Name] = strings.TrimSpace(value)
	}
	return values, nil
}

func coerceToString(param tools.ParamSpec, value any) (string, error) {
	switch v := value.(type) {
	case string:
		return coerceStringForType(param, v)
	case bool:
		if param.Type == "integer" {
			return "", fmt.Errorf("parameter %q must be an integer", param.Name)
		}
		return strconv.FormatBool(v), nil
	case float64:
		if param.Type == "boolean" {
			return "", fmt.Errorf("parameter %q must be a boolean (true or false)", param.Name)
		}
		if param.Type == "integer" {
			if v != math.Trunc(v) || math.Abs(v) > 1<<53 {
				return "", fmt.Errorf("parameter %q must be an integer", param.Name)
			}
			return strconv.FormatInt(int64(v), 10), nil
		}
		return strconv.FormatFloat(v, 'f', -1, 64), nil
	default:
		return "", fmt.Errorf("parameter %q must be a scalar (string, number, or boolean), not %T", param.Name, value)
	}
}

// coerceStringForType validates a JSON-string argument against the parameter's
// declared scalar type LOCALLY, so a typo like {"limit":"abc"} is a clean tool
// error instead of an upstream 400. Whitespace-only strings normalize to the
// empty string — an EXPLICIT empty, forwarded only for query params marked
// ForwardExplicitEmpty and treated as omitted everywhere else (see the query
// build in makeToolHandler); for scope params it selects the default-scope
// fallback as before. Valid integer/boolean strings are normalized via
// re-formatting ("025" → "25").
func coerceStringForType(param tools.ParamSpec, value string) (string, error) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return "", nil
	}
	switch param.Type {
	case "integer":
		n, err := strconv.ParseInt(trimmed, 10, 64)
		if err != nil {
			return "", fmt.Errorf("parameter %q must be an integer", param.Name)
		}
		return strconv.FormatInt(n, 10), nil
	case "boolean":
		if trimmed != "true" && trimmed != "false" {
			return "", fmt.Errorf("parameter %q must be a boolean (true or false)", param.Name)
		}
		return trimmed, nil
	}
	return value, nil
}

// requireParams validates spec-required parameters after the scope fallback.
// Missing scope parameters keep the original hand-written tools' friendly
// error (and take precedence, matching the old check order); other missing
// required parameters get a "<name> is required" error.
func requireParams(spec tools.ToolSpec, values map[string]string) *mcp.CallToolResult {
	var missingScope, missingOther []string
	for _, param := range spec.Params {
		if !param.Required || values[param.Name] != "" {
			continue
		}
		if tools.IsScopeParam(param.Name) {
			missingScope = append(missingScope, param.Name)
		} else {
			missingOther = append(missingOther, param.Name)
		}
	}
	if len(missingScope) > 0 {
		return toolErrorf(
			"missing required scope: %s (provide it as a tool parameter or configure the server default scope)",
			strings.Join(missingScope, ", "),
		)
	}
	if len(missingOther) == 1 {
		return toolErrorf("%s is required", missingOther[0])
	}
	if len(missingOther) > 1 {
		return toolErrorf("%s are required", strings.Join(missingOther, ", "))
	}
	return nil
}

// rawJSONResult wraps a verbatim analytics JSON body as a successful tool result.
// The body is returned as text content so the model sees the exact upstream JSON.
func rawJSONResult(body json.RawMessage) *mcp.CallToolResult {
	return &mcp.CallToolResult{
		Content: []mcp.Content{&mcp.TextContent{Text: string(body)}},
	}
}

// toolError maps any error (including a mapped *analytics.APIError for 400/401/403/5xx)
// to an isError tool result, so a failed analytics call surfaces a clean message
// to the model and never panics the serve loop.
func toolError(err error) *mcp.CallToolResult {
	var apiErr *analytics.APIError
	if errors.As(err, &apiErr) {
		return toolErrorf("%s", apiErr.Error())
	}
	return toolErrorf("%s", err.Error())
}

func toolErrorf(format string, args ...any) *mcp.CallToolResult {
	return &mcp.CallToolResult{
		IsError: true,
		Content: []mcp.Content{&mcp.TextContent{Text: fmt.Sprintf(format, args...)}},
	}
}
