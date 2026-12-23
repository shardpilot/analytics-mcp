// Command toolgen regenerates internal/tools/tools_generated.go — the MCP
// read-tool roster — from the two vendored Analytics API OpenAPI specs.
//
// Usage:
//
//	go run ./cmd/toolgen \
//	  -query openapi/analytics-query.v1.yaml \
//	  -metadata openapi/analytics-metadata.v1.yaml \
//	  -out internal/tools/tools_generated.go
//
// The generator is deterministic. It sorts tools by path, preserves parameter
// order, and names the route in an error when it encounters an unsupported
// contract.
package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/shardpilot/analytics-mcp/internal/toolgen"
)

func main() {
	queryPath := flag.String("query", "openapi/analytics-query.v1.yaml", "path to the vendored analytics-query OpenAPI spec")
	metadataPath := flag.String("metadata", "openapi/analytics-metadata.v1.yaml", "path to the vendored analytics-metadata OpenAPI spec")
	descriptionsPath := flag.String("descriptions", "", "optional path to tool descriptions YAML (defaults to embedded internal/toolgen/descriptions.yaml)")
	outPath := flag.String("out", "internal/tools/tools_generated.go", "path of the generated Go file")
	flag.Parse()

	if err := run(*queryPath, *metadataPath, *descriptionsPath, *outPath); err != nil {
		fmt.Fprintf(os.Stderr, "toolgen: %v\n", err)
		os.Exit(1)
	}
}

func run(queryPath, metadataPath, descriptionsPath, outPath string) error {
	queryYAML, err := os.ReadFile(queryPath)
	if err != nil {
		return fmt.Errorf("read query spec: %w", err)
	}
	metadataYAML, err := os.ReadFile(metadataPath)
	if err != nil {
		return fmt.Errorf("read metadata spec: %w", err)
	}

	var descriptions *toolgen.Descriptions
	if descriptionsPath != "" {
		raw, err := os.ReadFile(descriptionsPath)
		if err != nil {
			return fmt.Errorf("read descriptions: %w", err)
		}
		descriptions, err = toolgen.ParseDescriptions(raw)
		if err != nil {
			return err
		}
	} else {
		descriptions, err = toolgen.DefaultDescriptions()
		if err != nil {
			return err
		}
	}

	specs, err := toolgen.GenerateWithDescriptions(queryYAML, metadataYAML, toolgen.DefaultOverrides, toolgen.DefaultEmptyValueParams, descriptions)
	if err != nil {
		return err
	}
	source, err := toolgen.Render(specs)
	if err != nil {
		return err
	}
	if err := os.WriteFile(outPath, source, 0o644); err != nil {
		return fmt.Errorf("write %s: %w", outPath, err)
	}
	fmt.Fprintf(os.Stderr, "toolgen: wrote %d tools to %s\n", len(specs), outPath)
	return nil
}
