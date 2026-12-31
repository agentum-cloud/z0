// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package condition

import (
	"slices"
	"testing"
)

func TestReadsOfParsedTerms(t *testing.T) {
	t.Parallel()
	inputs, err := ParseInputs([]byte(`[{"name":"x","value":{"count":{"resource":"note","where":{"not":{"all":[{"field":"$input.a","in":["$input.skip",{"ref":"$input.b"}]},{"field":"title","in":{"ref":"$input.list"}}]}}}}}]`))
	if err != nil {
		t.Fatal(err)
	}
	var got []ReadSite
	inputs[0].Value.Reads("", func(site ReadSite) { got = append(got, site) })
	const p = "/count/where/not/all/"
	want := []ReadSite{{p + "0/field", "$input.a", true, false}, {p + "0/in/1/ref", "$input.b", false, false}, {p + "1/field", "title", true, false}, {p + "1/in/ref", "$input.list", false, false}}
	if !slices.Equal(got, want) {
		t.Fatalf("reads: %+v", got)
	}
	// the arguments of an operation, of a function and of a path, one in another
	inputs, err = ParseInputs([]byte(`[{"name":"x","value":{"-":[{"ref":"$record.limit"},{"round":[{"ref":"$input.spent"},2]}]}},{"name":"y","value":{"path":{"resource":"unit","edge":"parent_id","from":{"ref":"$actor.id"}}}}]`))
	if err != nil {
		t.Fatal(err)
	}
	got = nil
	for _, in := range inputs {
		in.Value.Reads("", func(site ReadSite) { got = append(got, site) })
	}
	want = []ReadSite{{Pointer: "/-/0/ref", Name: "$record.limit"}, {Pointer: "/-/1/round/0/ref", Name: "$input.spent"}, {Pointer: "/path/from/ref", Name: "$actor.id"}}
	if !slices.Equal(got, want) {
		t.Fatalf("arguments: %+v", got)
	}
}

func TestScalarReadHasNoListIndex(t *testing.T) {
	t.Parallel()
	n, err := ParseNode([]byte(`{"not":{"field":"title","eq":{"ref":"$input.title"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	var got []ReadSite
	n.Reads("", func(s ReadSite) { got = append(got, s) })
	want := []ReadSite{{Pointer: "/not/field", Name: "title", Tested: true, Top: true}, {Pointer: "/not/eq/ref", Name: "$input.title"}}
	if !slices.Equal(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}
