// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"reflect"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// TestEveryUniqueOfAPartitionedResourceHoldsThePartition: a Unique field and a Unique tuple of a partitioned resource start with the
// partition column (two companies may each have an invoice number 1, and none learns that another holds a value), whatever the tuple
// holds, a limit and a deferral included; one that holds the column already is not given it twice; the root and a Global resource keep
// theirs as they are.
func TestEveryUniqueOfAPartitionedResourceHoldsThePartition(t *testing.T) {
	none := model.Partition{}
	text := func(name string, unique bool) model.Field {
		return model.Field{Name: name, Type: model.String, Unique: unique}
	}
	bill := ptRes("bill", none, ptEdge("firm", "firm"), text("number", true), text("code", false), text("state", false))
	bill.Fields[3].Optional = true
	bill.Uniques = []model.Unique{
		{Names: []string{"code"}},
		{Names: []string{"number", "code"}, Field: "state"},
		{Names: []string{"code", "firm"}, Deferred: true},
	}
	root := ptBase()[0]
	root.Fields = []model.Field{text("tax_id", true)}
	rate := ptRes("rate", ptGlobal, text("code", true))
	rs := model.AddPartitionEdges(append([]model.Resource{root}, append(ptBase()[1:], bill, rate)...), ptEnt)
	cols := func(name string) (out [][]string) {
		for _, r := range rs {
			if r.Name == name {
				for _, u := range r.UniqueIndexes() {
					out = append(out, u.Columns)
				}
			}
		}
		return out
	}
	if got, want := cols("bill"), [][]string{{"firm_id", "number"}, {"firm_id", "code"}, {"firm_id", "number", "code"}, {"code", "firm_id"}}; !reflect.DeepEqual(got, want) {
		t.Errorf("the uniques of bill: %v, want %v", got, want)
	}
	if got, want := cols("firm"), [][]string{{"tax_id"}}; !reflect.DeepEqual(got, want) {
		t.Errorf("the root keeps its unique: %v", got)
	}
	if got, want := cols("rate"), [][]string{{"code"}}; !reflect.DeepEqual(got, want) {
		t.Errorf("a Global keeps its unique: %v", got)
	}
}
