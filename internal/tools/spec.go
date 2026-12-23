// Package tools holds the generated MCP tool roster for analytics-mcp.
//
// The tool roster is generated from the included OpenAPI documents. Each tool
// maps to one read-only HTTP operation and its input parameters.
//
// Roster formula (the contract — the count is derived, never hardcoded):
// every GET route in openapi/analytics-query.v1.yaml and
// openapi/analytics-metadata.v1.yaml, MINUS every root in the generator's
// excludedPathRoots (internal/toolgen), MINUS */csv export variants (the
// analytics client is JSON-only; the CSV routes' JSON siblings are in the
// roster).
package tools

// ToolSpec describes one generated read-only MCP tool: a GET route of
// the Analytics API plus the parameters it accepts. The MCP input schema is
// derived from it via BuildInputSchema; the generic tool handler in
// internal/mcpserver validates arguments against it and proxies the request.
type ToolSpec struct {
	// Name is the MCP tool name (snake_case). Derived from the route's
	// operationId, or from the generator's explicit override map for routes
	// without one. The names list_pack_catalog and query_pack_metric are
	// pinned by overrides and must never change.
	Name string
	// Method is always "GET" — analytics-mcp is read-only by contract.
	Method string
	// Path is the Analytics API route path. It may contain {param}
	// placeholders, each matched by a Params entry with In == "path".
	Path string
	// Description is the tool description shown to the model: the OpenAPI
	// summary, a "Read-only." marker, and the route description (truncated).
	Description string
	// Params lists the route's parameters in spec order.
	Params []ParamSpec
}

// ParamSpec describes one tool parameter sourced from an OpenAPI parameter.
type ParamSpec struct {
	// Name is the wire name of the parameter (query key or path placeholder).
	Name string
	// In is the parameter location: "query" or "path" (the generator rejects
	// every other OpenAPI location).
	In string
	// Required mirrors the OpenAPI required flag. Scope parameters
	// (workspace_id / app_id / environment_id) keep their spec-level flag
	// here, but are always advertised as OPTIONAL in the MCP input schema
	// because the server's default scope can satisfy them; the handler
	// enforces requiredness after applying that fallback.
	Required bool
	// Type is the parameter's scalar JSON type: "string", "integer", or "boolean".
	Type string
	// Description is the OpenAPI parameter description (whitespace-collapsed).
	Description string
	// Enum lists the allowed values for enum-constrained string parameters.
	Enum []string
	// IntEnum lists the allowed values for enum-constrained integer parameters.
	IntEnum []int
	// ForwardExplicitEmpty marks the few query parameters whose vendored-spec
	// descriptions give an EXPLICITLY PROVIDED empty value distinct semantics
	// from omission (the crash routes' source="" scopes to the bare-app
	// component; omitting source means no component filter). The generic
	// handler forwards a caller-provided empty value as name= ONLY for marked
	// parameters; everywhere else an explicit empty is treated as omitted.
	// Set by the generator from its hand-maintained DefaultEmptyValueParams
	// map, which rejects scope-trio and path parameters — so this is never
	// true for either.
	ForwardExplicitEmpty bool
}
