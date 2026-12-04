// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"encoding/json"
	"errors"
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
		"update_purchase":  {effect: EffectWrite, scope: "purchases:update", ifMatch: true, idem: true, errorHas: "precondition_failed"},
		"patch_purchase":   {effect: EffectWrite, scope: "purchases:update", ifMatch: true, idem: true, errorHas: "contention"},
		"delete_purchase":  {effect: EffectWrite, scope: "purchases:delete", ifMatch: true, idem: true, errorHas: "not_found"},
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

// TestTheRowSaysItsOpAndResult: a module reads from a row what it is to the rule and what it answers, never from its name; the
// scopes are those of the rows before Op was one of their members.
func TestTheRowSaysItsOpAndResult(t *testing.T) {
	ops, err := Operations([]Interface{Purchase{}, Claim{}})
	if err != nil {
		t.Fatal(err)
	}
	type row struct {
		op     Op
		result Result
		scope  string
	}
	want := map[string]row{
		"batch":       {"", ResultBatch, ""},
		"list_claims": {OpList, ResultPage, "claims:read"}, "get_claim": {OpGet, ResultRecord, "claims:read"},
		"create_claim": {OpCreate, ResultRecord, "claims:create"}, "update_claim": {OpUpdate, ResultRecord, "claims:update"},
		"patch_claim": {OpPatch, ResultRecord, "claims:update"}, "delete_claim": {OpDelete, ResultNone, "claims:delete"},
		"restore_claim":          {OpRestore, ResultRecord, "claims:restore"},
		"upload_claim_receipt":   {"", ResultNone, "claims:create"},
		"download_claim_receipt": {OpGet, ResultFile, "claims:read"}, "open_claim_receipt": {OpGet, ResultFile, "claims:read"},
		"list_purchases": {OpList, ResultPage, "purchases:read"}, "get_purchase": {OpGet, ResultRecord, "purchases:read"},
		"create_purchase": {OpCreate, ResultRecord, "purchases:create"}, "update_purchase": {OpUpdate, ResultRecord, "purchases:update"},
		"patch_purchase": {OpPatch, ResultRecord, "purchases:update"}, "delete_purchase": {OpDelete, ResultNone, "purchases:delete"},
		"restore_purchase": {OpRestore, ResultRecord, "purchases:restore"},
		"pay_purchase":     {OpPatch, ResultRecord, "purchases:pay"}, "ship_purchase": {OpPatch, ResultRecord, "purchases:ship"},
		"cancel_purchase": {OpPatch, ResultRecord, "purchases:cancel"}, "reopen_purchase": {OpPatch, ResultRecord, "purchases:reopen"},
	}
	if len(ops) != len(want) {
		t.Errorf("%d rows, want %d", len(ops), len(want))
	}
	for _, o := range ops {
		if got := (row{o.Op, o.Result, o.Scope}); got != want[o.ID] {
			t.Errorf("%s: got %+v, want %+v", o.ID, got, want[o.ID])
		}
	}
	b, err := json.Marshal([]Operation{mustOp(t, ops, "get_claim"), mustOp(t, ops, "batch")})
	if err != nil {
		t.Fatal(err)
	}
	var members []map[string]any
	if err := json.Unmarshal(b, &members); err != nil {
		t.Fatal(err)
	}
	if _, has := members[1]["op"]; has || members[0]["op"] != "get" || members[0]["result"] != "record" || members[1]["result"] != "batch" {
		t.Errorf("the members op and result: %s", b)
	}
}

// TestResourceNameIsTheCatalogueName: ResourceName is the name the rows of the schema carry.
func TestResourceNameIsTheCatalogueName(t *testing.T) {
	if got := ResourceName(APIKey{}); got != "api_key" || ResourceName(&APIKey{}) != got {
		t.Errorf("ResourceName(APIKey{}) = %q, want api_key, of a pointer too", got)
	}
	for _, s := range []Interface{APIKey{}, Purchase{}, Claim{}, Customer{}} {
		ops, err := Operations([]Interface{s})
		if err != nil {
			t.Fatal(err)
		}
		for _, o := range ops {
			if o.ID != "batch" && o.Resource != ResourceName(s) {
				t.Errorf("%T: the row %s names %q, ResourceName %q", s, o.ID, o.Resource, ResourceName(s))
			}
		}
	}
}

type Shelf struct{ Schema }

func (Shelf) Fields() []Field {
	return []Field{Enum("state").Values("open", "full"), Decimal("price", 10, 2), String("pin").Secret(), JSON("extra").Optional()}
}
func (Shelf) Edges() []Edge { return []Edge{To("owner", Customer{})} }

// TestConditionFieldsAreWhatAConditionReads: the system columns, the declared fields and the edges, and a Secret marked as one; a
// Check against them takes an edge and refuses the Secret as a Secret, not as an unknown field.
func TestConditionFieldsAreWhatAConditionReads(t *testing.T) {
	got, err := ConditionFields(Shelf{})
	if err != nil {
		t.Fatal(err)
	}
	want := []FieldInfo{
		{Name: "id", Kind: "ref"}, {Name: "created_at", Kind: "time"}, {Name: "updated_at", Kind: "time"},
		{Name: "created_by", Kind: "string"}, {Name: "updated_by", Kind: "string"},
		{Name: "state", Kind: "string", Enum: true}, {Name: "price", Kind: "decimal", Scale: 2}, {Name: "extra", Kind: "json"},
		{Name: "owner_id", Kind: "ref"}, {Name: "pin", Kind: "string", Secret: true},
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %+v\nwant %+v", got, want)
	}
	check := func(doc string) error {
		c, err := ParseCondition([]byte(doc))
		if err != nil {
			t.Fatal(err)
		}
		return c.Check(Decl{SubjectSlot: got}, ModeScope)
	}
	if err := check(`{"field":"owner_id","eq":"0b7b2c3a-0000-4000-8000-000000000001"}`); err != nil {
		t.Errorf("an edge: %v", err)
	}
	var ce *ConditionError
	if err := check(`{"field":"pin","eq":"1"}`); !errors.As(err, &ce) || ce.Faults[0].Code != "secret_field" {
		t.Errorf("a Secret: %v, want secret_field", err)
	}
	if _, err := ConditionFields(nil); err == nil {
		t.Error("no schema was accepted")
	}
}
