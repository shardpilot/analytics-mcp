package tools

import "github.com/google/jsonschema-go/jsonschema"

// Scope parameter names that fall back to the server's configured default
// scope (ANALYTICS_WORKSPACE_ID / ANALYTICS_APP_ID / ANALYTICS_ENVIRONMENT_ID)
// when a tool call omits them.
const (
	ScopeParamWorkspaceID   = "workspace_id"
	ScopeParamAppID         = "app_id"
	ScopeParamEnvironmentID = "environment_id"
)

// IsScopeParam reports whether name is one of the scope-fallback trio.
func IsScopeParam(name string) bool {
	switch name {
	case ScopeParamWorkspaceID, ScopeParamAppID, ScopeParamEnvironmentID:
		return true
	}
	return false
}

// scopeParamBaseDescriptions provides a human description for the scope trio
// when the OpenAPI parameter carries none (the shared components/parameters
// entries are description-less).
var scopeParamBaseDescriptions = map[string]string{
	ScopeParamWorkspaceID:   "ShardPilot workspace id.",
	ScopeParamAppID:         "ShardPilot app id.",
	ScopeParamEnvironmentID: "ShardPilot environment id.",
}

// scopeFallbackNote is appended to SPEC-REQUIRED scope parameters so the model
// knows omission is safe when the server default scope is configured.
// scopeFreeNote is appended to SPEC-OPTIONAL scope parameters instead: those
// carry real omission semantics (scope-free modes), so the server default is
// deliberately NOT applied when ALL of them are omitted — but supplying any
// one of them selects scoped mode, and the remaining scope params fill from
// the server default (optional-trio routes are all-or-nothing scoped upstream,
// so a half-scope would always 400).
const (
	scopeFallbackNote = "Optional; falls back to the server's configured default scope when omitted."
	scopeFreeNote     = "Optional; omitting ALL scope fields keeps the call scope-free (the server's default scope is NOT applied). Supplying ANY scope field switches to scoped mode and fills the remaining scope fields from the server's default scope."
)

// BuildInputSchema derives the MCP tool input schema (JSON Schema 2020-12)
// for one generated ToolSpec:
//
//   - type object with one property per parameter (type / description / enum);
//   - required = the spec-required parameters EXCEPT the scope trio
//     (workspace_id / app_id / environment_id) — those are always advertised
//     as optional because the server's default scope can supply them, exactly
//     like the original hand-written tools; the generic handler enforces
//     requiredness after applying that fallback;
//   - additionalProperties: false (the handler also rejects unknown keys,
//     since the SDK's low-level AddTool path performs no validation).
func BuildInputSchema(spec ToolSpec) *jsonschema.Schema {
	properties := make(map[string]*jsonschema.Schema, len(spec.Params))
	var required []string

	for _, param := range spec.Params {
		prop := &jsonschema.Schema{
			Type:        param.Type,
			Description: param.Description,
		}
		if len(param.Enum) > 0 {
			enum := make([]any, len(param.Enum))
			for i, v := range param.Enum {
				enum[i] = v
			}
			prop.Enum = enum
		} else if len(param.IntEnum) > 0 {
			enum := make([]any, len(param.IntEnum))
			for i, v := range param.IntEnum {
				enum[i] = v
			}
			prop.Enum = enum
		}
		if IsScopeParam(param.Name) {
			if prop.Description == "" {
				prop.Description = scopeParamBaseDescriptions[param.Name]
				if param.Required {
					prop.Description += " " + scopeFallbackNote
				} else {
					prop.Description += " " + scopeFreeNote
				}
			}
		} else if param.Required {
			required = append(required, param.Name)
		}
		properties[param.Name] = prop
	}

	return &jsonschema.Schema{
		Type:       "object",
		Properties: properties,
		Required:   required,
		// {"not": {}} is the schema-object spelling of additionalProperties:
		// false — it validates no value, so unknown keys are rejected.
		AdditionalProperties: &jsonschema.Schema{Not: &jsonschema.Schema{}},
	}
}
