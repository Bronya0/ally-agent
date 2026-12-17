// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"encoding/json"
	"reflect"
	"testing"

	"ally-dev/internal/tools/schemautil"
)

func TestAnthropicInputSchemaKeepsAlternativesForSameProperty(t *testing.T) {
	var original map[string]any
	if err := json.Unmarshal([]byte(`{"type":"object","oneOf":[
		{"properties":{"limit":{"type":"string","enum":["all"]}},"required":["limit"]},
		{"properties":{"limit":{"type":"integer"}},"required":["limit"]}
	]}`), &original); err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(anthropicInputSchema(schemautil.Map(original)))
	if err != nil {
		t.Fatal(err)
	}
	var transmitted map[string]any
	if err := json.Unmarshal(payload, &transmitted); err != nil {
		t.Fatal(err)
	}
	if _, ok := transmitted["oneOf"]; ok {
		t.Fatalf("unsupported root composition: %s", payload)
	}
	props, _ := transmitted["properties"].(map[string]any)
	got, _ := props["limit"].(map[string]any)
	want := map[string]any{"anyOf": []any{map[string]any{"type": "string", "enum": []any{"all"}}, map[string]any{"type": "integer"}}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("both declared alternatives must reach model: %s", payload)
	}
}
