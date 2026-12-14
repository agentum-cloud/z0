// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"strings"
	"testing"
)

type Customer struct{ Schema }

func (Customer) Fields() []Field { return []Field{String("name").MaxLen(100)} }

type Invoice struct{ Schema }

func (Invoice) Fields() []Field { return []Field{Int("total")} }
func (Invoice) Edges() []Edge {
	return []Edge{To("customer", Customer{}), To("payer", Customer{}).Ref("paid_invoices").Optional().Unique()}
}

func TestEdgesBecomeRefFieldsAndLinks(t *testing.T) {
	t.Parallel()
	rs, err := resources([]Interface{Customer{}, Invoice{}})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, f := range rs[1].Fields {
		got = append(got, f.Name+":"+f.Type.String()+">"+f.Target)
	}
	if want := "total:int> customer_id:ref>customer payer_id:ref>customer"; strings.Join(got, " ") != want {
		t.Errorf("the fields of an invoice: %v, want %s", got, want)
	}
	if in := rs[0].Inbound; len(in) != 2 || in[0].Name != "invoices" || in[1].Name != "paid_invoices" || in[1].Field != "payer_id" {
		t.Errorf("the links back of a customer: %v", in)
	}
	if f := rs[1].Fields[2]; !f.Optional || !f.Unique {
		t.Errorf("Optional and Unique of an edge were lost: %+v", f)
	}
}

type Clash struct{ Schema }

func (Clash) Fields() []Field { return []Field{String("customer_id")} }
func (Clash) Edges() []Edge   { return []Edge{To("customer", Customer{}), To("", Customer{}), nil} }

type Lonely struct{ Schema }

func (Lonely) Fields() []Field { return []Field{String("a")} }
func (Lonely) Edges() []Edge   { return []Edge{To("customer", Customer{})} }

func TestEdgeErrorsNameTheEdge(t *testing.T) {
	t.Parallel()
	_, err := resources([]Interface{Customer{}, Clash{}})
	for _, want := range []string{"customer_id", "an edge needs a name", "edge 2 is nil", "edge_test.go"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("want %q in %v", want, err)
		}
	}
	if _, err := resources([]Interface{Lonely{}}); err == nil || !strings.Contains(err.Error(), `target "customer" is not a declared resource`) {
		t.Errorf("an edge to a resource that is not listed: %v", err)
	}
}

type CascadeParent struct{ Schema }

func (CascadeParent) Fields() []Field { return []Field{String("name").MaxLen(50)} }

type CascadeChild struct{ Schema }

func (CascadeChild) Fields() []Field { return []Field{String("name").MaxLen(50)} }
func (CascadeChild) Edges() []Edge   { return []Edge{To("parent", CascadeParent{}).Cascade()} }

type RestrictChild struct{ Schema }

func (RestrictChild) Fields() []Field { return []Field{Int("n")} }
func (RestrictChild) Edges() []Edge   { return []Edge{To("parent", CascadeParent{})} }

type Tagged struct{ Schema }

func (Tagged) Fields() []Field {
	return []Field{String("billing_id").MaxLen(20).NotEdge().Comment("The id of the invoice at the accountant's: not an edge, a system of theirs.")}
}

type Unexplained struct{ Schema }

func (Unexplained) Fields() []Field { return []Field{String("billing_id").MaxLen(20).NotEdge()} }

// Cascade() is the declaration of the edge that reaches the resource that holds the key; restrict (no Cascade) is the default.
func TestCascadeIsDeclaredOnTheEdgeAndRestrictIsTheDefault(t *testing.T) {
	t.Parallel()
	rs, err := resources([]Interface{CascadeParent{}, CascadeChild{}, RestrictChild{}})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, in := range rs[0].Inbound {
		got[in.From] = in.Cascade
	}
	if len(got) != 2 || !got["cascade_child"] || got["restrict_child"] {
		t.Errorf("Cascade of the edges that name the parent: %v, want cascade_child true and restrict_child false", got)
	}
}

// NotEdge needs its Comment: a name that ends like an edge's and says nothing is the case the gate of the repository exists to refuse.
func TestNotEdgeNeedsAComment(t *testing.T) {
	t.Parallel()
	rs, err := resources([]Interface{Tagged{}})
	if err != nil || !rs[0].Fields[0].NotEdge {
		t.Fatalf("a NotEdge field with a Comment: %v", err)
	}
	if _, err := resources([]Interface{Unexplained{}}); err == nil || !strings.Contains(err.Error(), "NotEdge needs a Comment") {
		t.Errorf("a NotEdge field with no Comment: %v", err)
	}
}
