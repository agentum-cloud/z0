// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"slices"
	"strings"
	"testing"
)

type Grant struct{ Schema }
type Delegation struct{ Schema }
type Approval struct{ Schema }
type Pledge struct{ Schema }
type Lend struct{ Schema }
type Okay struct{ Schema }
type GRANTS struct{ Schema }

func (Grant) Fields() []Field      { return []Field{String("n").Optional()} }
func (Delegation) Fields() []Field { return []Field{String("n").Optional()} }
func (Approval) Fields() []Field   { return []Field{String("n").Optional()} }
func (Pledge) Fields() []Field     { return []Field{String("n").Optional()} }
func (Lend) Fields() []Field       { return []Field{String("n").Optional()} }
func (GRANTS) Fields() []Field     { return []Field{String("n").Optional()} }
func (Okay) Fields() []Field       { return []Field{String("n").Optional()} }
func (Pledge) Plural() string      { return "grants" }
func (Lend) Plural() string        { return "delegations" }
func (Okay) Plural() string        { return "approvals" }

func TestOperationsListsTheCatalogueOfPurchase(t *testing.T) {
	ops, err := Operations([]Interface{Purchase{}})
	if err != nil {
		t.Fatal(err)
	}
	if len(ops) != 12 || ops[0].ID != "batch" || ops[0].Scope != "" || ops[0].Effect != EffectWrite || !ops[0].Idempotent {
		t.Fatalf("want batch first among 12 operations, got %d: %+v", len(ops), ops[0])
	}
	if !slices.IsSortedFunc(ops, func(a, b Operation) int { return strings.Compare(a.Path+" "+a.Method, b.Path+" "+b.Method) }) {
		t.Errorf("the operations are not in the order of the OpenAPI paths")
	}
	want := map[string]struct {
		effect   Effect
		scope    string
		from     []string
		to       string
		input    []string
		ifMatch  bool
		idem     bool
		errorHas string
	}{
		"list_purchases":   {effect: EffectRead, scope: "purchases:read", errorHas: "invalid_query"},
		"get_purchase":     {effect: EffectRead, scope: "purchases:read", errorHas: "not_found"},
		"create_purchase":  {effect: EffectWrite, scope: "purchases:create", idem: true, errorHas: "invalid_record"},
		"update_purchase":  {effect: EffectWrite, scope: "purchases:update", ifMatch: true, errorHas: "precondition_failed"},
		"patch_purchase":   {effect: EffectWrite, scope: "purchases:update", ifMatch: true, idem: true, errorHas: "contention"},
		"delete_purchase":  {effect: EffectWrite, scope: "purchases:delete", ifMatch: true, errorHas: "not_found"},
		"restore_purchase": {effect: EffectWrite, scope: "purchases:restore", ifMatch: true, idem: true, errorHas: "precondition_required"},
		"pay_purchase":     {effect: EffectWrite, scope: "purchases:pay", from: []string{"new"}, to: "paid", ifMatch: true, idem: true, errorHas: "invalid_header"},
		"ship_purchase":    {effect: EffectWrite, scope: "purchases:ship", from: []string{"paid"}, to: "shipped", ifMatch: true, idem: true, errorHas: "invalid_header"},
		"cancel_purchase":  {effect: EffectHighImpact, scope: "purchases:cancel", from: []string{"new", "paid"}, to: "cancelled", input: []string{"cancel_reason"}, ifMatch: true, idem: true, errorHas: "invalid_header"},
		"reopen_purchase":  {effect: EffectWrite, scope: "purchases:reopen", ifMatch: true, idem: true, errorHas: "invalid_header"},
	}
	for _, o := range ops[1:] {
		w, ok := want[o.ID]
		if !ok {
			t.Errorf("unexpected operation %s", o.ID)
			continue
		}
		if o.Resource != "purchase" || o.Effect != w.effect || o.Scope != w.scope || !slices.Equal(o.From, w.from) || o.To != w.to ||
			!slices.Equal(o.Input, w.input) || o.IfMatch != w.ifMatch || o.Idempotent != w.idem || !slices.Contains(o.Errors, w.errorHas) || !slices.IsSorted(o.Errors) {
			t.Errorf("%s: got %+v, want %+v", o.ID, o, w)
		}
	}
	for _, c := range []string{"invalid_body", "unsupported_media", "contention", "outcome_unknown", "database_refused", "key_reused"} {
		if !slices.Contains(mustOp(t, ops, "patch_purchase").Errors, c) || slices.Contains(mustOp(t, ops, "get_purchase").Errors, c) {
			t.Errorf("%s: a write that takes a body and may be retried has it, a get has not", c)
		}
	}
	for _, o := range ops {
		if slices.Contains(o.Errors, "move_refused") || slices.Contains(o.Errors, "invalid_header") != (o.IfMatch || o.Idempotent) {
			t.Errorf("%s: %v (move_refused is a field code, invalid_header follows If-Match and Idempotency-Key)", o.ID, o.Errors)
		}
	}
	for _, id := range []string{"delete_purchase", "restore_purchase", "patch_purchase"} { // no Unique field, and no resource names a purchase
		if e := mustOp(t, ops, id).Errors; slices.Contains(e, "unique_conflict") || slices.Contains(e, "referenced") {
			t.Errorf("%s: %v lists a code that does not hold for a purchase", id, e)
		}
	}
	for _, o := range ops { // a purchase has no Hook, and no other resource is declared, so no row can be refused by one
		if slices.Contains(o.Errors, "hook_refused") {
			t.Errorf("%s lists hook_refused, and no Hook is declared", o.ID)
		}
	}
}

func mustOp(t *testing.T, ops []Operation, id string) Operation {
	t.Helper()
	i := slices.IndexFunc(ops, func(o Operation) bool { return o.ID == id })
	if i < 0 {
		t.Fatalf("no operation %s", id)
	}
	return ops[i]
}

func TestOperationsRefusesWhatNewRefuses(t *testing.T) {
	bad := []Interface{Purchase{}, Purchase{}}
	_, want := New(bad)
	_, got := Operations(bad)
	if want == nil || got == nil || got.Error() != want.Error() {
		t.Errorf("Operations: %v, New: %v", got, want)
	}
}

func TestAGrantNameIsKeptForZ0(t *testing.T) {
	for name, s := range map[string]Interface{"grant": Grant{}, "delegation": Delegation{}, "approval": Approval{},
		"grants": Pledge{}, "delegations": Lend{}, "approvals": Okay{}} {
		_, err := Operations([]Interface{s})
		if err == nil || !strings.Contains(err.Error(), `"`+name+`" is one z0 keeps`) {
			t.Errorf("%s: want a refusal naming it, got %v", name, err)
		}
	}
}

// TestAGrantNameWhoseNameIsItsPluralIsRefusedOnce: type GRANTS has the name and the plural "grants", and one problem.
func TestAGrantNameWhoseNameIsItsPluralIsRefusedOnce(t *testing.T) {
	_, err := Operations([]Interface{GRANTS{}})
	if err == nil || strings.Count(err.Error(), "is one z0 keeps") != 1 {
		t.Errorf("want one refusal, got %v", err)
	}
}

// TestTheBatchListsTheCodesOfAnEdgeOnlyInAnAppThatHasOne: Operations passes the app's resources to the batch row.
func TestTheBatchListsTheCodesOfAnEdgeOnlyInAnAppThatHasOne(t *testing.T) {
	for _, c := range []struct {
		schemas []Interface
		edge    bool
	}{{[]Interface{Customer{}}, false}, {[]Interface{Customer{}, Invoice{}}, true}} {
		ops, err := Operations(c.schemas)
		if err != nil {
			t.Fatal(err)
		}
		got := mustOp(t, ops, "batch").Errors
		for _, code := range []string{"referenced", "unknown_reference"} {
			if slices.Contains(got, code) != c.edge {
				t.Errorf("batch of %d schemas lists %v, %s should be listed: %v", len(c.schemas), got, code, c.edge)
			}
		}
	}
}
