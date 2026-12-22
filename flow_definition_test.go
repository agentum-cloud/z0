// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	fl "github.com/agentum-cloud/z0/internal/flow"
)

// RefundRequest and Payout are the two resources of the refund flow of docs/flow.md, "The definition".
type RefundRequest struct{ Schema }

// Fields lists the request: its status is a move's, its pin a Secret.
func (RefundRequest) Fields() []Field {
	return []Field{
		Enum("status").Values("new", "approved").Default("new").Strict().Filter(),
		Int("amount"),
		String("channel").MaxLen(20).Optional(),
		String("pin").MaxLen(20).Optional().Secret(),
		String("hold_id").MaxLen(36).Optional(),
	}
}

// Moves: approve.
func (RefundRequest) Actions() []Action {
	return []Action{Act("approve").Sets("status", "approved").From("new")}
}

// Payout is the payment of a request.
type Payout struct{ Schema }

// Fields lists the payout.
func (Payout) Fields() []Field { return []Field{Int("amount")} }

// Edges: the request paid.
func (Payout) Edges() []Edge { return []Edge{To("refund_request", RefundRequest{})} }

// definitionApp serves the refund resources with the flow resources open to ann; it answers the address and a function that saves a
// definition as a new draft version of one flow and answers the status and the body.
func definitionApp(t *testing.T) (*httptest.Server, func(def string) (int, string)) {
	t.Helper()
	return definitionAppOf(t, RefundRequest{}, Payout{})
}

// definitionAppOf is definitionApp over other resources.
func definitionAppOf(t *testing.T, schemas ...Interface) (*httptest.Server, func(def string) (int, string)) {
	t.Helper()
	_, ts := postgresApp(t, schemas, withOpenRules(), withOpenFlowRules(), asAnn)
	code, _, b := hdo(t, "POST", ts.URL+"/flows", `{"name":"refunds"}`)
	var f struct{ ID string }
	if err := json.Unmarshal([]byte(b), &f); code != 201 || err != nil {
		t.Fatalf("flow: %d %s", code, b)
	}
	return ts, func(def string) (int, string) {
		code, _, b := hdo(t, "POST", ts.URL+"/flow_versions", `{"flow_id":"`+f.ID+`","definition":`+def+`}`)
		return code, b
	}
}

// refusedAt says the save was refused (422) and one fault of the answer has the code (any code when "") at the pointer or inside it.
func refusedAt(t *testing.T, code int, body, wantCode, pointer string) {
	t.Helper()
	var a struct {
		Errors []struct{ Code, Field string }
	}
	if err := json.Unmarshal([]byte(body), &a); err != nil || code != 422 {
		t.Errorf("%d %s, want a 422 with errors at %s", code, body, pointer)
		return
	}
	for _, e := range a.Errors {
		if strings.HasPrefix(e.Field, pointer) && (wantCode == "" || e.Code == wantCode) {
			return
		}
	}
	t.Errorf("no fault %q at %s in %s", wantCode, pointer, body)
}

const (
	onCreate = `"trigger":{"type":"refund_request.create"},`
	pay      = `{"stepId":"pay","operationId":"create_payout","requestBody":{"refund_request_id":"$input.id","amount":"$input.amount"}}`
)

// saveRefusals are the definitions the save refuses, each with the code and the pointer of its fault; the grammar test reads them too.
var saveRefusals = map[string]struct{ def, code, at string }{
	"unknown operationId":    {`{"steps":[{"stepId":"a","operationId":"nope"}]}`, "unknown_operation", "/definition/steps/0/operationId"},
	"an own resource":        {`{"steps":[{"stepId":"a","operationId":"get_flow","parameters":{"id":"x"}}]}`, "module_resource", "/definition/steps/0/operationId"},
	"a later step":           {`{` + onCreate + `"steps":[{"stepId":"a","operationId":"get_refund_request","parameters":{"id":"$steps.b.x"}},{"stepId":"b","operationId":"get_refund_request","parameters":{"id":"$input.id"},"outputs":{"x":"$response.body#/id"}}]}`, "unknown_path", "/definition/steps/0/parameters/id"},
	"no trigger, no input":   {`{"steps":[{"stepId":"a","operationId":"get_refund_request","parameters":{"id":"$input.id"}}]}`, "unknown_path", "/definition/steps/0/parameters/id"},
	"an output not answered": {`{` + onCreate + `"steps":[{"stepId":"a","operationId":"get_refund_request","parameters":{"id":"$input.id"},"outputs":{"x":"$response.body#/nope"}}]}`, "unknown_path", "/definition/steps/0/outputs/x"},
	"an output of a Secret":  {`{` + onCreate + `"steps":[{"stepId":"a","operationId":"get_refund_request","parameters":{"id":"$input.id"},"outputs":{"x":"$response.body#/pin"}}]}`, "secret_field", "/definition/steps/0/outputs/x"},
	"delay zero":             {`{"steps":[{"stepId":"a","delay":"0s"}]}`, "bad_duration", "/definition/steps/0/delay"},
	"delay negative":         {`{"steps":[{"stepId":"a","delay":"-1h"}]}`, "bad_duration", "/definition/steps/0/delay"},
	"delay not a duration":   {`{"steps":[{"stepId":"a","delay":"soon"}]}`, "bad_duration", "/definition/steps/0/delay"},
	"self trigger":           {`{"trigger":{"type":"payout.create"},"steps":[{"stepId":"a","operationId":"create_payout","requestBody":{"amount":1}}]}`, "self_trigger", "/definition/steps/0/operationId"},
	"unknown event":          {`{"trigger":{"type":"refund_request.explode"},"steps":[` + pay + `]}`, "unknown_event", "/definition/trigger/type"},
	"an own resource event":  {`{"trigger":{"type":"flow_run.create"},"steps":[{"stepId":"a","delay":"1h"}]}`, "module_resource", "/definition/trigger/type"},
	"criteria off the input": {`{"trigger":{"type":"refund_request.create","criteria":{"field":"amount","gt":1}},"steps":[{"stepId":"a","delay":"1h"}]}`, "", "/definition/trigger/criteria"},
	"fields on a create":     {`{"trigger":{"type":"refund_request.create","fields":["amount"]},"steps":[{"stepId":"a","delay":"1h"}]}`, "schema", "/definition/trigger/fields"},
	"fields, a Secret":       {`{"trigger":{"type":"refund_request.update","fields":["pin"]},"steps":[{"stepId":"a","delay":"1h"}]}`, "unknown_path", "/definition/trigger/fields/0"},
	"fields, no such field":  {`{"trigger":{"type":"refund_request.patch","fields":["nope"]},"steps":[{"stepId":"a","delay":"1h"}]}`, "unknown_path", "/definition/trigger/fields/0"},
	"expect, a 404":          {`{"steps":[{"stepId":"a","operationId":"get_refund_request","parameters":{"id":"x"},"expect":["not_found"]}]}`, "bad_code", "/definition/steps/0/expect/0"},
	"expect, the old name":   {`{"steps":[{"stepId":"a","operationId":"get_refund_request","parameters":{"id":"x"},"expect":["move_refused"]}]}`, "bad_code", "/definition/steps/0/expect/0"},
	// 19.8: a refusal of the rows is expected by its row alone, never by a code nor by the default
	"expect, bare not_allowed":        {`{"steps":[{"stepId":"a","operationId":"approve_refund_request","parameters":{"id":"x"},"expect":["not_allowed"]}]}`, "bad_code", "/definition/steps/0/expect/0"},
	"expect, undetermined":            {`{"steps":[{"stepId":"a","operationId":"approve_refund_request","parameters":{"id":"x"},"expect":["undetermined"]}]}`, "bad_code", "/definition/steps/0/expect/0"},
	"expect, insufficient_scope":      {`{"steps":[{"stepId":"a","operationId":"approve_refund_request","parameters":{"id":"x"},"expect":["insufficient_scope"]}]}`, "bad_code", "/definition/steps/0/expect/0"},
	"expect, read_refused":            {`{"steps":[{"stepId":"a","operationId":"approve_refund_request","parameters":{"id":"x"},"expect":["read_refused"]}]}`, "bad_code", "/definition/steps/0/expect/0"},
	"expect, operation_gone":          {`{"steps":[{"stepId":"a","operationId":"approve_refund_request","parameters":{"id":"x"},"expect":["operation_gone"]}]}`, "bad_code", "/definition/steps/0/expect/0"},
	"expect, not_landed":              {`{"steps":[{"stepId":"a","operationId":"approve_refund_request","parameters":{"id":"x"},"expect":["not_landed"]}]}`, "bad_code", "/definition/steps/0/expect/0"},
	"expect, the default row":         {`{"steps":[{"stepId":"a","operationId":"approve_refund_request","parameters":{"id":"x"},"expect":[{"row":"default"}]}]}`, "bad_code", "/definition/steps/0/expect/0/row"},
	"expect, a row not of a key form": {`{"steps":[{"stepId":"a","operationId":"approve_refund_request","parameters":{"id":"x"},"expect":[{"row":"Locked"}]}]}`, "bad_code", "/definition/steps/0/expect/0/row"},
	"expect, a row and a member":      {`{"steps":[{"stepId":"a","operationId":"approve_refund_request","parameters":{"id":"x"},"expect":[{"row":"k","table":"t"}]}]}`, "unknown_member", "/definition/steps/0/expect/0/table"},
	"expect, a row on a wait":         {`{"steps":[{"stepId":"w","expect":[{"row":"k"}],"wait":{"record":{"resource":"refund_request","id":"x"},"until":{"field":"status","eq":"approved"},"timeout":"1h"}}]}`, "bad_code", "/definition/steps/0/expect/0"},
	"an unknown decision":             {`{"steps":[{"stepId":"a","operationId":"evaluate_decision","parameters":{"id":"no-such-table"}}]}`, "unknown_decision", "/definition/steps/0/parameters/id"},
	"a Secret read":                   {`{` + onCreate + `"steps":[{"stepId":"a","operationId":"create_payout","requestBody":{"amount":"$input.pin"}}]}`, "secret_field", "/definition/steps/0/requestBody/amount"},
	"a Secret written":                {`{"steps":[{"stepId":"a","operationId":"create_refund_request","requestBody":{"pin":"1234"}}]}`, "secret_field", "/definition/steps/0/requestBody/pin"},
	"a schedule of 30 seconds":        {`{"trigger":{"schedule":{"every":"30s"}},"steps":[{"stepId":"a","delay":"1h"}]}`, "bad_duration", "/definition/trigger/schedule/every"},   // the rest is TestScheduleSaveRefusals
	"an at trigger":                   {`{"trigger":{"at":{"resource":"invoice"}},"steps":[{"stepId":"a","delay":"1h"}]}`, "unknown_resource", "/definition/trigger/at/resource"}, // the rest is TestAtSaveRefusals
	"a duplicate stepId":              {`{"steps":[{"stepId":"a","delay":"1h"},{"stepId":"a","delay":"1h"}]}`, "duplicate_name", "/definition/steps/1/stepId"},
	"two actions":                     {`{"steps":[{"stepId":"a","delay":"1h","wait":{}}]}`, "one_action", "/definition/steps/0"},
	"an unknown member":               {`{"steps":[{"stepId":"a","delay":"1h","sleep":1}]}`, "unknown_member", "/definition/steps/0/sleep"},
	"the option of a flow":            {`{"one_run_per_record":true,"steps":[{"stepId":"a","delay":"1h"}]}`, "unknown_member", "/definition/one_run_per_record"},
	"no step":                         {`{"steps":[]}`, "schema", "/definition/steps"},
	// 18.57: the each
	"an each over a get":             {eachSteps(`{"operationId":"get_refund_request"}`, eachPay), "not_supported", "/definition/steps/0/each/operationId"},
	"an each over no operation":      {eachSteps(`{"operationId":"nope"}`, eachPay), "unknown_operation", "/definition/steps/0/each/operationId"},
	"an each of 17 steps":            {eachSteps(listRefunds, strings.Repeat(eachPay+",", 16)+eachPay), "too_large", "/definition/steps/0/steps"},
	"a wait in an each":              {eachSteps(listRefunds, `{"stepId":"w","wait":{}}`), "unknown_member", "/definition/steps/0/steps/0/wait"},
	"a delay in an each":             {eachSteps(listRefunds, `{"stepId":"w","delay":"1h"}`), "unknown_member", "/definition/steps/0/steps/0/delay"},
	"an end in an each":              {eachSteps(listRefunds, `{"stepId":"w","operationId":"create_payout","end":{"field":"$item.amount","gt":1}}`), "unknown_member", "/definition/steps/0/steps/0/end"},
	"an each in an each":             {eachSteps(listRefunds, `{"stepId":"w","each":`+listRefunds+`,"steps":[`+eachPay+`]}`), "unknown_member", "/definition/steps/0/steps/0/each"},
	"steps without an each":          {`{"steps":[{"stepId":"a","delay":"1h","steps":[` + eachPay + `]}]}`, "schema", "/definition/steps/0/steps"},
	"an each without steps":          {`{"steps":[{"stepId":"e","each":` + listRefunds + `}]}`, "schema", "/definition/steps/0"},
	"an each and a call":             {`{"steps":[{"stepId":"e","each":` + listRefunds + `,"operationId":"create_payout","steps":[` + eachPay + `]}]}`, "one_action", "/definition/steps/0"},
	"an each parameter, not indexed": {eachSteps(`{"operationId":"list_refund_requests","parameters":{"amount":1}}`, eachPay), "unindexed_read", "/definition/steps/0/each/parameters/amount"},
	"an each parameter, a Secret":    {eachSteps(`{"operationId":"list_refund_requests","parameters":{"pin":"1"}}`, eachPay), "unknown_path", "/definition/steps/0/each/parameters/pin"},
	"an each parameter reads $item":  {eachSteps(`{"operationId":"list_refund_requests","parameters":{"status":"$item.status"}}`, eachPay), "unknown_path", "/definition/steps/0/each/parameters/status"},
	"$item outside the body":         {`{"steps":[{"stepId":"p","operationId":"create_payout","requestBody":{"amount":"$item.amount"}}]}`, "unknown_path", "/definition/steps/0/requestBody/amount"},
	"$item of a Secret":              {eachSteps(listRefunds, `{"stepId":"p","operationId":"create_payout","requestBody":{"amount":"$item.pin"}}`), "unknown_path", "/definition/steps/0/steps/0/requestBody/amount"},
	"a sub step read after the join": {`{"steps":[{"stepId":"e","each":` + listRefunds + `,"steps":[{"stepId":"p","operationId":"create_payout","requestBody":{"amount":"$item.amount"},"outputs":{"x":"$response.body#/amount"}}]},` + pay + `,{"stepId":"q","operationId":"create_payout","requestBody":{"amount":"$steps.p.x"}}]}`, "unknown_path", "/definition/steps/2/requestBody/amount"},
	"a sub id of an earlier step":    {`{"steps":[{"stepId":"p","delay":"1h"},{"stepId":"e","each":` + listRefunds + `,"steps":[` + eachPay + `]}]}`, "duplicate_name", "/definition/steps/1/steps/0/stepId"},
	"a sub id of its each":           {`{"steps":[{"stepId":"p","each":` + listRefunds + `,"steps":[` + eachPay + `]}]}`, "duplicate_name", "/definition/steps/0/steps/0/stepId"},
	// 19.10: the list step
	"a list, no object":            {`{"steps":[{"stepId":"l","operationId":"list_refund_requests","parameters":"status"}]}`, "schema", "/definition/steps/0/parameters"},
	"a list, an unknown field":     {listStep(`{"nope":1}`), "unknown_path", "/definition/steps/0/parameters/nope"},
	"a list, not a Filter field":   {listStep(`{"amount":1}`), "unindexed_read", "/definition/steps/0/parameters/amount"},
	"a list, a Secret":             {listStep(`{"pin":"1"}`), "unknown_path", "/definition/steps/0/parameters/pin"},
	"a list, a bad operator":       {listStep(`{"status_gt":"new"}`), "unknown_path", "/definition/steps/0/parameters/status_gt"},
	"a list, sort not a Sort":      {listStep(`{"sort":"amount"}`), "unindexed_read", "/definition/steps/0/parameters/sort"},
	"a list, sort a Filter field":  {listStep(`{"sort":"-status"}`), "unindexed_read", "/definition/steps/0/parameters/sort"},
	"a list, sort no field":        {listStep(`{"sort":"nope"}`), "unknown_path", "/definition/steps/0/parameters/sort"},
	"a list, sort a Secret":        {listStep(`{"sort":"pin"}`), "unknown_path", "/definition/steps/0/parameters/sort"},
	"a list, sort a reference":     {`{` + onCreate + `"steps":[{"stepId":"l","operationId":"list_refund_requests","parameters":{"sort":"$input.channel"}}]}`, "unknown_path", "/definition/steps/0/parameters/sort"},
	"a list with expect":           {`{"steps":[{"stepId":"l","operationId":"list_refund_requests","expect":["action_refused"]}]}`, "unknown_member", "/definition/steps/0/expect"},
	"a list with outputs":          {`{"steps":[{"stepId":"l","operationId":"list_refund_requests","outputs":{"x":"$response.body#/items"}}]}`, "unknown_member", "/definition/steps/0/outputs"},
	"a list with a body":           {`{"steps":[{"stepId":"l","operationId":"list_refund_requests","requestBody":{"amount":1}}]}`, "unknown_member", "/definition/steps/0/requestBody"},
	"a list with a compensate":     {`{"steps":[{"stepId":"l","operationId":"list_refund_requests","compensate":{"operationId":"get_refund_request","parameters":{"id":"x"}}}]}`, "unknown_member", "/definition/steps/0/compensate"},
	"a compensate that lists":      {`{"steps":[{"stepId":"a","operationId":"create_payout","requestBody":{"amount":1},"compensate":{"operationId":"list_refund_requests"}}]}`, "not_supported", "/definition/steps/0/compensate/operationId"},
	"the ids as one id":            {`{"steps":[{"stepId":"l","operationId":"list_refund_requests"},{"stepId":"g","operationId":"get_refund_request","parameters":{"id":"$steps.l.ids"}}]}`, "kind_mismatch", "/definition/steps/1/parameters/id"},
	"the first of another, an id":  {`{"steps":[{"stepId":"l","operationId":"list_payouts"},{"stepId":"g","operationId":"get_refund_request","parameters":{"id":"$steps.l.first"}}]}`, "wrong_target", "/definition/steps/1/parameters/id"},
	"the first of another, a Ref":  {`{"steps":[{"stepId":"l","operationId":"list_payouts"},{"stepId":"p","operationId":"create_payout","requestBody":{"refund_request_id":"$steps.l.first","amount":1}}]}`, "wrong_target", "/definition/steps/1/requestBody/refund_request_id"},
	"the first of another, a term": {`{"steps":[{"stepId":"l","operationId":"list_payouts"},{"stepId":"p","operationId":"create_payout","requestBody":{"refund_request_id":{"ref":"$steps.l.first"},"amount":1}}]}`, "wrong_target", "/definition/steps/1/requestBody/refund_request_id"},
	"an edge's output, an id":      {`{"trigger":{"type":"refund_request.create"},"steps":[{"stepId":"p","operationId":"create_payout","requestBody":{"refund_request_id":"$input.id","amount":1},"outputs":{"r":"$response.body#/refund_request_id"}},{"stepId":"g","operationId":"get_payout","parameters":{"id":"$steps.p.r"}}]}`, "wrong_target", "/definition/steps/1/parameters/id"},
	// deferred group E: a list in an each's body (1134); a record's own id given where another resource's id goes (1138)
	"a list in an each":            {eachSteps(listRefunds, `{"stepId":"m","operationId":"list_refund_requests","parameters":{"status":"$item.status"}}`), "not_supported", "/definition/steps/0/steps/0/operationId"},
	"$input.id of another, an id":  {`{` + onCreate + `"steps":[{"stepId":"g","operationId":"get_payout","parameters":{"id":"$input.id"}}]}`, "wrong_target", "/definition/steps/0/parameters/id"},
	"$item.id of another, an id":   {eachSteps(`{"operationId":"list_payouts"}`, `{"stepId":"g","operationId":"get_refund_request","parameters":{"id":"$item.id"}}`), "wrong_target", "/definition/steps/0/steps/0/parameters/id"},
	"an output of id, of another":  {`{` + onCreate + `"steps":[{"stepId":"a","operationId":"get_refund_request","parameters":{"id":"$input.id"},"outputs":{"r":"$response.body#/id"}},{"stepId":"g","operationId":"get_payout","parameters":{"id":"$steps.a.r"}}]}`, "wrong_target", "/definition/steps/1/parameters/id"},
	"$input.id of another, a wait": {`{` + onCreate + `"steps":[{"stepId":"w","wait":{"record":{"resource":"payout","id":"$input.id"},"until":{"field":"amount","gt":1},"timeout":"1h"}}]}`, "wrong_target", "/definition/steps/0/wait/record/id"}}

// listStep is a definition of one list step "l" over the refund requests, with the parameters.
func listStep(params string) string {
	return `{"steps":[{"stepId":"l","operationId":"list_refund_requests","parameters":` + params + `}]}`
}

// eachPay is a step of the body of an each that makes a payout of the amount of its item.
const (
	eachPay     = `{"stepId":"p","operationId":"create_payout","requestBody":{"amount":"$item.amount"}}`
	listRefunds = `{"operationId":"list_refund_requests"}`
)

// eachSteps is a definition of one each step "e" over each, with the body steps.
func eachSteps(each, steps string) string {
	return `{"steps":[{"stepId":"e","each":` + each + `,"steps":[` + steps + `]}]}`
}

// TestEachSaveChecks (18.57): an each over a list, with filter parameters of the Filter fields, a body that reads $item and the outputs of the
// steps before it in the body, and a later step that reads the join, is saved; the refusals are the rows of saveRefusals. Since 19.10 a plain step
// that calls a list is a list step, saved (TestAListStepSaves).
func TestEachSaveChecks(t *testing.T) {
	t.Parallel()
	_, save := definitionApp(t)
	const ok = `{` + onCreate + `"steps":[{"stepId":"e","each":{"operationId":"list_refund_requests","parameters":{"status":"approved"}},"steps":[` +
		`{"stepId":"p","operationId":"create_payout","requestBody":{"refund_request_id":"$item.id","amount":"$item.amount"},"outputs":{"x":"$response.body#/amount"}},` +
		`{"stepId":"q","when":{"field":"$steps.p.x","gt":0},"operationId":"create_payout","requestBody":{"amount":"$steps.p.x"},"compensate":{"operationId":"get_refund_request","parameters":{"id":"$item.id"}}}]},` +
		`{"stepId":"after","when":{"field":"$steps.e.failed","eq":0},"delay":"1h","end":{"field":"$steps.e.count","gt":2}}]}`
	if code, body := save(ok); code != 201 {
		t.Fatalf("an each: %d %s", code, body)
	}
	if code, body := save(eachSteps(`{"operationId":"list_refund_requests","parameters":{"status":"$input.channel"}}`, eachPay)); code != 422 { // no trigger: $input has no field
		t.Errorf("a parameter that reads an input no trigger gives: %d %s", code, body)
	}
	_, body := save(eachSteps(`{"operationId":"nope"}`, eachPay))
	if strings.Contains(body, "create_payout") || strings.Contains(body, "get_refund_request") { // the close ones of an each are lists
		t.Errorf("an unknown operation of an each names an operation that is no list: %.300s", body)
	}
}

// TestSaveRefusals: a save of a version refuses what draft §4 forbids, every fault with the JSON Pointer of its place.
func TestSaveRefusals(t *testing.T) {
	t.Parallel()
	_, save := definitionApp(t)
	for name, c := range saveRefusals {
		t.Run(name, func(t *testing.T) {
			code, body := save(c.def)
			refusedAt(t, code, body, c.code, c.at)
		})
	}
}

// TestAnUnknownOperationIdListsTheCloseOnes: the refusal keeps its code and its pointer and says which ids a step may call that share the
// most words with the one it gave (at most 12, only ones the save would accept); a caller the table refuses is told none of them.
func TestAnUnknownOperationIdListsTheCloseOnes(t *testing.T) {
	t.Parallel()
	_, save := definitionApp(t)
	closeOnes := func(id string) []string {
		code, body := save(`{"steps":[{"stepId":"a","operationId":"` + id + `"}]}`)
		refusedAt(t, code, body, "unknown_operation", "/definition/steps/0/operationId")
		var a struct {
			Errors []struct{ Code, Detail string }
		}
		_ = json.Unmarshal([]byte(body), &a)
		for _, e := range a.Errors {
			if e.Code == "unknown_operation" {
				_, rest, _ := strings.Cut(e.Detail, "close ones: ")
				rest, _, _ = strings.Cut(rest, ";")
				return strings.Split(rest, ", ")
			}
		}
		t.Fatalf("no unknown_operation in %s", body)
		return nil
	}
	if l := closeOnes("approve_request_refund"); l[0] != "approve_refund_request" {
		t.Errorf("the closest of approve_request_refund: %v", l)
	}
	l := closeOnes("zzz")
	if len(l) != 12 {
		t.Errorf("an id with no word in common lists %d, want 12: %v", len(l), l)
	}
	for _, id := range l {
		if strings.HasPrefix(id, "list_") || strings.HasSuffix(id, "_flow") || strings.Contains(id, "flow_") {
			t.Errorf("%s is listed and the save would refuse it", id)
		}
	}
	_, ts := postgresApp(t, []Interface{RefundRequest{}, Payout{}}) // no table in force: the create of a version is refused first
	code, _, body := hdo(t, "POST", ts.URL+"/flow_versions", `{"flow_id":"5b7c0f0e-3a0e-4f35-9d1a-0d6a3a4f9a11","definition":{"steps":[{"stepId":"a","operationId":"nope"}]}}`)
	if code != 403 || strings.Contains(body, "close ones") || strings.Contains(body, "approve_refund_request") {
		t.Errorf("a refused caller: %d %.200s", code, body)
	}
}

// TestSaveKeepsAStrictFieldWrite: a save refuses only what a run refuses for every value. A create may name the Default and a patch the
// stored value or an edge, so a step that writes a Strict field is saved and the run answers for the value it gets.
func TestSaveKeepsAStrictFieldWrite(t *testing.T) {
	t.Parallel()
	_, save := definitionApp(t)
	if code, body := save(`{"steps":[{"stepId":"a","operationId":"create_refund_request","requestBody":{"status":"approved"}}]}`); code != 201 {
		t.Fatalf("a step writing a Strict field: %d %s, want 201", code, body)
	}
}

// TestSaveRefusesWhatCoreOwns (18.27c I2): a run is no person, so the activate of a Digest resource, which only core's route makes, is
// refused at the save as every run refuses it; an action of no owner is saved.
func TestSaveRefusesWhatCoreOwns(t *testing.T) {
	t.Parallel()
	_, save := definitionAppOf(t, StatusKey{}, RefundRequest{})
	const id = `"00000000-0000-4000-8000-000000000000"`
	code, body := save(`{"steps":[{"stepId":"a","operationId":"activate_status_key","parameters":{"id":` + id + `}}]}`)
	refusedAt(t, code, body, "not_supported", "/definition/steps/0/operationId")
	if code, body := save(`{"steps":[{"stepId":"a","operationId":"approve_refund_request","parameters":{"id":` + id + `}}]}`); code != 201 {
		t.Errorf("a step that is an action of no owner: %d %s, want 201", code, body)
	}
}

// TestWaitSaveChecks: a wait is saved when its record is one of the app, its id a reference of an id's kind, its until reads fields of that
// record and no instant, and it ends within 90 days; each refusal has the pointer of its place.
func TestWaitSaveChecks(t *testing.T) {
	t.Parallel()
	_, save := definitionApp(t)
	wait := func(w string) string {
		return `{` + onCreate + `"steps":[{"stepId":"w","wait":` + w + `}]}`
	}
	const rec = `"record":{"resource":"refund_request","id":"$input.id"}`
	const until = `"until":{"field":"status","eq":"approved"}`
	if code, body := save(wait(`{` + rec + `,` + until + `,"timeout":"72h"}`)); code != 201 {
		t.Fatalf("a valid wait: %d %s", code, body)
	}
	if code, body := save(wait(`{` + rec + `,` + until + `,"timeout":"2160h"}`)); code != 201 {
		t.Fatalf("a wait of 90 days: %d %s", code, body)
	}
	if code, body := save(wait(`{` + rec + `,` + until + `}`)); code != 201 {
		t.Fatalf("a wait with the default timeout: %d %s", code, body)
	}
	// 18.55: a wait may list wait_timeout, and a later step then reads its code; without expect the code is no output of the wait
	expecting := func(expect string) string {
		return `{` + onCreate + `"steps":[{"stepId":"w",` + expect + `"wait":{` + rec + `,` + until + `}},{"stepId":"d","when":{"field":"$steps.w.code","ne":null},"delay":"1h"}]}`
	}
	if code, body := save(expecting(`"expect":["wait_timeout"],`)); code != 201 {
		t.Fatalf("a wait that lists wait_timeout: %d %s", code, body)
	}
	for name, c := range map[string]struct{ def, code, at string }{
		"the code without expect":     {expecting(``), "unknown_path", "/definition/steps/1/when"},
		"expect, a gone record":       {expecting(`"expect":["wait_record_gone"],`), "bad_code", "/definition/steps/0/expect/0"},
		"expect, a refusal of a call": {expecting(`"expect":["action_refused"],`), "bad_code", "/definition/steps/0/expect/0"},
		"expect, two codes":           {expecting(`"expect":["wait_timeout","wait_timeout"],`), "too_large", "/definition/steps/0/expect"},
		"expect on a delay":           {`{` + onCreate + `"steps":[{"stepId":"d","delay":"1h","expect":["wait_timeout"]}]}`, "one_action", "/definition/steps/0/expect"},
	} {
		t.Run(name, func(t *testing.T) {
			code, body := save(c.def)
			refusedAt(t, code, body, c.code, c.at)
		})
	}
	for name, c := range map[string]struct{ def, code, at string }{
		"no such resource":    {wait(`{"record":{"resource":"nope","id":"$input.id"},` + until + `}`), "unknown_resource", "/definition/steps/0/wait/record/resource"},
		"an own resource":     {wait(`{"record":{"resource":"flow_run","id":"$input.id"},"until":{"field":"status","eq":"done"}}`), "module_resource", "/definition/steps/0/wait/record/resource"},
		"an id that is text":  {wait(`{"record":{"resource":"refund_request","id":"abc"},` + until + `}`), "bad_expression", "/definition/steps/0/wait/record/id"},
		"an id of a number":   {wait(`{"record":{"resource":"refund_request","id":"$input.amount"},` + until + `}`), "", "/definition/steps/0/wait/record/id"},
		"an id of an edge":    {`{"trigger":{"type":"payout.create"},"steps":[{"stepId":"w","wait":{"record":{"resource":"payout","id":"$input.refund_request_id"},` + until + `}}]}`, "wrong_target", "/definition/steps/0/wait/record/id"},
		"until on a Secret":   {wait(`{` + rec + `,"until":{"field":"pin","eq":"x"}}`), "secret_field", "/definition/steps/0/wait/until"},
		"until on no field":   {wait(`{` + rec + `,"until":{"field":"nope","eq":"x"}}`), "unknown_path", "/definition/steps/0/wait/until"},
		"until reads now":     {wait(`{` + rec + `,"until":{"field":"created_at","lt":{"now":"-1h"}}}`), "now_in_until", "/definition/steps/0/wait/until"},
		"no until":            {wait(`{` + rec + `}`), "schema", "/definition/steps/0/wait"},
		"timeout of 91 days":  {wait(`{` + rec + `,` + until + `,"timeout":"2184h"}`), "bad_duration", "/definition/steps/0/wait/timeout"},
		"timeout zero":        {wait(`{` + rec + `,` + until + `,"timeout":"0s"}`), "bad_duration", "/definition/steps/0/wait/timeout"},
		"both members":        {wait(`{` + rec + `,` + until + `,"timeout":"72h","deadline":"2999-01-01T00:00:00Z"}`), "one_of", "/definition/steps/0/wait/deadline"},
		"a compensate":        {`{` + onCreate + `"steps":[{"stepId":"w","compensate":{"operationId":"get_refund_request"},"wait":{` + rec + `,` + until + `}}]}`, "no_compensate", "/definition/steps/0/compensate"},
		"a call and a member": {`{` + onCreate + `"steps":[{"stepId":"w","outputs":{},"wait":{` + rec + `,` + until + `}}]}`, "one_action", "/definition/steps/0/outputs"},
	} {
		t.Run(name, func(t *testing.T) {
			code, body := save(c.def)
			refusedAt(t, code, body, c.code, c.at)
		})
	}
}

// TestOldAndNewSaveChecks (18.56): a trigger's criteria may read $old when the write replaced a row (not a create) and $new when it left one (not
// a delete), by the same rules as $input: a field of the resource that is no Secret. Nothing else of a flow reads them.
func TestOldAndNewSaveChecks(t *testing.T) {
	t.Parallel()
	_, save := definitionApp(t)
	flow := func(typ, criteria string) string {
		return `{"trigger":{"type":"refund_request.` + typ + `","criteria":` + criteria + `},"steps":[{"stepId":"a","delay":"1h"}]}`
	}
	const crossed = `{"all":[{"field":"$old.amount","gt":10},{"field":"$new.amount","lte":10}]}`
	for name, def := range map[string]string{
		"a crossing on a patch":     flow("patch", crossed),
		"a crossing on an update":   flow("update", crossed),
		"$new on a create":          flow("create", `{"field":"$new.amount","gt":10}`),
		"$old on a delete":          flow("delete", `{"field":"$old.amount","gt":10}`),
		"$old with $input on patch": flow("patch", `{"all":[{"field":"$old.amount","gt":10},{"field":"$input.amount","lte":10}]}`),
	} {
		if code, body := save(def); code != 201 {
			t.Errorf("%s: %d %s", name, code, body)
		}
	}
	for name, c := range map[string]struct{ def, code, at string }{
		"$old on a create":     {flow("create", `{"field":"$old.amount","gt":10}`), "unknown_path", "/definition/trigger/criteria"},
		"$new on a delete":     {flow("delete", `{"field":"$new.amount","gt":10}`), "unknown_path", "/definition/trigger/criteria"},
		"$old, a Secret":       {flow("patch", `{"field":"$old.pin","eq":"x"}`), "secret_field", "/definition/trigger/criteria"},
		"$new, a Secret":       {flow("patch", `{"field":"$new.pin","eq":"x"}`), "secret_field", "/definition/trigger/criteria"},
		"$old, no such field":  {flow("patch", `{"field":"$old.nope","eq":"x"}`), "unknown_path", "/definition/trigger/criteria"},
		"$old in a step":       {`{` + onCreate + `"steps":[{"stepId":"a","when":{"field":"$old.amount","gt":1},"delay":"1h"}]}`, "unknown_path", "/definition/steps/0/when"},
		"$old in a step input": {`{"trigger":{"type":"refund_request.patch"},"steps":[{"stepId":"a","operationId":"create_payout","requestBody":{"amount":"$old.amount"}}]}`, "bad_expression", "/definition/steps/0/requestBody/amount"},
	} {
		t.Run(name, func(t *testing.T) {
			code, body := save(c.def)
			refusedAt(t, code, body, c.code, c.at)
		})
	}
}

// TestSaveKeepsTheRefundFlow: the flow of draft §4 is saved, with the type of its trigger written by the save and none a client sends.
func TestSaveKeepsTheRefundFlow(t *testing.T) {
	t.Parallel()
	ts, save := definitionApp(t)
	code, body := save(`{"trigger":{"type":"refund_request.create","criteria":{"field":"$input.channel","in":["web","phone"]}},"steps":[` +
		`{"stepId":"hold","operationId":"get_refund_request","parameters":{"id":"$input.id"},"outputs":{"held":"$response.body#/hold_id"},` +
		`"compensate":{"operationId":"approve_refund_request","parameters":{"id":"$input.id"}}},` +
		`{"stepId":"approval","when":{"field":"$input.amount","gt":100},"wait":{"record":{"resource":"refund_request","id":"$input.id"},"until":{"field":"status","eq":"approved"},"timeout":"72h"}},` +
		`{"stepId":"pay","operationId":"create_payout","requestBody":{"refund_request_id":"$input.id","amount":"$input.amount"},"expect":["unique_conflict"],"end":{"field":"$input.amount","gt":10000}},` +
		`{"stepId":"after","when":{"field":"$input.channel","eq":{"ref":"$steps.pay.code"}},"delay":"1h"}]}`)
	var v struct {
		ID          string
		TriggerType string `json:"trigger_type"`
	}
	if err := json.Unmarshal([]byte(body), &v); code != 201 || err != nil || v.TriggerType != "refund_request.create" {
		t.Fatalf("%d %s", code, body)
	}
	// a client never writes the type
	code, _, body = hdo(t, "POST", ts.URL+"/flow_versions", `{"flow_id":"`+flowOf(t, body)+`","trigger_type":"payout.create","definition":{"steps":[{"stepId":"a","delay":"1h"}]}}`)
	if code != 400 || !strings.Contains(body, `"generated"`) {
		t.Errorf("a client's trigger_type: %d %s", code, body)
	}
}

func flowOf(t *testing.T, version string) string {
	t.Helper()
	var v struct {
		FlowID string `json:"flow_id"`
	}
	if err := json.Unmarshal([]byte(version), &v); err != nil || v.FlowID == "" {
		t.Fatalf("no flow in %s", version)
	}
	return v.FlowID
}

// TestSaveLocksTableID: a decision table is written by its name and the version keeps its id: renaming the table afterwards changes nothing,
// and the version is still activated.
func TestSaveLocksTableID(t *testing.T) {
	t.Parallel()
	ts, save := definitionApp(t)
	code, _, body := hdo(t, "POST", ts.URL+"/decisions", `{"name":"refund-limit"}`)
	var d struct{ ID string }
	if err := json.Unmarshal([]byte(body), &d); code != 201 || err != nil {
		t.Fatalf("decision: %d %s", code, body)
	}
	code, body = save(`{"steps":[{"stepId":"check","operationId":"evaluate_decision","parameters":{"id":"refund-limit"},"requestBody":{"action":"get"}}]}`)
	var v struct {
		ID         string
		Definition struct {
			Steps []struct{ Parameters struct{ ID string } }
		}
	}
	if err := json.Unmarshal([]byte(body), &v); code != 201 || err != nil || v.Definition.Steps[0].Parameters.ID != d.ID {
		t.Fatalf("the version holds %s, want the id %s of the table: %d %s", v.Definition.Steps[0].Parameters.ID, d.ID, code, body)
	}
	_, h, _ := hdo(t, "GET", ts.URL+"/decisions/"+d.ID, "")
	if code, _, b := hdo(t, "PATCH", ts.URL+"/decisions/"+d.ID, `{"name":"renamed"}`, "If-Match", h.Get("ETag"), "Content-Type", "application/merge-patch+json"); code != 200 {
		t.Fatalf("rename: %d %s", code, b)
	}
	_, _, again := hdo(t, "GET", ts.URL+"/flow_versions/"+v.ID, "")
	if !strings.Contains(again, d.ID) || strings.Contains(again, "refund-limit") {
		t.Errorf("after the rename the version reads %s", again)
	}
	activateFlowVersion(t, ts.URL, v.ID)
}

// TestSavesShareNoState: a save that names an output after a field (an output "pin" that is the channel) renames only its own copy of the
// catalogue: a later save still reads the field by its own name and still finds the Secret pin a Secret.
func TestSavesShareNoState(t *testing.T) {
	t.Parallel()
	_, save := definitionApp(t)
	for i := range 2 { // twice: the second save meets what the first left, if it left anything
		if code, body := save(`{` + onCreate + `"steps":[{"stepId":"a","operationId":"get_refund_request","parameters":{"id":"$input.id"},"outputs":{"pin":"$response.body#/channel"}}]}`); code != 201 {
			t.Fatalf("save %d: %d %s", i, code, body)
		}
	}
	code, body := save(`{` + onCreate + `"steps":[{"stepId":"a","operationId":"create_payout","requestBody":{"amount":"$input.pin"}}]}`)
	refusedAt(t, code, body, "secret_field", "/definition/steps/0/requestBody/amount")
	if code, body := save(`{` + onCreate + `"steps":[{"stepId":"a","operationId":"get_refund_request","parameters":{"id":"$input.id"},"outputs":{"c":"$response.body#/channel"}}]}`); code != 201 {
		t.Errorf("the field channel is still read by its name: %d %s", code, body)
	}
}

// onlyCreateDecisions is the option that lets a caller create decision tables and nothing else of them: it may save, it may not read.
func onlyCreateDecisions(c *config) {
	ts := []map[string]any{{"name": "create-decision", "resource": "decision",
		"table": tableOf(`[{"key":"c","when":{"field":"$request.action","eq":"create"},"then":{"effect":"allow"}}]`)}}
	b, _ := json.Marshal(ts)
	WithSeed(b)(c)
}

// TestSaveFindsOnlyTheTablesTheCallerMayRead: a caller who may save flow versions but not read decisions is told "unknown_decision" of a table
// that is there, by its name and by its id, exactly as of one that is not.
func TestSaveFindsOnlyTheTablesTheCallerMayRead(t *testing.T) {
	t.Parallel()
	_, ts := postgresApp(t, []Interface{RefundRequest{}, Payout{}}, withOpenRules(), withOpenFlowRules(), asAnn)
	_, tsClosed := postgresApp(t, []Interface{RefundRequest{}, Payout{}}, withOpenFlowRules(), onlyCreateDecisions, asAnn)
	made := func(url string) (flowID, tableID string) {
		var f, d struct{ ID string }
		_, _, b := hdo(t, "POST", url+"/flows", `{"name":"refunds"}`)
		_ = json.Unmarshal([]byte(b), &f)
		code, _, b := hdo(t, "POST", url+"/decisions", `{"name":"secret-limits"}`)
		if err := json.Unmarshal([]byte(b), &d); code != 201 || err != nil {
			t.Fatalf("decision: %d %s", code, b)
		}
		return f.ID, d.ID
	}
	saveWith := func(url, flowID, ref string) (int, string) {
		code, _, b := hdo(t, "POST", url+"/flow_versions", `{"flow_id":"`+flowID+`","definition":{"steps":[{"stepId":"a","operationId":"evaluate_decision","parameters":{"id":"`+ref+`"},"requestBody":{"action":"get"}}]}}`)
		return code, b
	}
	flowID, tableID := made(ts.URL)
	for _, ref := range []string{"secret-limits", tableID} {
		if code, body := saveWith(ts.URL, flowID, ref); code != 201 {
			t.Fatalf("a caller who may read finds %q: %d %s", ref, code, body)
		}
	}
	flowID, tableID = made(tsClosed.URL)
	for _, ref := range []string{"secret-limits", tableID, "no-such-table", "5b7c0f0e-3a0e-4f35-9d1a-0d6a3a4f9a11"} {
		code, body := saveWith(tsClosed.URL, flowID, ref)
		refusedAt(t, code, body, "unknown_decision", "/definition/steps/0/parameters/id")
		if strings.Contains(body, "secret-limits") || strings.Contains(body, tableID) {
			t.Errorf("the refusal of %q names the table: %s", ref, body)
		}
	}
}

// TestAnUnreachableExpectWarnsOnlyToItsReader (19.11 FIX1, F1 and F2): a save warns expect_unreachable of a call of approve that expects
// action_refused when no allow row of the table in force of refund_request may judge a patch by a run of the flow, as the judge reads it.
// G1 L1's shape (a person's edit beside the approve rows) warns, so a person's patch row hides nothing; a row of approve and a patch does
// not, nor (19.11 D1) a patch row of the flow apart from its approve row. A caller who may not get the decision of refund_request is told nothing either way: the save answers the
// same whether the hidden table has that row or not. The seed's own save of the flow reads the table it made, so its version warns under
// G1's shape whoever may read the table.
func TestAnUnreachableExpectWarnsOnlyToItsReader(t *testing.T) {
	t.Parallel()
	g1 := `[{"key":"staff-writes","when":{"all":[{"field":"$request.action","in":["create","update","patch"]},{"field":"$request.kind","eq":"person"}]},"then":{"effect":"allow"}},` +
		`{"key":"staff-approves","when":{"all":[{"field":"$request.action","eq":"approve"},{"field":"$request.kind","eq":"person"}]},"then":{"effect":"allow"}},` +
		`{"key":"flow","when":{"all":[{"field":"$request.kind","eq":"service"},{"field":"$request.action","in":["get","approve"]}]},"then":{"effect":"allow"}}]`
	patched := strings.Replace(g1, `"in":["get","approve"]`, `"in":["get","approve","patch"]`, 1)
	apart := strings.TrimSuffix(g1, "]") + `,{"key":"flow-patches","when":{"all":[{"field":"$request.kind","eq":"service"},{"field":"$request.action","eq":"patch"}]},"then":{"effect":"allow"}}]`
	def := `{` + onCreate + `"steps":[{"stepId":"a","operationId":"approve_refund_request","parameters":{"id":"$input.id"},"expect":["action_refused"]}]}`
	for name, c := range map[string]struct {
		rows        string
		reads, want bool // the caller may get the decision; ann's save warns
	}{
		"G1 L1's shape, read":       {g1, true, true},
		"a patch row of approve":    {patched, true, false},
		"D1: a flow's patch apart":  {apart, true, false},
		"G1 L1's shape, hidden":     {g1, false, false},
		"a patch row of it, hidden": {patched, false, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			decisions := withOpenRules()
			if !c.reads {
				decisions = onlyCreateDecisions
			}
			table, _ := json.Marshal(tableOf(c.rows))
			seed := seedOf(`{"name":"refunds-access","resource":"refund_request","table":`+string(table)+`}`, `{"name":"seeded","definition":`+def+`}`)
			_, ts := postgresApp(t, []Interface{RefundRequest{}, Payout{}}, decisions, withOpenFlowRules(), seed, asAnn)
			_, _, seeded := hdo(t, "GET", ts.URL+"/flow_versions", "")
			if !strings.Contains(seeded, `"definition"`) || strings.Contains(seeded, fl.WarnExpectUnreachable) != (c.rows == g1) {
				t.Errorf("the seed's version, under G1's shape %v: %s", c.rows == g1, seeded)
			}
			var f struct{ ID string }
			_, _, b := hdo(t, "POST", ts.URL+"/flows", `{"name":"refunds"}`)
			_ = json.Unmarshal([]byte(b), &f)
			code, _, body := hdo(t, "POST", ts.URL+"/flow_versions", `{"flow_id":"`+f.ID+`","definition":`+def+`}`)
			if code != 201 || strings.Contains(body, fl.WarnExpectUnreachable) != c.want {
				t.Errorf("ann's save: %d %s, want a warning %v", code, body, c.want)
			}
		})
	}
}

// TestSaveAsksTheReadOfATableAsTheAgentThatSaves:the question "may the caller read this table" is the caller's with the agent it acts through: a
// row that refuses the read to whoever acts through bot hides the table from a save made through bot (an app with no WithAuth gives the question
// the actor of the request, and the agent is part of it).
func TestSaveAsksTheReadOfATableAsTheAgentThatSaves(t *testing.T) {
	t.Parallel()
	noBotReads := func(c *config) {
		ts := []map[string]any{{"name": "decisions", "resource": "decision", "table": tableOf(`[` + allowRow + `,{"key":"no-bot-reads","when":{"all":[{"field":"$request.action","eq":"get"},{"field":"$actor.via","has":"bot"}]},"then":{"effect":"deny"}}]`)}}
		b, _ := json.Marshal(ts)
		WithSeed(b)(c)
	}
	_, ts := postgresApp(t, []Interface{RefundRequest{}, Payout{}}, withOpenFlowRules(), noBotReads, asTestActor)
	var f struct{ ID string }
	_, _, b := hdo(t, "POST", ts.URL+"/flows", `{"name":"refunds"}`)
	_ = json.Unmarshal([]byte(b), &f)
	if code, _, b := hdo(t, "POST", ts.URL+"/decisions", `{"name":"secret-limits"}`); code != 201 {
		t.Fatalf("decision: %d %s", code, b)
	}
	save := func(who string) (int, string) {
		code, _, b := hdo(t, "POST", ts.URL+"/flow_versions", `{"flow_id":"`+f.ID+`","definition":{"steps":[{"stepId":"a","operationId":"evaluate_decision","parameters":{"id":"secret-limits"},"requestBody":{"action":"get"}}]}}`, "X-Test-Actor", who)
		return code, b
	}
	if code, body := save("ann:person"); code != 201 {
		t.Fatalf("a person who may read finds the table: %d %s", code, body)
	}
	code, body := save("ann:agent:bot")
	refusedAt(t, code, body, "unknown_decision", "/definition/steps/0/parameters/id")
}

// TestASaveRefusedToTheAgentTellsItNothingOfTheFlows: the question the Hook of flow_versions asks first (may the caller create this) carries the
// agent, so a row that refuses a create to whoever acts through bot is its answer for a flow that exists and for one that does not: the 422 of the
// definition, the same text twice or two different ones, is never the bot's to read. An app with no WithAuth gives the question the actor and
// the agent of the request itself.
func TestASaveRefusedToTheAgentTellsItNothingOfTheFlows(t *testing.T) {
	t.Parallel()
	noBotSaves := func(c *config) {
		ts := []map[string]any{{"name": "versions", "resource": "flow_version", "table": tableOf(`[` + allowRow + `,{"key":"no-bot","when":{"field":"$actor.via","has":"bot"},"then":{"effect":"deny"}}]`)}}
		b, _ := json.Marshal(ts)
		WithSeed(b)(c)
	}
	_, ts := postgresApp(t, []Interface{RefundRequest{}, Payout{}}, withOpenFlowRules("flow", "flow_run", "flow_step", "flow_wait"), noBotSaves, asTestActor)
	var f struct{ ID string }
	_, _, b := hdo(t, "POST", ts.URL+"/flows", `{"name":"refunds"}`)
	_ = json.Unmarshal([]byte(b), &f)
	save := func(who, flow string) (int, string) {
		code, _, b := hdo(t, "POST", ts.URL+"/flow_versions", `{"flow_id":"`+flow+`","definition":{"steps":[{"stepId":"a","operationId":"create_payout","requestBody":{"amount":1}}]}}`, "X-Test-Actor", who)
		return code, b
	}
	if code, body := save("ann:person", f.ID); code != 201 {
		t.Fatalf("a person saves: %d %s", code, body)
	}
	for _, flow := range []string{f.ID, "0b9c6c3e-5f0e-4a35-8a53-6a1c1d6f3f10"} {
		if code, body := save("ann:agent:bot", flow); code != 403 || strings.Contains(body, "flow") && !strings.Contains(body, "forbidden") {
			t.Errorf("an agent the table refuses saves for flow %s: %d %s, want the 403 of the table", flow, code, body)
		}
	}
}

// TestNoFlowIsNamedLikeAnID: a policy names a flow by its name and the judge reads its id, so no flow is named like an id (the twin of
// TestNoTableIsNamedLikeAnID): the Hook of flows refuses such a name at the create and at a rename.
func TestNoFlowIsNamedLikeAnID(t *testing.T) {
	t.Parallel()
	ts, _ := definitionApp(t)
	const shaped = "5b7c0f0e-3a0e-4f35-9d1a-0d6a3a4f9a11"
	code, _, body := hdo(t, "POST", ts.URL+"/flows", `{"name":"`+shaped+`"}`)
	refusedAt(t, code, body, "bad_name", "/name")
	var f struct{ ID string }
	code, _, body = hdo(t, "POST", ts.URL+"/flows", `{"name":"other"}`)
	if err := json.Unmarshal([]byte(body), &f); code != 201 || err != nil {
		t.Fatalf("flow: %d %s", code, body)
	}
	_, h, _ := hdo(t, "GET", ts.URL+"/flows/"+f.ID, "")
	code, _, body = hdo(t, "PATCH", ts.URL+"/flows/"+f.ID, `{"name":"`+shaped+`"}`, "If-Match", h.Get("ETag"), "Content-Type", "application/merge-patch+json")
	refusedAt(t, code, body, "bad_name", "/name")
}

// TestNoTableIsNamedLikeAnID: a value of the shape of an id is an id only, so a table is never named so: the Hook of decisions refuses such a
// name at the create and at a rename, and a reference of that shape finds the table of that id, never one of that name.
func TestNoTableIsNamedLikeAnID(t *testing.T) {
	t.Parallel()
	ts, save := definitionApp(t)
	const shaped = "5b7c0f0e-3a0e-4f35-9d1a-0d6a3a4f9a11"
	code, _, body := hdo(t, "POST", ts.URL+"/decisions", `{"name":"`+shaped+`"}`)
	refusedAt(t, code, body, "bad_name", "/name")
	var d struct{ ID string }
	code, _, body = hdo(t, "POST", ts.URL+"/decisions", `{"name":"limits"}`)
	if err := json.Unmarshal([]byte(body), &d); code != 201 || err != nil {
		t.Fatalf("decision: %d %s", code, body)
	}
	_, h, _ := hdo(t, "GET", ts.URL+"/decisions/"+d.ID, "")
	code, _, body = hdo(t, "PATCH", ts.URL+"/decisions/"+d.ID, `{"name":"`+shaped+`"}`, "If-Match", h.Get("ETag"), "Content-Type", "application/merge-patch+json")
	refusedAt(t, code, body, "bad_name", "/name")
	code, body = save(`{"steps":[{"stepId":"a","operationId":"evaluate_decision","parameters":{"id":"` + shaped + `"}}]}`)
	refusedAt(t, code, body, "unknown_decision", "/definition/steps/0/parameters/id")
}
