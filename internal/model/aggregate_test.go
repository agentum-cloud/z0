// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import "testing"

// The cases of Cond3.empty_sum_zero and its neighbours (count_empty, agg_meets_null) in the Go oracle of an aggregate: a count and a sum of
// none are 0, any other aggregate over none, and any over a NULL member, cannot be computed; over numbers each is its value.
func TestAggregateOverNoRowsANullAndNumbers(t *testing.T) {
	t.Parallel()
	nums := []any{"3", "1", "2", "10"}
	for _, c := range []struct {
		name string
		g    Agg
		rows int
		vals []any
		want string // "" cannot be computed
	}{
		{"count of none", AggCount, 0, nil, "0"},
		{"count of three, a NULL among them", AggCount, 3, []any{"1", "2"}, "3"},
		{"sum of none", AggSum, 0, nil, "0"},
		{"min of none", AggMin, 0, nil, ""},
		{"max of none", AggMax, 0, nil, ""},
		{"mean of none", AggMean, 0, nil, ""},
		{"median of none", AggMedian, 0, nil, ""},
		{"sum with a NULL", AggSum, 3, []any{"1", "2"}, ""},
		{"min with a NULL", AggMin, 3, []any{"1", "2"}, ""},
		{"max with a NULL", AggMax, 3, []any{"1", "2"}, ""},
		{"mean with a NULL", AggMean, 3, []any{"1", "2"}, ""},
		{"median with a NULL", AggMedian, 3, []any{"1", "2"}, ""},
		{"sum of numbers", AggSum, 4, nums, "16"},
		{"min of numbers", AggMin, 4, nums, "1"},
		{"max of numbers", AggMax, 4, nums, "10"},
		{"mean of numbers", AggMean, 4, nums, "4"},
		{"median of numbers", AggMedian, 4, nums, "2.5"},
		{"sum of decimals", AggSum, 2, []any{"1.25", "2.5"}, "3.75"},
		{"a value that is no number", AggSum, 1, []any{"x"}, ""},
	} {
		got, ok := Aggregate(c.g, c.rows, c.vals)
		if ok != (c.want != "") || got != c.want {
			t.Errorf("%s: %q, %v; want %q, %v", c.name, got, ok, c.want, c.want != "")
		}
	}
}
