// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"slices"
	"strings"
	"testing"
)

// docs/stability.md: the query names every list takes and the suffixes of the filters are closed sets, spelt here by hand. A filtered
// field that takes a reserved name or ends in a suffix z0 keeps is refused at declaration (a field that is not filtered is not).
func TestTheReservedQueryNamesAndSuffixesAreLiteral(t *testing.T) {
	t.Parallel()
	var names []string
	for _, p := range ListParams {
		names = append(names, p.Name)
	}
	if want := []string{"limit", "cursor", "sort", "include_deleted", "expand"}; !slices.Equal(names, want) {
		t.Errorf("the query names of a list: %v, want %v", names, want)
	}
	r := Resource{Name: "item", Plural: "items", Fields: []Field{{Name: "n", Type: Int, Filter: true}}}
	var params []string
	for _, p := range FilterParams(r) {
		params = append(params, p.Name)
	}
	const want = "id_in created_at_gt created_at_gte created_at_lt created_at_lte updated_at_gt updated_at_gte updated_at_lt updated_at_lte n n_ne n_gt n_gte n_lt n_lte"
	if got := strings.Join(params, " "); got != want {
		t.Errorf("the filter names of a resource with one filtered Int:\n%s\nwant\n%s", got, want)
	}
	if want := []string{"_in", "_ne", "_null", "_prefix", "_contains"}; !slices.Equal(opSuffixes, want) {
		t.Errorf("the suffixes z0 keeps: %v, want %v", opSuffixes, want)
	}
	if want := []string{"q", "fields"}; !slices.Equal(reservedQuery, want) {
		t.Errorf("the query names z0 keeps: %v, want %v", reservedQuery, want)
	}
	for _, name := range []string{"limit", "cursor", "sort", "include_deleted", "q", "fields", "id_in", "x_in", "x_ne", "x_null", "x_prefix", "x_contains"} {
		bad := Resource{Name: "item", Plural: "items", Fields: []Field{{Name: name, Type: Int, Filter: true}}}
		if bad.Validate() == nil {
			t.Errorf("a filtered field %q is accepted", name)
		}
	}
	if err := (Resource{Name: "item", Plural: "items", Fields: []Field{{Name: "q", Type: Int}, {Name: "fields", Type: Int}}}).Validate(); err != nil {
		t.Errorf("a field q and a field fields that are not filtered: %v", err)
	}
	// a range suffix clashes only with the filter it would make: the parameter n_gt is taken twice
	clash := Resource{Name: "item", Plural: "items", Fields: []Field{{Name: "n", Type: Int, Filter: true}, {Name: "n_gt", Type: Int, Filter: true}}}
	if clash.Validate() == nil {
		t.Error("the filter n_gt of n and the filter of a field n_gt are both accepted")
	}
}
