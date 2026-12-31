// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package condition

import (
	_ "embed"
	"encoding/json"
	"maps"
	"slices"
)

// Schema is the JSON Schema of the grammar of a condition (and of its values), written by hand beside the parser: a JSON object of the
// entries z0_condition and z0_value of components/schemas. The tests in this package hold it to the documents the parser reads.
//
//go:embed condition.schema.json
var grammar []byte

var Schema = WithCalls(grammar, "z0_value", "oneOf")

// WithCalls adds each call with the arity its parser takes. In an input,
// its arguments may themselves contain reads.
func WithCalls(raw []byte, name, union string) []byte {
	var doc map[string]map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		panic(err)
	}
	groups := map[int][]string{}
	for _, fn := range functions() {
		in, _, _ := sig(fn)
		groups[len(in)] = append(groups[len(in)], fn)
	}
	forms := doc[name][union].([]any)
	for _, n := range slices.Sorted(maps.Keys(groups)) {
		forms = append(forms, map[string]any{"type": "object", "minProperties": 1, "maxProperties": 1,
			"propertyNames":        map[string]any{"enum": groups[n]},
			"additionalProperties": map[string]any{"type": "array", "minItems": n, "maxItems": n, "items": map[string]any{"anyOf": []any{map[string]string{"type": "null"}, map[string]string{"$ref": "#/components/schemas/" + name}}}},
		})
	}
	doc[name][union] = forms
	b, err := json.Marshal(doc)
	if err != nil {
		panic(err)
	}
	return b
}
