// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"strings"
	"testing"
)

// Every refusal of CheckSeeds. Each case trips exactly one branch, so a mutant that removes any refusal turns its case red (the
// error is nil, or another message); the last case is the accepted shape, with a flow and a table of one name.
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
		{"a document that does not parse", doc(`[]`, `{"name"`), "WithSeed 2: "},
		{"an unknown member", doc(`[{"name":"t","resource":"r","table":{},"x":1}]`), "WithSeed 1: "},
		{"a flow with no name", doc(`[{"definition":{}}]`), "a flow has a name and a definition"},
		{"a flow with a resource", doc(`[{"name":"f","resource":"r","definition":{}}]`), "a flow has a name and a definition"},
		{"a flow with a table", doc(`[{"name":"f","table":{},"definition":{}}]`), "a flow has a name and a definition"},
		{"a title of a table", doc(`[{"name":"t","title":"T","resource":"r","table":{}}]`), "WithSeed 1, entry 1: only a flow has a title"},
		{"a title of a record", doc(`[{"name":"t","title":"T","resource":"r","record":{}}]`), "only a flow has a title"},
		{"a flow with a title", doc(`[{"name":"f","title":"F","definition":{}}]`), ""},
		{"a flow given twice", doc(`[{"name":"f","definition":{}}]`, `[{"name":"f","definition":{}}]`), `the flow "f" is given twice, by WithSeed 1, entry 1 and by WithSeed 2, entry 1`},
		{"a table with no name", doc(`[{"resource":"r","table":{}}]`), "each table has a name and a resource of its own"},
		{"a table with no resource", doc(`[{"name":"t","table":{}}]`), "each table has a name and a resource of its own"},
		{"a resource given twice", doc(`[{"name":"a","resource":"r","table":{}},{"name":"b","resource":"r","table":{}}]`), `the resource "r" is seeded twice`},
		{"a resource given twice by two documents", doc(`[{"name":"a","resource":"r","table":{}}]`, `[{"name":"b","resource":"r","table":{}}]`), `the resource "r" is seeded twice`},
		{"a name given twice", doc(`[{"name":"a","resource":"r","table":{}},{"name":"a","resource":"s","table":{}}]`), `the name "a" is given twice`},
		{"a flow and a table of one name", doc(`[{"name":"a","definition":{}},{"name":"a","resource":"r","table":{}}]`), ""},
		{"a table of the application beside a module's", []SeedDoc{{Module: "m", JSON: []byte(`[{"name":"a","resource":"r","table":{}}]`)}, {JSON: []byte(`[{"name":"a","resource":"r","table":{}}]`)}}, ""},
		{"a table of two modules", []SeedDoc{{Module: "m", JSON: []byte(`[{"name":"a","resource":"r","table":{}}]`)}, {Module: "n", JSON: []byte(`[{"name":"b","resource":"r","table":{}}]`)}}, `the resource "r" is seeded twice`},
		{"a module's table that has no name, beside the application's", []SeedDoc{{Module: "m", JSON: []byte(`[{"resource":"r","table":{}}]`)}, {JSON: []byte(`[{"name":"a","resource":"r","table":{}}]`)}}, "each table has a name"},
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
