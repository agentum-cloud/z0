// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"slices"
	"strings"
	"testing"
)

// expand is a name of the list grammar: a field named so cannot be a filter (the parameter would be two things), and a
// field that is no filter makes no parameter, so it may have the name.
func TestExpandIsReservedInTheQueryGrammar(t *testing.T) {
	t.Parallel()
	r := func(filter bool) Resource {
		return Resource{Name: "doc", Plural: "docs", Fields: []Field{{Name: "expand", Type: String, MaxLength: 20, Filter: filter}}}
	}
	if err := ValidateAll([]Resource{r(true)}); err == nil || !strings.Contains(err.Error(), `"expand"`) || !strings.Contains(err.Error(), "reserved") {
		t.Errorf("a filter named expand: %v", err)
	}
	if err := ValidateAll([]Resource{r(false)}); err != nil {
		t.Errorf("a field named expand that is no filter: %v", err)
	}
}

func TestExpandNamesAreTheRefFields(t *testing.T) {
	t.Parallel()
	r := Resource{Fields: []Field{{Name: "total", Type: Int}, {Name: "customer_id", Type: Ref, Target: "customer"}, {Name: "payer_id", Type: Ref, Target: "customer"}}}
	if got := ExpandNames(r); !slices.Equal(got, []string{"customer", "payer"}) {
		t.Errorf("ExpandNames = %v", got)
	}
}

// A page weighs its records and what is embedded in them: the cut is the first record over the bound, and a page has one record at least.
func TestPageLenOfCountsWhatItIsGiven(t *testing.T) {
	t.Parallel()
	size := func(i int) int { return []int{PageBytes / 3, PageBytes / 3, PageBytes / 3, PageBytes / 3, 1}[i] }
	if n := PageLenOf(5, size); n != 3 {
		t.Errorf("PageLenOf = %d, want 3", n)
	}
	if n := PageLenOf(2, func(int) int { return 2 * PageBytes }); n != 1 {
		t.Errorf("a first record over the bound: %d, want 1", n)
	}
	if n := PageLenOf(0, size); n != 0 {
		t.Errorf("no record: %d", n)
	}
}
