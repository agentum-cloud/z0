// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package flow_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/flow"
)

// FuzzValidate: the validator answers the same twice; a definition it accepts is one JSON value; one it refuses gives errors that are each
// a z0.FieldError at a pointer under /definition with a code and a detail (never a bare error, never an empty list).
func FuzzValidate(f *testing.F) {
	if _, err := flow.Schemas(app); err != nil {
		f.Fatal(err)
	}
	f.Fuzz(func(t *testing.T, def []byte) {
		err := flow.Validate(def)
		if again := flow.Validate(def); (err == nil) != (again == nil) || (err != nil && err.Error() != again.Error()) {
			t.Fatalf("%q: not deterministic", def)
		}
		if json.Valid(def) { // the verdict does not depend on the whitespace of the document
			var c, ind bytes.Buffer
			if json.Compact(&c, def) == nil && json.Indent(&ind, def, "", "  ") == nil {
				for _, v := range [][]byte{c.Bytes(), ind.Bytes()} {
					if o := flow.Validate(v); fmt.Sprint(o) != fmt.Sprint(err) && len(def) <= 1<<17 {
						t.Fatalf("%q: %v, but with other whitespace %q: %v", def, err, v, o)
					}
				}
			}
		}
		if err == nil {
			acceptedIsAFlow(t, def)
			return
		}
		list, ok := err.(interface{ Unwrap() []error })
		if !ok || len(list.Unwrap()) == 0 {
			t.Fatalf("%q: error %#v is not a list of faults", def, err)
		}
		for _, e := range list.Unwrap() {
			fe, ok := e.(z0.FieldError)
			if !ok || fe.Code == "" || fe.Detail == "" || !strings.HasPrefix(fe.Field, "/definition") {
				t.Fatalf("%q: fault %#v", def, e)
			}
		}
	})
}

// acceptedIsAFlow: what the validator accepts has the shape the grammar promises, read here again from the JSON alone: schema 1, one to 100
// nodes, each an object with a name that no earlier node has, a kind of the grammar, and an "after" that names only earlier nodes.
func acceptedIsAFlow(t *testing.T, def []byte) {
	t.Helper()
	var d struct {
		Schema json.Number `json:"schema"`
		Nodes  []struct {
			Name  string   `json:"name"`
			Kind  string   `json:"kind"`
			After []string `json:"after"`
		} `json:"nodes"`
	}
	if err := json.Unmarshal(def, &d); err != nil || d.Schema != "1" || len(d.Nodes) == 0 || len(d.Nodes) > 100 {
		t.Fatalf("%q accepted, but it is not a flow of schema 1 with one to 100 nodes: %v", def, err)
	}
	seen := map[string]bool{}
	for i, n := range d.Nodes {
		if n.Name == "" || seen[n.Name] || !slices.Contains([]string{"call", "wait", "switch", "fn"}, n.Kind) {
			t.Fatalf("%q accepted, but node %d has the name %q and the kind %q", def, i, n.Name, n.Kind)
		}
		for _, a := range n.After {
			if !seen[a] {
				t.Fatalf("%q accepted, but node %d waits for %q, which is not an earlier node", def, i, a)
			}
		}
		seen[n.Name] = true
	}
}
