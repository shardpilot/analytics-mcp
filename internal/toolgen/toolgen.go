// Package toolgen derives the analytics-mcp tool roster from the two vendored
// analytics service OpenAPI specs and renders internal/tools/tools_generated.go.
//
// It is intentionally a small, fail-loud OpenAPI subset reader, not a general
// OpenAPI library: it understands exactly the constructs the analytics specs
// use (GET operations, query/path parameters, scalar string/integer/boolean schemas,
// string and integer enums, and local $refs into components/parameters and a parameter
// schema's $ref into components/schemas) and exits with a named-route error on
// anything else, so it can never silently emit a wrong tool surface.
//
// Roster formula (the contract): every GET route from both specs MINUS every
// root in excludedPathRoots — debug surfaces and observed-event raw samples
// (raw payloads do not flow through the agent surface), the api-key management
// and auth surfaces, tenant configuration, and the console-only subtrees the analytics service
// api-key surface gate refuses: saved-analyses, identity-spine, query/crashes
// and query/steam-funnel — the chart-note reads its service layer refuses to an
// api-key principal, and MINUS */csv export variants (the analytics client
// is JSON-only — see excludedPathSuffixes). Non-GET methods are the write
// surface and are ignored by design.
//
// This paragraph names the LIST, not its members, deliberately: it enumerated
// four of them until 2026-08-22 and went stale twice in one change.
package toolgen

import (
	_ "embed"
	"fmt"
	"go/format"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"

	"github.com/shardpilot/analytics-mcp/internal/tools"
)

//go:embed descriptions.yaml
var defaultDescriptionsYAML []byte

const (
	// MaxToolDescriptionRunes bounds a single tool's description text.
	MaxToolDescriptionRunes = 300
	// MaxToolTotalRunes bounds one tool's description plus all its input descriptions.
	MaxToolTotalRunes = 1200
	// MaxRosterTotalRunes bounds the sum of all tool and input descriptions across the roster.
	MaxRosterTotalRunes = 24000
)

// Descriptions holds agent-facing tool and input prose separated from the
// service-authored OpenAPI documents.
type Descriptions struct {
	SharedParams   map[string]string           `yaml:"shared_params"`
	FilterMeanings map[string]string           `yaml:"filter_meanings"`
	FilterTools    map[string]FilterToolSpec   `yaml:"filter_tools"`
	Tools          map[string]ToolDescriptions `yaml:"tools"`
}

// FilterToolSpec records one filtered tool's semantic class and the vendored
// OpenAPI specification line that defines it.
type FilterToolSpec struct {
	Meaning  string `yaml:"meaning"`
	SpecLine string `yaml:"spec_line"`
}

// ToolDescriptions holds the prose for one generated tool and any per-tool
// parameter descriptions (which override SharedParams when both name a key).
type ToolDescriptions struct {
	Description string            `yaml:"description"`
	Params      map[string]string `yaml:"params"`
}

// ParseDescriptions decodes a YAML descriptions file, refusing unknown fields.
func ParseDescriptions(data []byte) (*Descriptions, error) {
	var d Descriptions
	dec := yaml.NewDecoder(strings.NewReader(string(data)))
	dec.KnownFields(true)
	if err := dec.Decode(&d); err != nil {
		return nil, fmt.Errorf("parse tool descriptions: %w", err)
	}
	return &d, nil
}

// DefaultDescriptions returns the repository's embedded descriptions.yaml.
func DefaultDescriptions() (*Descriptions, error) {
	return ParseDescriptions(defaultDescriptionsYAML)
}

// DefaultOverrides maps "METHOD path" to an explicit tool name. It serves two
// purposes:
//
//  1. Name preservation: list_pack_catalog and query_pack_metric predate the
//     generator and their public names must survive byte-for-byte (the
//     operationId-derived names would differ). Overrides take precedence over
//     operationIds for exactly this reason.
//  2. Naming routes without an operationId: the metadata spec's GET routes
//     carry none, so each needs an explicit entry — the generator fails loudly
//     on any GET route with neither an operationId nor an override.
var DefaultOverrides = map[string]string{
	// Name preservation (these routes HAVE operationIds; the override wins).
	"GET /v1/analytics/pack-catalog":      "list_pack_catalog",
	"GET /v1/analytics/query/pack-metric": "query_pack_metric",

	// analytics-metadata.v1.yaml GET routes (no operationIds in the spec).
	"GET /v1/analytics/tracking-plan/events":                      "list_tracking_plan_events",
	"GET /v1/analytics/tracking-plan/properties":                  "list_tracking_plan_properties",
	"GET /v1/analytics/segments":                                  "list_segments",
	"GET /v1/analytics/segments/{segment_key}":                    "get_segment",
	"GET /v1/analytics/dashboards":                                "list_dashboards",
	"GET /v1/analytics/dashboards/{dashboard_key}":                "get_dashboard",
	"GET /v1/analytics/dashboards/{dashboard_key}/preview":        "preview_dashboard",
	"GET /v1/analytics/monitors":                                  "list_monitors",
	"GET /v1/analytics/monitors/status-summary":                   "get_monitor_status_summary",
	"GET /v1/analytics/monitor-incidents":                         "list_monitor_incidents",
	"GET /v1/analytics/monitor-incidents/{incident_key}/timeline": "get_monitor_incident_timeline",
	"GET /v1/analytics/monitors/{monitor_key}/evaluation":         "get_monitor_evaluation",
	"GET /v1/analytics/monitors/{monitor_key}/evaluations":        "list_monitor_evaluations",
	"GET /v1/analytics/monitors/{monitor_key}/sink-routes":        "list_monitor_sink_routes",
	"GET /v1/analytics/monitors/{monitor_key}/escalation-policy":  "get_monitor_escalation_policy",
	"GET /v1/analytics/notification-sinks":                        "list_notification_sinks",
	"GET /v1/analytics/market-watchlist":                          "list_market_watchlist",
	"GET /v1/analytics/signals":                                   "list_signals",
	"GET /v1/analytics/observed-events":                           "list_observed_events",
	"GET /v1/analytics/dashboard-digests":                         "list_dashboard_digests",
	"GET /v1/analytics/tracking-plan/activity":                    "get_tracking_plan_activity",
}

// DefaultEmptyValueParams marks the exact query parameters whose vendored-spec
// descriptions define EXPLICIT-EMPTY semantics distinct from omission, keyed by
// "METHOD path" like DefaultOverrides. The generic handler forwards a
// caller-provided empty value as name= ONLY for parameters marked here; every
// other parameter treats an explicit empty as omitted (the historical rule),
// because forwarding name= where the spec gives it no meaning turns "no filter"
// into an upstream validation error (e.g. the segmentation/funnel/retention
// source enum client|server|backend).
//
// Current entries: the crash routes' component-slug source filter —
// "An explicit empty value scopes to the bare-app component; omit for no
// source filter."
//
// The map is EMPTY as of 2026-08-22: every entry keyed a crash route, and those
// routes left the roster (excludedPathRoots). The examples above describe the
// semantics a future entry would encode, not entries that exist.
//
// Like DefaultOverrides, the map is validated against the generated roster: an
// entry naming a route or parameter that does not exist fails generation
// (stale-marker protection), and marking a path or scope-trio parameter is
// rejected outright — path params are required non-empty, and on the scope
// trio "" selects the default-scope fallback and is never sent empty.
//
// EMPTY since 2026-08-22: every entry keyed the crash query routes, which are
// now excluded wholesale (see excludedPathRoots). The map stays because its
// stale-marker protection is what caught the coupling — adding the denylist
// root alone left these three keys matching no generated route, and generation
// failed rather than silently dropping a forwarding rule for tools that no
// longer exist. That is the behaviour to preserve, not the entries.
var DefaultEmptyValueParams = map[string][]string{}

// excludedPathRoots are route families that must never become tools: debug
// surfaces, the analytics API-key management surface, the auth surface, the
// observed-event raw samples, the saved-analyses subtree, the identity-spine
// subtree, the crash and steam-funnel query subtrees, the chart-note reads, and
// tenant truth-source configuration. Matching is a
// TRUE prefix glob (the documented `*` form): a denylist fails safe, so even
// an unexpected sibling like /v1/analytics/api-keysFOO stays excluded.
//
// observed-events/samples is excluded by the same posture that excludes
// /v1/analytics/debug/*: both return raw, attacker-controlled, schema-less
// event payloads, and raw payloads do not flow through the agent surface. The
// observed-events INBOX route stays in the roster — an agent can see observed
// names, counts, and inferred types to reason about the tracking plan; it
// cannot pull the payload bodies through a long-lived agent credential.
//
// saved-analyses is excluded by an auth-boundary posture rather than a
// payload one: the subtree is session/JWT (console) authentication only.
// Its spec text carves exchanged api-key tokens and this toolgen out of the
// whole subtree (api-key or MCP exposure of saved
// definitions is a v1 non-goal), so a generated tool could never
// authenticate; excluding the root keeps the roster honest and covers any
// future subroute fail-safe.
//
// query/crashes is excluded on the same auth boundary, and for the same reason
// spelled out for identity-spine below. The analytics service's api-key surface
// gate carves the prefix OUT — "crash serving is console (user-JWT)
// territory — diagnostic crash data is not part of the agent/api-key read
// surface" — and re-admits it through exactly one door,
// s2sServiceCrashSurfaceAllowed, whose first condition is
// `principal.AuthnMode != S2SReadTokenAuthnMode`. This server exchanges an
// api-key (APIKeyTokenAuthnMode), so it fails that check BEFORE scopes are
// consulted: no grant reaches it. Until this entry existed the roster
// advertised FOUR crash tools — get_runtime_crashes, get_runtime_crash_groups,
// get_runtime_crash_health and get_runtime_crash_timeseries — all of which
// returned 403 (the roster went 41 -> 37). A 403 is worse
// than absence, because the agent reads it as a permission problem it might
// solve and spends turns retrying rather than reporting the capability as
// unavailable. The root form covers the whole subtree, including routes a
// later re-vendor adds under it.
//
// query/steam-funnel is excluded on the same auth boundary, and its exclusion
// was OWED rather than discretionary: the analytics service's carve-out comment
// says in as many words that "the analytics-mcp toolgen roster must carry the
// paired exclusion before any re-vendor ingests an OpenAPI with these paths
// (the saved-analyses precedent)". It did not, and get_runtime_steam_funnel
// shipped as a second always-403 tool alongside the crash four — found on
// 2026-08-22 by enumerating the gate rather than the reported symptom.
//
// It is also the carve-out that matters most to mirror: the upstream design puts this
// route's RBAC action in the READ family, so the surface gate is the ONLY
// console-auth enforcement on it. A roster entry here is not merely useless,
// it advertises a console-only aggregate as an agent capability.
//
// identity-spine is excluded on the same auth boundary. Its Link Forge read is
// gated on `manage_identity_spine`, which the spec classifies as a WRITE action
// held by project admins and explicitly denied to api-key principals — "which
// are additionally excluded structurally by the api-key surface gate". This
// server IS an api-key principal (internal/analytics/tokensource.go exchanges
// the configured key), so requests from the tool would fail authorization.
// The exclusion covers the entire write-classified subtree.
var excludedPathRoots = []string{
	"/internal",
	"/v1/analytics/debug",
	"/v1/analytics/api-keys",
	"/v1/analytics/market-truth-source", // Tenant configuration, not analytics.
	"/v1/auth",
	"/v1/analytics/observed-events/samples",
	"/v1/analytics/saved-analyses",
	"/v1/analytics/identity-spine",
	"/v1/analytics/query/crashes",
	"/v1/analytics/query/overview-calendar",
	// Test sessions require a code. Claim review requires a human session.
	"/v1/analytics/query/attribution-test-signals",
	"/v1/analytics/attribution/claim-review",
	// Findings are sentences for signed-in members. A key gets 403 and reads the facts.
	"/v1/analytics/findings",
	"/v1/analytics/query/steam-funnel",
	"/v1/analytics/monitor-incident-acknowledgements",
	"/v1/analytics/shared-channels",
	"/v1/analytics/shared-definitions",
	"/v1/analytics/shared-operations",
	"/v1/analytics/apps/{app_id}/studio-briefs",
	// The chart-note reads pass the api-key surface gate, but the analytics service's
	// service layer refuses every api-key principal there: requireAnnotationCaller
	// (internal/metadata/authorized_service.go) returns 403 "a console account is
	// required" when principal.APIKeyID is set, for GET annotations/{id},
	// annotations/hidden and context-events alike. Every tool under them could
	// only 403. The root form covers later note reads, which share the check.
	"/v1/analytics/annotations",
	"/v1/analytics/context-events",
}

// excludedPathSuffixes are route-SHAPE exclusions applied alongside the root
// denylist. "/csv" excludes the CSV export siblings of the JSON query routes
// (GET /v1/analytics/query/event-segmentation/csv etc.): the analytics client
// is JSON-only — it sends Accept: application/json and returns bodies as JSON
// tool results — while the specs document those routes' 200 responses as
// text/csv only, so a registered CSV tool could never succeed against an
// Accept-honoring upstream. Nothing is lost: each CSV route is documented as
// an identical-parameter sibling of its JSON route, which IS in the roster.
// Drop this exclusion only when the generated tool metadata and the client
// carry per-route media types.
var excludedPathSuffixes = []string{
	"/csv",
}

// httpMethodKeys are the path-item keys the generator recognizes. GET routes
// become tools. The remaining methods are ignored. Path-level parameters
// apply to the GET. Unknown keys such as $ref and servers fail generation.
var httpMethodKeys = map[string]bool{
	"get": true, "post": true, "put": true, "patch": true,
	"delete": true, "head": true, "options": true, "trace": true,
}

// ignoredPathItemKeys are documentation-only path-item keys that cannot affect
// the generated tool surface.
var ignoredPathItemKeys = map[string]bool{"summary": true, "description": true}

const (
	parameterRefPrefix = "#/components/parameters/"
	schemaRefPrefix    = "#/components/schemas/"
)

// document is the OpenAPI subset the generator reads.
type document struct {
	Paths      map[string]map[string]yaml.Node `yaml:"paths"`
	Components struct {
		Parameters map[string]yaml.Node `yaml:"parameters"`
		Schemas    map[string]yaml.Node `yaml:"schemas"`
	} `yaml:"components"`
}

type operation struct {
	OperationID string      `yaml:"operationId"`
	Summary     string      `yaml:"summary"`
	Description string      `yaml:"description"`
	Parameters  []yaml.Node `yaml:"parameters"`
}

type parameter struct {
	Ref         string      `yaml:"$ref"`
	Name        string      `yaml:"name"`
	In          string      `yaml:"in"`
	Required    bool        `yaml:"required"`
	Description string      `yaml:"description"`
	Schema      *schemaNode `yaml:"schema"`
}

type schemaNode struct {
	Ref     string `yaml:"$ref"`
	Type    string `yaml:"type"`
	Enum    []any  `yaml:"enum"`
	Minimum any    `yaml:"minimum"`
	Maximum any    `yaml:"maximum"`
	Default any    `yaml:"default"`
}

// Generate parses both vendored specs and derives the deterministic tool
// roster using the repository's embedded descriptions.yaml.
func Generate(queryYAML, metadataYAML []byte, overrides map[string]string, emptyValueParams map[string][]string) ([]tools.ToolSpec, error) {
	descriptions, err := DefaultDescriptions()
	if err != nil {
		return nil, err
	}
	return GenerateWithDescriptions(queryYAML, metadataYAML, overrides, emptyValueParams, descriptions)
}

// GenerateWithDescriptions parses both vendored specs and derives the
// deterministic tool roster: GET routes minus the excluded families, sorted by
// Path then Method, parameters in spec order. Names, types, enums, integer
// bounds, and requiredness come from the OpenAPI specs; all tool and parameter
// descriptions come from descriptions (missing or stale entries fail loudly).
func GenerateWithDescriptions(queryYAML, metadataYAML []byte, overrides map[string]string, emptyValueParams map[string][]string, descriptions *Descriptions) ([]tools.ToolSpec, error) {
	if descriptions == nil {
		return nil, fmt.Errorf("tool descriptions must not be nil")
	}
	type sourceSpec struct {
		label string
		data  []byte
	}
	sources := []sourceSpec{
		{label: "analytics-query.v1.yaml", data: queryYAML},
		{label: "analytics-metadata.v1.yaml", data: metadataYAML},
	}

	var specs []tools.ToolSpec
	seenRoutes := map[string]string{} // "METHOD path" -> source label
	usedOverrides := map[string]bool{}
	usedTools := map[string]bool{}
	usedShared := map[string]bool{}
	usedFilterTools := map[string]bool{}
	usedFilterMeanings := map[string]bool{}

	for _, src := range sources {
		var doc document
		if err := yaml.Unmarshal(src.data, &doc); err != nil {
			return nil, fmt.Errorf("%s: parse YAML: %w", src.label, err)
		}
		fromDoc, err := deriveFromDocument(&doc, src.label, overrides, usedOverrides, descriptions, usedTools, usedShared, usedFilterTools, usedFilterMeanings)
		if err != nil {
			return nil, err
		}
		for _, spec := range fromDoc {
			route := spec.Method + " " + spec.Path
			if prev, dup := seenRoutes[route]; dup {
				return nil, fmt.Errorf("route %s defined in both %s and %s", route, prev, src.label)
			}
			seenRoutes[route] = src.label
		}
		specs = append(specs, fromDoc...)
	}

	for key := range overrides {
		if !usedOverrides[key] {
			return nil, fmt.Errorf("override entry %q matched no generated route (stale override?)", key)
		}
	}

	if err := checkUnusedDescriptions(descriptions, usedTools, usedShared, usedFilterTools, usedFilterMeanings); err != nil {
		return nil, err
	}

	sort.Slice(specs, func(i, j int) bool {
		if specs[i].Path != specs[j].Path {
			return specs[i].Path < specs[j].Path
		}
		return specs[i].Method < specs[j].Method
	})

	names := map[string]string{}
	for _, spec := range specs {
		if prev, dup := names[spec.Name]; dup {
			return nil, fmt.Errorf("duplicate tool name %q (%s and %s %s)", spec.Name, prev, spec.Method, spec.Path)
		}
		names[spec.Name] = spec.Method + " " + spec.Path
	}

	if err := applyEmptyValueParams(specs, emptyValueParams); err != nil {
		return nil, err
	}
	return specs, nil
}

func checkUnusedDescriptions(descriptions *Descriptions, usedTools, usedShared, usedFilterTools, usedFilterMeanings map[string]bool) error {
	toolNames := make([]string, 0, len(descriptions.Tools))
	for name := range descriptions.Tools {
		toolNames = append(toolNames, name)
	}
	sort.Strings(toolNames)
	for _, name := range toolNames {
		if !usedTools[name] {
			return fmt.Errorf("descriptions entry for tool %q matched no generated route (stale description?)", name)
		}
	}

	sharedNames := make([]string, 0, len(descriptions.SharedParams))
	for name := range descriptions.SharedParams {
		sharedNames = append(sharedNames, name)
	}
	sort.Strings(sharedNames)
	for _, name := range sharedNames {
		if !usedShared[name] {
			return fmt.Errorf("descriptions shared_params entry %q matched no parameter (stale shared description?)", name)
		}
	}

	filterToolNames := make([]string, 0, len(descriptions.FilterTools))
	for name := range descriptions.FilterTools {
		filterToolNames = append(filterToolNames, name)
	}
	sort.Strings(filterToolNames)
	for _, name := range filterToolNames {
		if !usedFilterTools[name] {
			return fmt.Errorf("descriptions filter_tools entry %q matched no generated tool filters parameter (stale entry?)", name)
		}
	}

	filterMeaningNames := make([]string, 0, len(descriptions.FilterMeanings))
	for name := range descriptions.FilterMeanings {
		filterMeaningNames = append(filterMeaningNames, name)
	}
	sort.Strings(filterMeaningNames)
	for _, name := range filterMeaningNames {
		if !usedFilterMeanings[name] {
			return fmt.Errorf("descriptions filter_meanings entry %q matched no filter_tools entry (stale meaning?)", name)
		}
	}
	return nil
}

// applyEmptyValueParams sets ForwardExplicitEmpty on exactly the (route, query
// parameter) pairs listed in emptyValueParams. It fails loudly — mirroring the
// stale-override guard — on any entry that matches nothing in the generated
// roster, so a spec re-vendor that renames or drops a marked route/parameter
// breaks toolgen instead of silently shipping a stale marker list. Marking a
// non-query parameter or a scope-trio parameter is always an error: path
// params are required non-empty, and the scope trio's "" selects the
// default-scope fallback (never an empty upstream value).
func applyEmptyValueParams(specs []tools.ToolSpec, emptyValueParams map[string][]string) error {
	byRoute := make(map[string]*tools.ToolSpec, len(specs))
	for i := range specs {
		byRoute[specs[i].Method+" "+specs[i].Path] = &specs[i]
	}

	// Deterministic iteration: first failure wins, stable run-to-run.
	routes := make([]string, 0, len(emptyValueParams))
	for route := range emptyValueParams {
		routes = append(routes, route)
	}
	sort.Strings(routes)

	for _, route := range routes {
		spec, ok := byRoute[route]
		if !ok {
			return fmt.Errorf("emptyValueParams entry %q matched no generated route (stale entry?)", route)
		}
		for _, name := range emptyValueParams[route] {
			var param *tools.ParamSpec
			for i := range spec.Params {
				if spec.Params[i].Name == name {
					param = &spec.Params[i]
					break
				}
			}
			if param == nil {
				return fmt.Errorf("emptyValueParams entry %q names parameter %q, which the route does not declare (stale entry?)", route, name)
			}
			if param.In != "query" {
				return fmt.Errorf("emptyValueParams entry %q names parameter %q with in:%q — only query parameters can carry explicit-empty semantics", route, name, param.In)
			}
			if tools.IsScopeParam(name) {
				return fmt.Errorf("emptyValueParams entry %q names scope parameter %q — the scope trio's \"\" selects the default-scope fallback and is never sent empty", route, name)
			}
			param.ForwardExplicitEmpty = true
		}
	}
	return nil
}

func deriveFromDocument(doc *document, label string, overrides map[string]string, usedOverrides map[string]bool, descriptions *Descriptions, usedTools, usedShared, usedFilterTools, usedFilterMeanings map[string]bool) ([]tools.ToolSpec, error) {
	// Deterministic iteration: visit paths in sorted order so error messages
	// (first failure wins) are stable run-to-run.
	paths := make([]string, 0, len(doc.Paths))
	for path := range doc.Paths {
		paths = append(paths, path)
	}
	sort.Strings(paths)

	var specs []tools.ToolSpec
	for _, path := range paths {
		if isExcludedPath(path) {
			continue
		}
		item := doc.Paths[path]
		keys := make([]string, 0, len(item))
		for key := range item {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			if ignoredPathItemKeys[key] || key == "parameters" {
				continue
			}
			if !httpMethodKeys[key] {
				return nil, fmt.Errorf("%s: path %s has unsupported path-item key %q (only HTTP methods and parameters are modeled; path-level $ref/servers are not)", label, path, key)
			}
		}

		getNode, ok := item["get"]
		if !ok {
			continue // non-GET-only path: the write surface, ignored by design.
		}

		var op operation
		if err := getNode.Decode(&op); err != nil {
			return nil, fmt.Errorf("%s: GET %s: decode operation: %w", label, path, err)
		}

		name, err := deriveToolName(path, op.OperationID, overrides, usedOverrides)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", label, err)
		}

		toolDesc, ok := descriptions.Tools[name]
		if !ok {
			return nil, fmt.Errorf("%s: GET %s (%s): missing tool description in descriptions.yaml", label, path, name)
		}
		usedTools[name] = true

		description, err := validateToolDescription(toolDesc.Description)
		if err != nil {
			return nil, fmt.Errorf("%s: GET %s (%s): %w", label, path, name, err)
		}

		var pathParams []yaml.Node
		if pathParamsNode, ok := item["parameters"]; ok {
			if err := pathParamsNode.Decode(&pathParams); err != nil {
				return nil, fmt.Errorf("%s: GET %s: decode path parameters: %w", label, path, err)
			}
		}

		params, err := resolveParameters(doc, path, name, pathParams, op.Parameters, descriptions, toolDesc.Params, usedShared, usedFilterTools, usedFilterMeanings)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", label, err)
		}

		specs = append(specs, tools.ToolSpec{
			Name:        name,
			Method:      "GET",
			Path:        path,
			Description: description,
			Params:      params,
		})
	}
	return specs, nil
}

// isExcludedPath applies the roster formula's MINUS terms: the root terms as
// TRUE prefix globs (the documented `/v1/analytics/api-keys*` form — any path
// starting with an excluded root is out; a denylist must fail safe, so a
// hypothetical /v1/analytics/api-keysFOO sibling is excluded rather than
// silently exposed) and the suffix terms as suffix matches (the documented
// `*/csv` form, so a future CSV export variant is excluded automatically).
func isExcludedPath(path string) bool {
	for _, root := range excludedPathRoots {
		if strings.HasPrefix(path, root) {
			return true
		}
	}
	for _, suffix := range excludedPathSuffixes {
		if strings.HasSuffix(path, suffix) {
			return true
		}
	}
	return false
}

// deriveToolName names a GET route: the explicit override wins (this is what
// pins list_pack_catalog / query_pack_metric); otherwise snake_case of the
// operationId; otherwise the generator fails naming the route.
func deriveToolName(path, operationID string, overrides map[string]string, usedOverrides map[string]bool) (string, error) {
	key := "GET " + path
	if name, ok := overrides[key]; ok {
		usedOverrides[key] = true
		return name, nil
	}
	if operationID != "" {
		return snakeCase(operationID), nil
	}
	return "", fmt.Errorf("GET %s has neither an operationId nor an override entry — add one to DefaultOverrides", path)
}

// snakeCase converts a camelCase operationId to snake_case
// (getRuntimeRetentionGrid -> get_runtime_retention_grid). Uppercase runs are
// kept together with the convention that the last capital of a run starts the
// next word (listHTTPRoutes -> list_http_routes).
func snakeCase(s string) string {
	runes := []rune(s)
	var b strings.Builder
	for i, r := range runes {
		if unicode.IsUpper(r) {
			prevLower := i > 0 && !unicode.IsUpper(runes[i-1]) && runes[i-1] != '_'
			nextLower := i+1 < len(runes) && unicode.IsLower(runes[i+1])
			if i > 0 && (prevLower || nextLower) && runes[i-1] != '_' {
				b.WriteRune('_')
			}
			b.WriteRune(unicode.ToLower(r))
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// validateToolDescription normalizes and validates a tool description from
// descriptions.yaml: non-empty and at most MaxToolDescriptionRunes runes.
func validateToolDescription(raw string) (string, error) {
	s := collapseWhitespace(raw)
	if s == "" {
		return "", fmt.Errorf("empty tool description in descriptions.yaml")
	}
	if n := utf8.RuneCountInString(s); n > MaxToolDescriptionRunes {
		return "", fmt.Errorf("tool description is %d characters, max %d", n, MaxToolDescriptionRunes)
	}
	return s, nil
}

func collapseWhitespace(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// resolveParameters resolves path-level and operation-level parameter lists
// into ParamSpecs in spec order. An operation may override a parameter with
// the same name and location. MCP arguments cannot represent two locations
// using the same name, so reject that collision.
func resolveParameters(doc *document, path, toolName string, pathNodes []yaml.Node, opNodes []yaml.Node, descriptions *Descriptions, toolParams map[string]string, usedShared, usedFilterTools, usedFilterMeanings map[string]bool) ([]tools.ParamSpec, error) {
	type resolvedParam struct {
		spec   tools.ParamSpec
		schema *schemaNode
	}
	decodeList := func(nodes []yaml.Node) ([]resolvedParam, error) {
		var list []resolvedParam
		seen := map[string]bool{}
		for i := range nodes {
			var p parameter
			if err := nodes[i].Decode(&p); err != nil {
				return nil, fmt.Errorf("GET %s: decode parameter %d: %w", path, i, err)
			}
			resolved, err := resolveParameterRef(doc, path, &p)
			if err != nil {
				return nil, err
			}
			spec, schema, err := parameterToSpec(doc, path, resolved)
			if err != nil {
				return nil, err
			}
			if seen[spec.Name] {
				return nil, fmt.Errorf("GET %s: duplicate parameter %q", path, spec.Name)
			}
			seen[spec.Name] = true
			list = append(list, resolvedParam{spec: spec, schema: schema})
		}
		return list, nil
	}

	pathSpecs, err := decodeList(pathNodes)
	if err != nil {
		return nil, err
	}
	opSpecs, err := decodeList(opNodes)
	if err != nil {
		return nil, err
	}

	merged := make([]resolvedParam, 0, len(pathSpecs)+len(opSpecs))
	indexByName := map[string]int{}
	for _, rp := range pathSpecs {
		indexByName[rp.spec.Name] = len(merged)
		merged = append(merged, rp)
	}
	for _, rp := range opSpecs {
		if idx, exists := indexByName[rp.spec.Name]; exists {
			if merged[idx].spec.In != rp.spec.In {
				return nil, fmt.Errorf("GET %s: parameter %q has conflicting locations", path, rp.spec.Name)
			}
			merged[idx] = rp
		} else {
			indexByName[rp.spec.Name] = len(merged)
			merged = append(merged, rp)
		}
	}

	usedToolParams := map[string]bool{}
	params := make([]tools.ParamSpec, len(merged))
	for i, rp := range merged {
		var rawDesc string
		if rp.spec.Name == "filters" && len(descriptions.FilterTools) > 0 {
			if _, dupOverride := toolParams["filters"]; dupOverride {
				return nil, fmt.Errorf("GET %s (%s): parameter \"filters\" is governed by filter_tools and must not also set params.filters", path, toolName)
			}
			entry, ok := descriptions.FilterTools[toolName]
			if !ok {
				return nil, fmt.Errorf("GET %s (%s): parameter \"filters\" is missing from filter_tools in descriptions.yaml", path, toolName)
			}
			if strings.TrimSpace(entry.SpecLine) == "" {
				return nil, fmt.Errorf("GET %s (%s): filter_tools entry is missing spec_line", path, toolName)
			}
			meaningDesc, ok := descriptions.FilterMeanings[entry.Meaning]
			if !ok {
				return nil, fmt.Errorf("GET %s (%s): filter_tools meaning %q is not defined in filter_meanings", path, toolName, entry.Meaning)
			}
			rawDesc = meaningDesc
			usedFilterTools[toolName] = true
			usedFilterMeanings[entry.Meaning] = true
		} else if overrideDesc, ok := toolParams[rp.spec.Name]; ok {
			rawDesc = overrideDesc
			usedToolParams[rp.spec.Name] = true
		} else if sharedDesc, sharedOK := descriptions.SharedParams[rp.spec.Name]; sharedOK {
			rawDesc = sharedDesc
			usedShared[rp.spec.Name] = true
		} else {
			return nil, fmt.Errorf("GET %s (%s): parameter %q has no description in descriptions.yaml", path, toolName, rp.spec.Name)
		}
		desc := collapseWhitespace(rawDesc)
		if desc == "" {
			return nil, fmt.Errorf("GET %s (%s): parameter %q has an empty description in descriptions.yaml", path, toolName, rp.spec.Name)
		}
		rp.spec.Description = appendIntegerRange(desc, rp.schema)
		params[i] = rp.spec
	}

	if len(toolParams) > 0 {
		names := make([]string, 0, len(toolParams))
		for name := range toolParams {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			if !usedToolParams[name] {
				return nil, fmt.Errorf("GET %s (%s): descriptions.yaml param override %q matched no parameter (stale entry?)", path, toolName, name)
			}
		}
	}

	if err := validatePathPlaceholders(path, params); err != nil {
		return nil, err
	}
	return params, nil
}

// resolveParameterRef resolves a parameter-entry $ref, which must point under
// components/parameters of the SAME document. Every other $ref form at this
// level is an error.
func resolveParameterRef(doc *document, path string, p *parameter) (*parameter, error) {
	if p.Ref == "" {
		return p, nil
	}
	key, ok := strings.CutPrefix(p.Ref, parameterRefPrefix)
	if !ok || key == "" || strings.Contains(key, "/") {
		return nil, fmt.Errorf("GET %s: unsupported parameter $ref %q (only local refs under %s are resolved)", path, p.Ref, parameterRefPrefix)
	}
	node, ok := doc.Components.Parameters[key]
	if !ok {
		return nil, fmt.Errorf("GET %s: parameter $ref %q does not resolve (no components/parameters/%s)", path, p.Ref, key)
	}
	var resolved parameter
	if err := node.Decode(&resolved); err != nil {
		return nil, fmt.Errorf("GET %s: decode components/parameters/%s: %w", path, key, err)
	}
	if resolved.Ref != "" {
		return nil, fmt.Errorf("GET %s: components/parameters/%s is itself a $ref (%q) — chained refs are not supported", path, key, resolved.Ref)
	}
	return &resolved, nil
}

// parameterToSpec validates a resolved parameter and converts it to ParamSpec
// along with its resolved schema node (so integer bounds can be appended after
// looking up the description text).
func parameterToSpec(doc *document, path string, p *parameter) (tools.ParamSpec, *schemaNode, error) {
	var zero tools.ParamSpec
	if p.Name == "" {
		return zero, nil, fmt.Errorf("GET %s: parameter has no name", path)
	}
	if p.In != "query" && p.In != "path" {
		return zero, nil, fmt.Errorf("GET %s: parameter %q has unsupported location in:%q (only query and path are supported)", path, p.Name, p.In)
	}
	if p.In == "path" && !p.Required {
		return zero, nil, fmt.Errorf("GET %s: path parameter %q must be required:true", path, p.Name)
	}
	if p.Schema == nil {
		return zero, nil, fmt.Errorf("GET %s: parameter %q has no schema", path, p.Name)
	}

	schema, err := resolveSchemaRef(doc, path, p.Name, p.Schema)
	if err != nil {
		return zero, nil, err
	}
	if schema.Type != "string" && schema.Type != "integer" && schema.Type != "boolean" {
		return zero, nil, fmt.Errorf("GET %s: parameter %q has unsupported schema type %q (only scalar string/integer/boolean parameters are supported)", path, p.Name, schema.Type)
	}

	var enum []string
	var intEnum []int
	if len(schema.Enum) > 0 {
		switch schema.Type {
		case "string":
			enum = make([]string, len(schema.Enum))
			for i, v := range schema.Enum {
				s, ok := v.(string)
				if !ok {
					return zero, nil, fmt.Errorf("GET %s: parameter %q has a non-string enum value %v (%T)", path, p.Name, v, v)
				}
				enum[i] = s
			}
		case "integer":
			intEnum = make([]int, len(schema.Enum))
			for i, v := range schema.Enum {
				n, ok := v.(int)
				if !ok {
					return zero, nil, fmt.Errorf("GET %s: parameter %q has a non-integer enum value %v (%T)", path, p.Name, v, v)
				}
				intEnum[i] = n
			}
		default:
			return zero, nil, fmt.Errorf("GET %s: parameter %q has an unsupported enum type %q", path, p.Name, schema.Type)
		}
	}

	return tools.ParamSpec{
		Name:     p.Name,
		In:       p.In,
		Required: p.Required,
		Type:     schema.Type,
		Enum:     enum,
		IntEnum:  intEnum,
	}, schema, nil
}

// appendIntegerRange appends the complete integer range (and default, when
// declared) from the OpenAPI schema unless the text already names both bounds.
func appendIntegerRange(description string, schema *schemaNode) string {
	if low, high, ok := integerRange(schema); ok && !(names(description, low) && names(description, high)) {
		description = strings.TrimSpace(fmt.Sprintf("%s Allowed values range from %d to %d inclusive.", description, low, high))
		if value, ok := schema.Default.(int); ok && !names(description, value) {
			description += fmt.Sprintf(" The default is %d.", value)
		}
	}
	return description
}

// integerRange is the complete range of an integer. Type assertions distinguish
// absent values from explicit zeroes.
func integerRange(schema *schemaNode) (low, high int, ok bool) {
	low, hasLow := schema.Minimum.(int)
	high, hasHigh := schema.Maximum.(int)
	return low, high, schema.Type == "integer" && hasLow && hasHigh
}

// names says whether a text has a number in it, as a number of its own.
func names(text string, number int) bool {
	return slices.Contains(strings.FieldsFunc(text, func(r rune) bool { return !unicode.IsDigit(r) }), strconv.Itoa(number))
}

// resolveSchemaRef resolves a parameter schema's $ref, which must point under
// components/schemas of the SAME document and resolve to a plain scalar schema
// (the specs use this for shared string enums). Sibling keys next to the $ref
// (e.g. default) are documentation-only in OpenAPI 3.1 and are ignored. Every
// other $ref form is an error.
func resolveSchemaRef(doc *document, path, paramName string, s *schemaNode) (*schemaNode, error) {
	if s.Ref == "" {
		return s, nil
	}
	key, ok := strings.CutPrefix(s.Ref, schemaRefPrefix)
	if !ok || key == "" || strings.Contains(key, "/") {
		return nil, fmt.Errorf("GET %s: parameter %q has unsupported schema $ref %q (only local refs under %s are resolved)", path, paramName, s.Ref, schemaRefPrefix)
	}
	node, ok := doc.Components.Schemas[key]
	if !ok {
		return nil, fmt.Errorf("GET %s: parameter %q schema $ref %q does not resolve (no components/schemas/%s)", path, paramName, s.Ref, key)
	}
	var resolved schemaNode
	if err := node.Decode(&resolved); err != nil {
		return nil, fmt.Errorf("GET %s: decode components/schemas/%s: %w", path, key, err)
	}
	if resolved.Ref != "" {
		return nil, fmt.Errorf("GET %s: components/schemas/%s is itself a $ref (%q) — chained refs are not supported", path, key, resolved.Ref)
	}
	return &resolved, nil
}

// validatePathPlaceholders asserts that the {placeholder} set in the path and
// the declared in:path parameter set match exactly, so runtime substitution
// can never leave a hole or drop a value.
func validatePathPlaceholders(path string, params []tools.ParamSpec) error {
	placeholders := map[string]bool{}
	for _, segment := range strings.Split(path, "/") {
		if strings.HasPrefix(segment, "{") && strings.HasSuffix(segment, "}") {
			placeholders[segment[1:len(segment)-1]] = true
		} else if strings.ContainsAny(segment, "{}") {
			return fmt.Errorf("GET %s: malformed path segment %q", path, segment)
		}
	}
	declared := map[string]bool{}
	for _, p := range params {
		if p.In != "path" {
			continue
		}
		if !placeholders[p.Name] {
			return fmt.Errorf("GET %s: path parameter %q has no {%s} placeholder in the path", path, p.Name, p.Name)
		}
		declared[p.Name] = true
	}
	for name := range placeholders {
		if !declared[name] {
			return fmt.Errorf("GET %s: path placeholder {%s} has no declared path parameter", path, name)
		}
	}
	return nil
}

// Render emits the gofmt-formatted Go source of the generated roster file.
func Render(specs []tools.ToolSpec) ([]byte, error) {
	var b strings.Builder
	b.WriteString("// Code generated by cmd/toolgen from openapi/analytics-query.v1.yaml and openapi/analytics-metadata.v1.yaml. DO NOT EDIT.\n")
	b.WriteString("\n")
	b.WriteString("package tools\n")
	b.WriteString("\n")
	b.WriteString("// Specs is the generated read-tool roster: every GET route of the vendored\n")
	b.WriteString("// analytics OpenAPI specs minus /v1/analytics/debug/*,\n")
	b.WriteString("// /v1/analytics/api-keys*, /v1/auth/*,\n")
	b.WriteString("// /v1/analytics/observed-events/samples* and */csv export variants (the\n")
	b.WriteString("// analytics client is JSON-only), sorted by path. Regenerate with\n")
	b.WriteString("// `go run ./cmd/toolgen`.\n")
	b.WriteString("var Specs = []ToolSpec{\n")
	for _, spec := range specs {
		fmt.Fprintf(&b, "\t{\n")
		fmt.Fprintf(&b, "\t\tName:        %q,\n", spec.Name)
		fmt.Fprintf(&b, "\t\tMethod:      %q,\n", spec.Method)
		fmt.Fprintf(&b, "\t\tPath:        %q,\n", spec.Path)
		fmt.Fprintf(&b, "\t\tDescription: %q,\n", spec.Description)
		if len(spec.Params) > 0 {
			fmt.Fprintf(&b, "\t\tParams: []ParamSpec{\n")
			for _, p := range spec.Params {
				fmt.Fprintf(&b, "\t\t\t{Name: %q, In: %q, Required: %t, Type: %q", p.Name, p.In, p.Required, p.Type)
				if p.Description != "" {
					fmt.Fprintf(&b, ", Description: %q", p.Description)
				}
				if len(p.Enum) > 0 {
					fmt.Fprintf(&b, ", Enum: []string{")
					for i, e := range p.Enum {
						if i > 0 {
							b.WriteString(", ")
						}
						fmt.Fprintf(&b, "%q", e)
					}
					b.WriteString("}")
				}
				if len(p.IntEnum) > 0 {
					fmt.Fprintf(&b, ", IntEnum: []int{")
					for i, e := range p.IntEnum {
						if i > 0 {
							b.WriteString(", ")
						}
						fmt.Fprintf(&b, "%d", e)
					}
					b.WriteString("}")
				}
				if p.ForwardExplicitEmpty {
					b.WriteString(", ForwardExplicitEmpty: true")
				}
				b.WriteString("},\n")
			}
			fmt.Fprintf(&b, "\t\t},\n")
		}
		fmt.Fprintf(&b, "\t},\n")
	}
	b.WriteString("}\n")

	formatted, err := format.Source([]byte(b.String()))
	if err != nil {
		return nil, fmt.Errorf("gofmt generated source: %w", err)
	}
	return formatted, nil
}
