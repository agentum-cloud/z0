// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"reflect"
	"strings"
	"testing"
)

func edgeFixture() []Resource {
	return []Resource{
		{Name: "customer", Plural: "customers", Fields: []Field{{Name: "name", Type: String}}},
		{Name: "order", Plural: "orders", Fields: []Field{{Name: "customer_id", Type: Ref, Target: "customer", Filter: true}}},
	}
}

func TestLinkFillsTheOtherEnd(t *testing.T) {
	rs := edgeFixture()
	got := Link(rs)
	if want := (Inbound{"orders", "order", "orders", "customer_id", false}); len(got[0].Inbound) != 1 || got[0].Inbound[0] != want {
		t.Errorf("the inbound edges of customer: %v", got[0].Inbound)
	}
	if rs[0].Inbound != nil || len(Link(got)[0].Inbound) != 1 {
		t.Error("Link changed its input, or is not the same when run again")
	}
	if tabs := Tables(rs); len(tabs[1].ForeignKeys) != 1 || !reflect.DeepEqual(tabs[1].ForeignKeys[0], ForeignKey{Name: "orders_customer_id_fkey", Columns: []string{"customer_id"}, RefTable: "customers", RefColumns: []string{"id"}}) {
		t.Errorf("the foreign keys of orders: %v", tabs[1].ForeignKeys)
	}
}

func TestEdgeDeclarationsAreChecked(t *testing.T) {
	two := edgeFixture()
	two[1].Fields = append(two[1].Fields, Field{Name: "payer_id", Type: Ref, Target: "customer", Filter: true})
	renamed := edgeFixture()
	renamed[1].Fields = append(renamed[1].Fields, Field{Name: "payer_id", Type: Ref, Target: "customer", Filter: true, Inverse: "paid_orders"})
	clash := edgeFixture()
	clash[0].Fields = append(clash[0].Fields, Field{Name: "orders_id", Type: Ref, Target: "customer"}) // an edge of customer named orders
	self := []Resource{{Name: "employee", Plural: "employees", Fields: []Field{{Name: "manager_id", Type: Ref, Target: "employee", Optional: true, Filter: true}}}}
	for _, c := range []struct {
		what string
		rs   []Resource
		want string // "" is valid
	}{
		{"an edge", edgeFixture(), ""},
		{"an edge to its own resource", self, ""},
		{"two edges to one target", two, `the link "orders" on "customer" is already taken`},
		{"two edges to one target, one renamed", renamed, ""},
		{"a link back that is an edge of the target", clash, `the link "orders" on "customer" is already taken`},
		{"a target that is no resource", edgeFixture()[1:], `the target "customer" is not a declared resource`},
		{"a Ref with no Target", []Resource{{Name: "a", Plural: "as", Fields: []Field{{Name: "b_id", Type: Ref}}}}, "a Target is for a Ref field"},
		{"a Target on a String", []Resource{{Name: "a", Plural: "as", Fields: []Field{{Name: "b", Type: String, Target: "a"}}}}, "a Target is for a Ref field"},
	} {
		err := ValidateAll(c.rs)
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s: %v", c.what, err)
		case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s: %v, want a fault with %q", c.what, err, c.want)
		}
	}
}

func TestARefIsAUUID(t *testing.T) {
	r := Types[Ref]
	if !r.Check("3F2B8C1E-5D4A-4E9B-8A7C-1D2E3F4A5B6C") || r.Check("customer") || r.Check("") {
		t.Error("a Ref is the text of a UUID, in either case")
	}
	if got := r.Normalize("3F2B8C1E-5D4A-4E9B-8A7C-1D2E3F4A5B6C"); got != "3f2b8c1e-5d4a-4e9b-8a7c-1d2e3f4a5b6c" {
		t.Errorf("normalized to %q", got)
	}
}
