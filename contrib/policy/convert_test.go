// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
)

// convertDocument turns the tables of a policy document into the seed file of [Decisions] ([WithSeedFile]): one permission table per
// resource, named by the first key of its tables, with the inputs and the rows of all of them as they are. The meta rows are left out.
func convertDocument(doc []byte) ([]byte, error) {
	var d struct {
		Tables []struct {
			Key, Resource, Hit string
			Inputs, Rows       []json.RawMessage
			Outputs, Default   json.RawMessage
		}
	}
	if err := json.Unmarshal(doc, &d); err != nil {
		return nil, err
	}
	type table struct {
		Hit     string            `json:"hit"`
		Inputs  []json.RawMessage `json:"inputs,omitempty"`
		Outputs json.RawMessage   `json:"outputs"`
		Default json.RawMessage   `json:"default"`
		Rows    []json.RawMessage `json:"rows"`
	}
	type entry struct {
		Name     string `json:"name"`
		Resource string `json:"resource"`
		Table    *table `json:"table"`
	}
	var out []entry
	for _, t := range d.Tables {
		i := slices.IndexFunc(out, func(e entry) bool { return e.Resource == t.Resource })
		if i < 0 {
			out = append(out, entry{t.Key, t.Resource, &table{Hit: t.Hit, Inputs: t.Inputs, Outputs: t.Outputs, Default: t.Default, Rows: t.Rows}})
			continue
		}
		into := out[i].Table
		// two tables of one resource are judged as one when their form is the same: every deny of either wins, any allow of either allows
		for _, pair := range [][2]json.RawMessage{{into.Outputs, t.Outputs}, {into.Default, t.Default}} {
			var a, b bytes.Buffer
			if err := json.Compact(&a, pair[0]); err != nil {
				return nil, err
			}
			if err := json.Compact(&b, pair[1]); err != nil {
				return nil, err
			}
			if a.String() != b.String() || into.Hit != t.Hit {
				return nil, fmt.Errorf("the tables of %s differ in form", t.Resource)
			}
		}
		into.Inputs = append(into.Inputs, t.Inputs...) // a name used twice is a fault of the save check
		into.Rows = append(into.Rows, t.Rows...)       // and so is a row key used twice
	}
	return json.MarshalIndent(out, "", "  ")
}

// Z0_CONVERT=a.json,b.json rewrites those documents as seed files.
func TestConvertDocument(t *testing.T) {
	got, err := convertDocument([]byte(`{"schema":1,"meta":{},"tables":[
		{"key":"a","resource":"task","hit":"PRIORITY","outputs":[1],"default":{"effect":"deny"},"rows":[{"key":"own"}]},
		{"key":"b","resource":"task","hit":"PRIORITY","outputs":[1],"default":{"effect":"deny"},"rows":[{"key":"bot"}]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	if err := json.Compact(&b, got); err != nil {
		t.Fatal(err)
	}
	want := `[{"name":"a","resource":"task","table":{"hit":"PRIORITY","outputs":[1],"default":{"effect":"deny"},"rows":[{"key":"own"},{"key":"bot"}]}}]`
	if b.String() != want {
		t.Errorf("got %s", b.String())
	}
	for _, path := range strings.Split(os.Getenv("Z0_CONVERT"), ",") {
		if path == "" {
			continue
		}
		doc, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		out, err := convertDocument(doc)
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		if err := os.WriteFile(path, append(out, '\n'), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}
