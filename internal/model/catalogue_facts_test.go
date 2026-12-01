// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"slices"
	"testing"
)

func catalogueResource() Resource {
	return Resource{Name: "order", Plural: "orders", Moves: []Move{
		{Name: "pay", Field: "status", To: "paid", From: []string{"new"}},
		{Name: "cancel", Field: "status", To: "cancelled", From: []string{"new", "paid"}, Input: []string{"why"}, HighImpact: true},
		{Name: "reopen", Field: "status", Any: true},
	}}
}

// TestTheScopeOfARowIsWhatTheCheckAsksFor: the scope of every row is the one CheckScopes lacks for the request the row makes.
func TestTheScopeOfARowIsWhatTheCheckAsksFor(t *testing.T) {
	r := catalogueResource()
	for _, o := range Catalogue(r) {
		req := Request{Op: Op(o.Name)}
		if o.Move != nil {
			req = Request{Op: OpPatch, Move: o.Move.Name}
		}
		need, _ := r.CheckScopes(nil, req)
		if len(need) != 1 || need[0] != o.Scope {
			t.Errorf("%s: row says %q, the check asks %v", o.Name, o.Scope, need)
		}
		if !slices.Contains(r.ScopeNames(), o.Scope) {
			t.Errorf("%s: scope %q is not a name of the resource", o.Name, o.Scope)
		}
	}
	if BatchOperation().Scope != "" {
		t.Errorf("batch needs the scopes of its operations, not one of its own")
	}
}

// TestTheEffectAndTheMoveFactsOfARow: read for a get and a list, write for the rest, high_impact for a HighImpact move; a move's From
// and To are the declaration's.
func TestTheEffectAndTheMoveFactsOfARow(t *testing.T) {
	r := catalogueResource()
	want := map[string]Effect{"list": EffectRead, "get": EffectRead, "create": EffectWrite, "update": EffectWrite, "patch": EffectWrite,
		"delete": EffectWrite, "restore": EffectWrite, "pay": EffectWrite, "cancel": EffectHighImpact, "reopen": EffectWrite}
	rows := Catalogue(r)
	if len(rows) != len(want) {
		t.Fatalf("%d rows, want %d", len(rows), len(want))
	}
	for _, o := range rows {
		if o.Effect != want[o.Name] {
			t.Errorf("%s: effect %q, want %q", o.Name, o.Effect, want[o.Name])
		}
		if o.Move == nil {
			if o.From != nil || o.To != "" {
				t.Errorf("%s: a row that is no move has From/To", o.Name)
			}
			continue
		}
		if !slices.Equal(o.From, o.Move.From) || o.To != o.Move.To {
			t.Errorf("%s: From %v To %q, the declaration says %v %q", o.Name, o.From, o.To, o.Move.From, o.Move.To)
		}
	}
	if BatchOperation().Effect != EffectWrite {
		t.Errorf("batch writes")
	}
	for _, o := range append(rows, BatchOperation()) { // external and pure are reserved: no declared resource's operation has them
		if !slices.Contains([]Effect{EffectRead, EffectWrite, EffectHighImpact}, o.Effect) {
			t.Errorf("%s: effect %q is reserved", o.Name, o.Effect)
		}
	}
}

// TestTheErrorsOfARowAreTheCodesOfItsOutcomes: every outcome's code is in Errors, once, and what the row implies is too.
func TestTheErrorsOfARowAreTheCodesOfItsOutcomes(t *testing.T) {
	r := catalogueResource()
	rows := append(Catalogue(r), BatchOperation())
	for _, o := range rows {
		for _, oc := range o.Outcomes {
			if oc.Code == "" || (oc.When.Holds(r) || oc.Code == "invalid_query") != slices.Contains(o.Errors, oc.Code) { // an outcome that does not hold for the resource is not an error of it (a get names invalid_query always)
				t.Errorf("%s: outcome %d %q has code %q, Holds %v, Errors %v", o.Name, oc.Status, oc.Text, oc.Code, oc.When.Holds(r), o.Errors)
			}
		}
		if !slices.IsSorted(o.Errors) || len(slices.Compact(slices.Clone(o.Errors))) != len(o.Errors) {
			t.Errorf("%s: Errors %v are not sorted and distinct", o.Name, o.Errors)
		}
		if (o.Hooked || o.Body == BodyBatch) != slices.Contains(o.Errors, "hook_refused") || slices.Contains(o.Errors, CodeMoveRefused) || (o.Version || o.Idempotent) != slices.Contains(o.Errors, "invalid_header") ||
			(o.Version || o.Body == BodyBatch) != slices.Contains(o.Errors, "precondition_required") || o.Idempotent != slices.Contains(o.Errors, "key_reused") {
			t.Errorf("%s: Errors %v do not follow Hooked, Move, Version and Idempotent", o.Name, o.Errors)
		}
	}
}
