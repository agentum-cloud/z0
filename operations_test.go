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

func TestOperationsListsTheCatalogueOfPurchase(t *testing.T) {
	t.Parallel()
	ops, err := Operations([]Interface{Purchase{}})
	if err != nil {
		t.Fatal(err)
	}
	batch := mustOp(t, ops, "batch")
	if len(ops) != 12+13+50+12+12 || batch.Scope != "" || batch.Effect != EffectWrite || !batch.Idempotent { // with core's 13 of the decisions, 50 of the flows and 12 of the approvals, and an erase of each of the twelve resources
		t.Fatalf("want batch among 12+13+50+12+12 operations, got %d: %+v", len(ops), batch)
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
		"list_purchases":   {effect: EffectRead, scope: "purchases:list", errorHas: "invalid_query"},
		"get_purchase":     {effect: EffectRead, scope: "purchases:read", errorHas: "not_found"},
		"create_purchase":  {effect: EffectWrite, scope: "purchases:create", idem: true, errorHas: "invalid_record"},
		"update_purchase":  {effect: EffectWrite, scope: "purchases:update", ifMatch: true, idem: true, errorHas: "precondition_failed"},
		"patch_purchase":   {effect: EffectWrite, scope: "purchases:patch", ifMatch: true, idem: true, errorHas: "contention"},
		"delete_purchase":  {effect: EffectWrite, scope: "purchases:delete", ifMatch: true, idem: true, errorHas: "not_found"},
		"restore_purchase": {effect: EffectWrite, scope: "purchases:restore", ifMatch: true, idem: true, errorHas: "precondition_required"},
		"erase_purchase":   {effect: EffectWrite, scope: "purchases:erase", ifMatch: true, idem: true, errorHas: "in_use"},
		"pay_purchase":     {effect: EffectWrite, scope: "purchases:pay", from: []string{"new"}, to: "paid", ifMatch: true, idem: true, errorHas: "invalid_header"},
		"ship_purchase":    {effect: EffectWrite, scope: "purchases:ship", from: []string{"paid"}, to: "shipped", ifMatch: true, idem: true, errorHas: "invalid_header"},
		"cancel_purchase":  {effect: EffectHighImpact, scope: "purchases:cancel", from: []string{"new", "paid"}, to: "cancelled", input: []string{"cancel_reason"}, ifMatch: true, idem: true, errorHas: "invalid_header"},
		"reopen_purchase":  {effect: EffectWrite, scope: "purchases:reopen", ifMatch: true, idem: true, errorHas: "invalid_header"},
	}
	for _, o := range ops {
		if o.ID == "batch" || coreResource(o.Resource) { // TestTheRowSaysItsOpAndResult lists them
			continue
		}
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
		if slices.Contains(o.Errors, "action_refused") || slices.Contains(o.Errors, "invalid_header") != (o.IfMatch || o.Idempotent) {
			t.Errorf("%s: %v (action_refused is a field code, invalid_header follows If-Match and Idempotency-Key)", o.ID, o.Errors)
		}
	}
	for _, id := range []string{"delete_purchase", "restore_purchase", "patch_purchase"} { // no Unique field, and no resource names a purchase
		if e := mustOp(t, ops, id).Errors; slices.Contains(e, "unique_conflict") || slices.Contains(e, "referenced") {
			t.Errorf("%s: %v lists a code that does not hold for a purchase", id, e)
		}
	}
	for _, o := range ops { // a purchase has no Hook; core's decision resources have the judge's, so their rows and the batch list it
		if slices.Contains(o.Errors, "hook_refused") != (o.ID == "batch" || coreResource(o.Resource) && o.Effect != EffectRead && o.Name != "erase") { // an erase runs no Hook
			t.Errorf("%s: %v, and only core's decision resources declare a Hook", o.ID, o.Errors)
		}
	}
}

// coreResource says whether name is one of core's seven resources, the decision tables and the flows, which every app has.
func coreResource(name string) bool {
	return slices.Contains([]string{"decision", "decision_version", "flow", "flow_version", "flow_run", "flow_step", "flow_wait", "flow_scan", "flow_task", "approval_request", "approval"}, name)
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
	t.Parallel()
	bad := []Interface{Purchase{}, Purchase{}}
	_, want := New(bad, allowAllSeed(bad)...)
	_, got := Operations(bad)
	if want == nil || got == nil || got.Error() != want.Error() {
		t.Errorf("Operations: %v, New: %v", got, want)
	}
}

// TestTheBatchListsTheCodesOfAnEdgeOnlyInAnAppThatHasOne: Operations passes the app's resources to the batch row.
func TestTheBatchListsTheCodesOfAnEdgeOnlyInAnAppThatHasOne(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		schemas []Interface
		edge    bool
	}{{[]Interface{Customer{}}, true}, {[]Interface{Customer{}, Invoice{}}, true}} { // every app has core's decision_version edges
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
	t.Parallel()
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
		"list_claims": {OpList, ResultPage, "claims:list"}, "get_claim": {OpGet, ResultRecord, "claims:read"},
		"create_claim": {OpCreate, ResultRecord, "claims:create"}, "update_claim": {OpUpdate, ResultRecord, "claims:update"},
		"patch_claim": {OpPatch, ResultRecord, "claims:patch"}, "delete_claim": {OpDelete, ResultNone, "claims:delete"},
		"restore_claim":          {OpRestore, ResultRecord, "claims:restore"},
		"upload_claim_receipt":   {"", ResultNone, "claims:upload_receipt"},
		"download_claim_receipt": {OpGet, ResultFile, "claims:download_receipt"}, "open_claim_receipt": {OpGet, ResultFile, "claims:open_receipt"},
		"list_purchases": {OpList, ResultPage, "purchases:list"}, "get_purchase": {OpGet, ResultRecord, "purchases:read"},
		"create_purchase": {OpCreate, ResultRecord, "purchases:create"}, "update_purchase": {OpUpdate, ResultRecord, "purchases:update"},
		"patch_purchase": {OpPatch, ResultRecord, "purchases:patch"}, "delete_purchase": {OpDelete, ResultNone, "purchases:delete"},
		"restore_purchase": {OpRestore, ResultRecord, "purchases:restore"},
		"pay_purchase":     {OpPatch, ResultRecord, "purchases:pay"}, "ship_purchase": {OpPatch, ResultRecord, "purchases:ship"},
		"cancel_purchase": {OpPatch, ResultRecord, "purchases:cancel"}, "reopen_purchase": {OpPatch, ResultRecord, "purchases:reopen"},
		// core's two decision resources, in every app
		"list_decisions": {OpList, ResultPage, "decisions:list"}, "get_decision": {OpGet, ResultRecord, "decisions:read"},
		"create_decision": {OpCreate, ResultRecord, "decisions:create"}, "update_decision": {OpUpdate, ResultRecord, "decisions:update"},
		"patch_decision": {OpPatch, ResultRecord, "decisions:patch"}, "delete_decision": {OpDelete, ResultNone, "decisions:delete"},
		"restore_decision": {OpRestore, ResultRecord, "decisions:restore"}, "evaluate_decision": {OpPatch, ResultRecord, "decisions:evaluate"},
		"list_decision_versions": {OpList, ResultPage, "decision_versions:list"}, "get_decision_version": {OpGet, ResultRecord, "decision_versions:read"},
		"create_decision_version": {OpCreate, ResultRecord, "decision_versions:create"}, "delete_decision_version": {OpDelete, ResultNone, "decision_versions:delete"},
		"activate_decision": {OpPatch, ResultRecord, "decisions:activate"}, // RT98: the pointer moves by the parent's action; a version is immutable, so it has no update, patch, restore or move
	}
	// core's five flow resources, in every app: the seven rows of a resource, and the moves of a version and of a run
	for _, r := range []struct {
		name, plural string
		moves        []string
	}{
		{"flow", "flows", []string{"activate"}}, {"flow_version", "flow_versions", nil},
		{"flow_run", "flow_runs", []string{"retry", "pause", "resume", "compensate", "terminate", "settle"}}, {"flow_step", "flow_steps", nil}, {"flow_wait", "flow_waits", nil},
		{"flow_scan", "flow_scans", nil}, {"flow_task", "flow_tasks", nil},
	} {
		want["list_"+r.plural], want["get_"+r.name] = row{OpList, ResultPage, r.plural + ":list"}, row{OpGet, ResultRecord, r.plural + ":read"}
		want["create_"+r.name], want["delete_"+r.name] = row{OpCreate, ResultRecord, r.plural + ":create"}, row{OpDelete, ResultNone, r.plural + ":delete"}
		if r.name != "flow_version" && r.name != "flow_task" { // a version and a task are immutable: no update, no patch, no restore
			want["update_"+r.name], want["patch_"+r.name] = row{OpUpdate, ResultRecord, r.plural + ":update"}, row{OpPatch, ResultRecord, r.plural + ":patch"}
			want["restore_"+r.name] = row{OpRestore, ResultRecord, r.plural + ":restore"}
		}
		for _, m := range r.moves {
			want[m+"_"+r.name] = row{OpPatch, ResultRecord, r.plural + ":" + m}
		}
	}
	// core's two approval resources: an approval is Immutable (no update, patch or restore); a request has the seven rows and its cancel
	for _, r := range []struct{ name, plural string }{{"approval_request", "approval_requests"}, {"approval", "approvals"}} {
		want["list_"+r.plural], want["get_"+r.name] = row{OpList, ResultPage, r.plural + ":list"}, row{OpGet, ResultRecord, r.plural + ":read"}
		want["create_"+r.name], want["delete_"+r.name] = row{OpCreate, ResultRecord, r.plural + ":create"}, row{OpDelete, ResultNone, r.plural + ":delete"}
		if r.name == "approval_request" {
			want["update_"+r.name], want["patch_"+r.name] = row{OpUpdate, ResultRecord, r.plural + ":update"}, row{OpPatch, ResultRecord, r.plural + ":patch"}
			want["restore_"+r.name], want["cancel_"+r.name] = row{OpRestore, ResultRecord, r.plural + ":restore"}, row{OpPatch, ResultRecord, r.plural + ":cancel"}
		}
	}
	// an erase row on every stored resource, an Immutable one too (the plurals of all thirteen, by their names)
	for name, plural := range map[string]string{"claim": "claims", "purchase": "purchases", "decision": "decisions", "decision_version": "decision_versions",
		"flow": "flows", "flow_version": "flow_versions", "flow_run": "flow_runs", "flow_step": "flow_steps", "flow_wait": "flow_waits", "flow_scan": "flow_scans", "flow_task": "flow_tasks",
		"approval_request": "approval_requests", "approval": "approvals"} {
		want["erase_"+name] = row{OpErase, ResultNone, plural + ":erase"}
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
	t.Parallel()
	if got := ResourceName(APIKey{}); got != "api_key" || ResourceName(&APIKey{}) != got {
		t.Errorf("ResourceName(APIKey{}) = %q, want api_key, of a pointer too", got)
	}
	for _, s := range []Interface{APIKey{}, Purchase{}, Claim{}, Customer{}} {
		ops, err := Operations([]Interface{s})
		if err != nil {
			t.Fatal(err)
		}
		for _, o := range ops {
			if o.ID != "batch" && !coreResource(o.Resource) && o.Resource != ResourceName(s) {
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
	t.Parallel()
	got, err := ConditionFields(Shelf{})
	if err != nil {
		t.Fatal(err)
	}
	want := []FieldInfo{
		{Name: "id", Kind: "ref"}, {Name: "version", Kind: "int"}, {Name: "created_at", Kind: "time"}, {Name: "updated_at", Kind: "time"},
		{Name: "created_by", Kind: "string"}, {Name: "updated_by", Kind: "string"},
		{Name: "created_kind", Kind: "string"}, {Name: "created_via", Kind: "string"},
		{Name: "state", Kind: "string", Enum: true}, {Name: "price", Kind: "decimal", Scale: 2}, {Name: "extra", Kind: "json"},
		{Name: "owner_id", Kind: "ref", Target: "customer"}, {Name: "pin", Kind: "string", Secret: true},
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %+v\nwant %+v", got, want)
	}
	check := func(doc string) error {
		c, err := ParseCondition([]byte(doc))
		if err != nil {
			t.Fatal(err)
		}
		return c.Check(Decl{SubjectSlot: got})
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
