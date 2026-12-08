// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// ptNumber is a text field of a hand-made resource.
func ptNumber(name string, unique bool) model.Field {
	return model.Field{Name: name, Type: model.String, Unique: unique}
}

// TestAGlobalUniqueOnAPartitionedResourceIsRefused: a unique constraint of a partitioned resource must hold the first edge of its path
// (two companies may each have an invoice number 1), or be a one-to-one edge to a partitioned resource; any other would make a company
// see, as a 409, that another company holds a value. The start names the field and the Unique to write.
func TestAGlobalUniqueOnAPartitionedResourceIsRefused(t *testing.T) {
	bill := func(f model.Field, us ...model.Unique) model.Resource {
		r := ptRes("bill", byPath("firm"), ptEdge("firm", "firm"), ptNumber("number", false), f)
		r.Uniques = us
		return r
	}
	// refused: a field Unique(), a tuple with no edge to the firm, a tuple of an edge to a Global resource, a limited tuple with no firm
	wantFault(t, ptCheck(bill(ptNumber("code", true))), `"bill"`, `"code"`, `z0.Unique("firm", "code")`)
	wantFault(t, ptCheck(bill(ptNumber("code", false), model.Unique{Names: []string{"number"}})), `"bill"`, `"number"`, `z0.Unique("firm", "number")`)
	wantFault(t, ptCheck(bill(ptNumber("code", false), model.Unique{Names: []string{"number", "code"}})), `"bill"`, `"number, code"`, `z0.Unique("firm", "number", "code")`)
	wantFault(t, ptCheck(bill(ptNumber("code", false), model.Unique{Names: []string{"number"}, Field: "gone"})), `"bill"`, `"number"`)
	wantFault(t, ptCheck(bill(ptEdge("person", "person"), model.Unique{Names: []string{"person"}})), `"bill"`, `"person"`)
	// allowed: the first edge in the tuple (in either place, with a limit), no unique at all, a one-to-one edge to a partitioned resource
	if err := ptCheck(bill(ptNumber("code", false), model.Unique{Names: []string{"firm", "number"}}, model.Unique{Names: []string{"code", "firm"}, Field: "gone"})); err != nil {
		t.Errorf("a unique that holds the firm: %v", err)
	}
	if err := ptCheck(bill(ptNumber("code", false))); err != nil {
		t.Errorf("no unique: %v", err)
	}
	other := ptRes("other", byPath("firm"), ptEdge("firm", "firm"))
	one := ptRes("detail", byPath("bill.firm"), ptEdge("bill", "bill"))
	one.Uniques = []model.Unique{{Names: []string{"bill"}}}
	if err := ptCheck(bill(ptNumber("code", false)), other, one); err != nil {
		t.Errorf("a one-to-one edge to a partitioned resource: %v", err)
	}
	// the root and a Global resource keep any unique: their records are no company's rows
	root := ptBase()[0]
	root.Fields = []model.Field{ptNumber("tax_id", true)}
	if err := ptMut(func(firm, _, _ *model.Resource) { *firm = root }, ptRes("memo", ptGlobal, ptNumber("code", true))); err != nil {
		t.Errorf("the root and a Global resource: %v", err)
	}
}
