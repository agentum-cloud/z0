// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"strings"
	"testing"
)

// Every refusal of CheckSeeds. Each case trips exactly one branch, so a mutant that removes any refusal turns its case red (the
// error is nil, or another message). A flow and a table may share a name.
func TestCheckSeedsRefusals(t *testing.T) {
	t.Parallel()
	doc := func(s ...string) []SeedDoc {
		out := make([]SeedDoc, len(s))
		for i, d := range s {
			out[i].JSON = []byte(d)
		}
		return out
	}
	for _, c := range []struct {
		name string
		docs []SeedDoc
		want string // "" is accepted
	}{
		{"a document that does not parse", doc(`[]`, `{"name"`), "Rules 2: "},
		{"an unknown member", doc(`[{"name":"t","resource":"r","table":{},"x":1}]`), "Rules 1: "},
		{"rows twice", doc(`[{"name":"a","resource":"r","table":{"rows":[],"rows":[]}}]`), `duplicate object member name "rows"`},
		{"a key twice", doc(`[{"name":"a","resource":"r","table":{"rows":[{"key":"b","key":"a"}]}}]`), `duplicate object member name "key"`},
		{"an entry's Extend", doc(`[{"name":"a","resource":"r","Extend":true,"table":{}}]`), `unknown object member name "Extend"`},
		{"a flow with no name", doc(`[{"definition":{}}]`), "a flow has a name and a definition"},
		{"a flow with a resource", doc(`[{"name":"f","resource":"r","definition":{}}]`), "a flow has a name and a definition"},
		{"a flow with a table", doc(`[{"name":"f","table":{},"definition":{}}]`), "a flow has a name and a definition"},
		{"a title of a table", doc(`[{"name":"t","title":"T","resource":"r","table":{}}]`), "Rules 1, entry 1: only a flow has a title"},
		{"a title of a record", doc(`[{"name":"t","title":"T","resource":"r","record":{}}]`), "record"},
		{"a flow with a title", doc(`[{"name":"f","title":"F","definition":{}}]`), ""},
		{"a flow given twice", doc(`[{"name":"f","definition":{}}]`, `[{"name":"f","definition":{}}]`), `the flow "f" is given twice, by Rules 1, entry 1 and by Rules 2, entry 1`},
		{"a table with no name", doc(`[{"resource":"r","table":{}}]`), "each table has a name and a resource of its own"},
		{"a table with no resource", doc(`[{"name":"t","table":{}}]`), "each table has a name and a resource of its own"},
		{"a resource given twice", doc(`[{"name":"a","resource":"r","table":{}},{"name":"b","resource":"r","table":{}}]`), `the resource "r" is seeded twice`},
		{"a resource given twice by two documents", doc(`[{"name":"a","resource":"r","table":{}}]`, `[{"name":"b","resource":"r","table":{}}]`), `the resource "r" is seeded twice`},
		{"a name given twice", doc(`[{"name":"a","resource":"r","table":{}},{"name":"a","resource":"s","table":{}}]`), `the name "a" is given twice`},
		{"a flow and a table of one name", doc(`[{"name":"a","definition":{}},{"name":"a","resource":"r","table":{}}]`), ""},
		{"a table of a test fixture beside a module's", []SeedDoc{{Module: "m", JSON: []byte(`[{"name":"a","resource":"r","table":{}}]`)}, {JSON: []byte(`[{"name":"a","resource":"r","table":{}}]`)}}, ""},
		{"a table of two modules", []SeedDoc{{Module: "m", JSON: []byte(`[{"name":"a","resource":"r","table":{}}]`)}, {Module: "n", JSON: []byte(`[{"name":"b","resource":"r","table":{}}]`)}}, `the resource "r" is seeded twice`},
		{"a module's table that has no name, beside the fixture's", []SeedDoc{{Module: "m", JSON: []byte(`[{"resource":"r","table":{}}]`)}, {JSON: []byte(`[{"name":"a","resource":"r","table":{}}]`)}}, "each table has a name"},
	} {
		err := CheckSeeds(c.docs)
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s: refused: %v", c.name, err)
		case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s: err = %v, want one with %q", c.name, err, c.want)
		}
	}
}

func TestOnlyWholeTablesAndFlows(t *testing.T) {
	t.Parallel()
	for member, doc := range map[string]string{
		"record": `[{"name":"first","resource":"r","record":{}}]`,
		"extend": `[{"name":"first","resource":"r","table":{}},{"name":"more","resource":"r","extend":true,"table":{}}]`,
		"table":  `[{"name":"first","resource":"r"}]`,
	} {
		if err := CheckSeeds([]SeedDoc{{Module: "m", OfZ0: true, JSON: []byte(doc)}}); err == nil || !strings.Contains(err.Error(), member) {
			t.Errorf("invalid %s: %v", member, err)
		}
	}
}

func TestOnlyCoreSuppliesItsOwnFirstTables(t *testing.T) {
	t.Parallel()
	if err := CheckSeeds([]SeedDoc{{Module: "m", OfZ0: true, JSON: seedTables}}); err == nil || !strings.Contains(err.Error(), "core") {
		t.Errorf("a module trying to replace core's tables: %v", err)
	}
}
