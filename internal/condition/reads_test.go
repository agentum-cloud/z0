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
	want := []ReadSite{{p + "0/field", "$input.a", true}, {p + "0/in/1/ref", "$input.b", false}, {p + "1/field", "title", true}, {p + "1/in/ref", "$input.list", false}}
	if !slices.Equal(got, want) {
		t.Fatalf("reads: %+v", got)
	}
}
