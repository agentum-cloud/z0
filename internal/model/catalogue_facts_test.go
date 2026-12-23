// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"slices"
	"testing"
)

func catalogueResource() Resource {
	return Resource{Name: "order", Plural: "orders", Actions: []Action{
		{Name: "pay", Field: "status", To: "paid", From: []string{"new"}},
		{Name: "cancel", Field: "status", To: "cancelled", From: []string{"new", "paid"}, Input: []string{"why"}, HighImpact: true},
		{Name: "reopen", Field: "status", Any: true},
	}}
}

// TestTheScopeOfARowIsWhatTheCheckAsksFor: the scope of every row is the one CheckScopes lacks for the request the row makes.
func TestTheScopeOfARowIsWhatTheCheckAsksFor(t *testing.T) {
	t.Parallel()
	r := catalogueResource()
	for _, o := range Catalogue(r) {
		req := Request{Op: Op(o.Name)}
		if o.Action != nil {
			req = Request{Op: OpPatch, Action: o.Action.Name}
		}
		need := r.CheckScopes(nil, req)
		if len(need) != 1 || need[0] != o.Scope {
			t.Errorf("%s: row says %q, the check asks %v", o.Name, o.Scope, need)
		}
		if !slices.Contains(r.ScopeNames(), o.Scope) {
			t.Errorf("%s: scope %q is not a name of the resource", o.Name, o.Scope)
		}
	}
	if BatchOperation(nil).Scope != "" {
		t.Errorf("batch needs the scopes of its operations, not one of its own")
	}
}

// TestTheEffectAndTheMoveFactsOfARow: read for a get and a list, write for the rest, high_impact for a HighImpact move; a move's From
// and To are the declaration's.
func TestTheEffectAndTheMoveFactsOfARow(t *testing.T) {
	t.Parallel()
	r := catalogueResource()
	want := map[string]Effect{"list": EffectRead, "get": EffectRead, "create": EffectWrite, "update": EffectWrite, "patch": EffectWrite,
		"delete": EffectWrite, "restore": EffectWrite, "erase": EffectWrite, "pay": EffectWrite, "cancel": EffectHighImpact, "reopen": EffectWrite}
	rows := Catalogue(r)
	if len(rows) != len(want) {
		t.Fatalf("%d rows, want %d", len(rows), len(want))
	}
	for _, o := range rows {
		if o.Effect != want[o.Name] {
			t.Errorf("%s: effect %q, want %q", o.Name, o.Effect, want[o.Name])
		}
		if o.Action == nil {
			if o.From != nil || o.To != "" {
				t.Errorf("%s: a row that is no move has From/To", o.Name)
			}
			continue
		}
		if !slices.Equal(o.From, o.Action.From) || o.To != o.Action.To {
			t.Errorf("%s: From %v To %q, the declaration says %v %q", o.Name, o.From, o.To, o.Action.From, o.Action.To)
		}
	}
	if BatchOperation(nil).Effect != EffectWrite {
		t.Errorf("batch writes")
	}
	for _, o := range append(rows, BatchOperation(nil)) { // external and pure are reserved: no declared resource's operation has them
		if !slices.Contains([]Effect{EffectRead, EffectWrite, EffectHighImpact}, o.Effect) {
			t.Errorf("%s: effect %q is reserved", o.Name, o.Effect)
		}
	}
}

// TestTheErrorsOfARowAreTheCodesOfItsOutcomes: every outcome's code is in Errors, once, and what the row implies is too.
func TestTheErrorsOfARowAreTheCodesOfItsOutcomes(t *testing.T) {
	t.Parallel()
	r := catalogueResource()
	r.Hook = func(context.Context, Request, map[string]any) error { return nil } // a row lists hook_refused only when there is a Hook to refuse
	rows := append(Catalogue(r), BatchOperation([]Resource{r}))
	for _, o := range rows {
		for _, oc := range o.Outcomes {
			if oc.Code == "" || (oc.When.Holds(r) || oc.Code == "invalid_query") != slices.Contains(o.Errors, oc.Code) { // an outcome that does not hold for the resource is not an error of it (a get names invalid_query always)
				t.Errorf("%s: outcome %d %q has code %q, Holds %v, Errors %v", o.Name, oc.Status, oc.Text, oc.Code, oc.When.Holds(r), o.Errors)
			}
		}
		if (o.Method == "GET") != slices.Contains(o.Errors, CodeTooManyParameters) {
			t.Errorf("%s %s: Errors %v; too many parameters is the answer of a read alone", o.Method, o.Name, o.Errors)
		}
		if !slices.IsSorted(o.Errors) || len(slices.Compact(slices.Clone(o.Errors))) != len(o.Errors) {
			t.Errorf("%s: Errors %v are not sorted and distinct", o.Name, o.Errors)
		}
		if (o.Hooked || o.Body == BodyBatch) != slices.Contains(o.Errors, "hook_refused") || slices.Contains(o.Errors, CodeActionRefused) || (o.Version || o.Idempotent) != slices.Contains(o.Errors, "invalid_header") ||
			(o.Version || o.Body == BodyBatch) != slices.Contains(o.Errors, "precondition_required") || o.Idempotent != slices.Contains(o.Errors, "key_reused") {
			t.Errorf("%s: Errors %v do not follow Hooked, Move, Version and Idempotent", o.Name, o.Errors)
		}
	}
	// a view's moves (core's outbox_message) are an override's, whose If-Match is optional: a stale one is 412, none or an empty one is no 428
	view := Resource{Name: "outbox_message", Plural: OutboxViewName, ReadOnly: true, Actions: []Action{{Name: "retry"}, {Name: "discard"}}}
	moves := 0
	for _, o := range Catalogue(view) {
		if !o.Version {
			continue
		}
		moves++
		if slices.Contains(o.Errors, "precondition_required") || !slices.Contains(o.Errors, "precondition_failed") {
			t.Errorf("%s of a view: Errors %v, want precondition_failed and no precondition_required", o.Name, o.Errors)
		}
	}
	// only an action of the outbox answers these two as its own code, so its rows list them, and the batch of an app that has it
	refused := func(o Operation) bool {
		return slices.Contains(o.Errors, CodeActionRefused) && slices.Contains(o.Errors, CodeStale)
	}
	for _, o := range append(Catalogue(view), BatchOperation([]Resource{r, view})) {
		if want := o.Action != nil || o.Body == BodyBatch; refused(o) != want {
			t.Errorf("%s: Errors %v, want action_refused and stale listed: %v", o.Name, o.Errors, want)
		}
	}
	if moves != 2 {
		t.Errorf("a view has %d moves, want 2", moves)
	}
}

// TestHookAndEdgeCodesAreListedOnlyWhereTheyCanHold: a resource with no Hook lists no hook_refused (nor does the batch of an app with
// none), and the batch lists referenced and unknown_reference only in an app that has an edge.
func TestHookAndEdgeCodesAreListedOnlyWhereTheyCanHold(t *testing.T) {
	t.Parallel()
	hook := func(context.Context, Request, map[string]any) error { return nil }
	plain := Resource{Name: "tag", Plural: "tags", Fields: []Field{{Name: "label", Type: String}}}
	hooked := Resource{Name: "note", Plural: "notes", Hook: hook, Fields: []Field{{Name: "t", Type: String}}}
	edged := Resource{Name: "deal", Plural: "deals", Fields: []Field{{Name: "tag_id", Type: Ref, Target: "tag"}}}
	for _, o := range Catalogue(plain) {
		if slices.Contains(o.Errors, "hook_refused") {
			t.Errorf("%s of a resource with no Hook lists hook_refused", o.Name)
		}
	}
	for _, o := range Catalogue(hooked) {
		if o.Hooked != slices.Contains(o.Errors, "hook_refused") {
			t.Errorf("%s of a resource with a Hook: Hooked %v, Errors %v", o.Name, o.Hooked, o.Errors)
		}
	}
	for _, c := range []struct {
		name string
		rs   []Resource
		hook bool
		edge bool
	}{{"none", []Resource{plain}, false, false}, {"hook", []Resource{plain, hooked}, true, false}, {"edge", []Resource{plain, edged}, false, true}} {
		got := BatchOperation(c.rs).Errors
		for code, want := range map[string]bool{"hook_refused": c.hook, "referenced": c.edge, CodeUnknownReference: c.edge} {
			if slices.Contains(got, code) != want {
				t.Errorf("batch of %s lists %v, %s should be listed: %v", c.name, got, code, want)
			}
		}
	}
}
