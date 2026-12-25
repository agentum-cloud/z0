// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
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
	t.Parallel()
	rs := edgeFixture()
	got := Link(rs)
	if want := (Inbound{Name: "orders", From: "order", Plural: "orders", Field: "customer_id"}); len(got[0].Inbound) != 1 || got[0].Inbound[0] != want {
		t.Errorf("the inbound edges of customer: %v", got[0].Inbound)
	}
	if rs[0].Inbound != nil || len(Link(got)[0].Inbound) != 1 {
		t.Error("Link changed its input, or is not the same when run again")
	}
	if tabs := Tables(rs); len(tabs[1].ForeignKeys) != 1 || tabs[1].ForeignKeys[0] != (ForeignKey{Name: "orders_customer_id_fkey", Column: "customer_id", RefTable: "customers"}) {
		t.Errorf("the foreign keys of orders: %v", tabs[1].ForeignKeys)
	}
}

// A peer is the finished resource: its own Peers and Inbound are filled, so no reader copies Peers back before a nested walk.
func TestAPeerCarriesItsPeersAndInbound(t *testing.T) {
	t.Parallel()
	b := Link(edgeFixture())[1].Peers["customer"]
	if len(b.Peers) != 2 || b.Peers["order"].Peers == nil || len(b.Inbound) != 1 {
		t.Errorf("the peer customer: %d peers, %d inbound", len(b.Peers), len(b.Inbound))
	}
}

func TestEdgeDeclarationsAreChecked(t *testing.T) {
	t.Parallel()
	two := edgeFixture()
	two[1].Fields = append(two[1].Fields, Field{Name: "payer_id", Type: Ref, Target: "customer", Filter: true})
	renamed := edgeFixture()
	renamed[1].Fields = append(renamed[1].Fields, Field{Name: "payer_id", Type: Ref, Target: "customer", Filter: true, Inverse: "paid_orders"})
	clash := edgeFixture()
	clash[0].Fields = append(clash[0].Fields, Field{Name: "orders_id", Type: Ref, Target: "customer"}) // an edge of customer named orders
	self := []Resource{{Name: "employee", Plural: "employees", Fields: []Field{{Name: "manager_id", Type: Ref, Target: "employee", Optional: true, Filter: true}}}}
	part := edgeFixture()
	part[1].Fields[0].Part = true
	partOfFrozen := edgeFixture()
	partOfFrozen[0].Immutable = true
	partOfFrozen[1].Fields[0].Part = true
	frozenEdge := edgeFixture()
	frozenEdge[0].Immutable = true
	for _, c := range []struct {
		what string
		rs   []Resource
		want string // "" is valid
	}{
		{"an edge", edgeFixture(), ""},
		{"a part", part, ""},
		{"an edge to an Immutable resource", frozenEdge, ""},
		{"a part of an Immutable resource", partOfFrozen, `is a Part of "customer", which is Immutable`},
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
	t.Parallel()
	r := Types[Ref]
	if !r.Check("3F2B8C1E-5D4A-4E9B-8A7C-1D2E3F4A5B6C") || r.Check("customer") || r.Check("") {
		t.Error("a Ref is the text of a UUID, in either case")
	}
	if got := r.Normalize("3F2B8C1E-5D4A-4E9B-8A7C-1D2E3F4A5B6C"); got != "3f2b8c1e-5d4a-4e9b-8a7c-1d2e3f4a5b6c" {
		t.Errorf("normalized to %q", got)
	}
}

// C4 of Reference.cascade_is_chain: a Cascade() edge is the engine's delete chain, never the database's: its foreign key is NO ACTION as
// any edge's, so no delete reaches a child without its own rule and audit row.
func TestACascadeEdgeHasNoCascadingForeignKey(t *testing.T) {
	t.Parallel()
	rs := edgeFixture()
	rs[1].Fields[0].Cascade = true
	linked := Link(rs)
	if !linked[0].Inbound[0].Cascade {
		t.Error("the Inbound of a Cascade edge does not say so")
	}
	if fk := Tables(rs)[1].ForeignKeys; len(fk) != 1 || fk[0].Cascade {
		t.Errorf("the foreign keys of orders with a Cascade edge: %+v", fk)
	}
}
