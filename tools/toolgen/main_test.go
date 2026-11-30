package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExplicitOptionalBooleanPointer(t *testing.T) {
	schema := parseSchemaMap(map[string]any{
		"type": "object",
		"properties": map[string]any{
			"confirmed": map[string]any{"type": "boolean", "x-go-pointer": true},
			"ordinary":  map[string]any{"type": "boolean"},
		},
	})
	var nested nestedTypes
	definition := buildStructDef("Answer", "", schema, &nested)

	output, err := renderTypes("api", []parsedTool{{InputStruct: definition, OutputStruct: structDef{Name: "Output"}}})
	if err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(string(output), "Confirmed *bool `json:\"confirmed,omitempty\"`") ||
		!strings.Contains(string(output), "Ordinary  bool  `json:\"ordinary,omitempty\"`") {
		t.Fatalf("unexpected generated fields: %s", output)
	}
}

func TestNestedInputAndOutputShapes(t *testing.T) {
	const schema = `    type: object
    properties:
      details:
        type: object
        %s
        properties:
          value: {type: %s}
`

	for _, title := range []string{"", "title: SharedDetails"} {
		path := filepath.Join(t.TempDir(), "probe.tool.md")

		body := "---\napiVersion: warp/v1alpha1\nkind: Tool\nmetadata: {name: probe}\nspec:\n  inputSchema:\n" +
			fmt.Sprintf(
				schema,
				title,
				"string",
			) + "  outputSchema:\n" + fmt.Sprintf(
			schema,
			title,
			"boolean",
		) + "---\n"
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}

		got, err := parseToolFile(path)
		if title != "" {
			if err == nil || !strings.Contains(err.Error(), `conflicting shapes for nested type "SharedDetails"`) {
				t.Fatalf("expected conflict, got %v", err)
			}

			continue
		}

		if err != nil {
			t.Fatal(err)
		}

		if len(got.Nested) != 2 ||
			got.InputStruct.Fields[0].GoType != "ProbeInputDetails" ||
			got.OutputStruct.Fields[0].GoType != "ProbeOutputDetails" ||
			got.Nested[0].Fields[0].GoType != "string" ||
			got.Nested[1].Fields[0].GoType != "bool" {
			t.Fatalf("unexpected definitions: %+v", got)
		}
	}
}
