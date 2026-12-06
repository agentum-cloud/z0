// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
)

// RefundRequest and Payout are the two resources of the refund flow of docs/flow-engine-draft.md §4.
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
func (RefundRequest) Moves() []Move {
	return []Move{MoveTo("approve", "status", "approved").From("new")}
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
	_, ts := memoryApp(t, []Interface{RefundRequest{}, Payout{}}, withOpenRules(), withOpenFlowRules(), asAnn)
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

// TestSaveRefusals: a save of a version refuses what draft §4 forbids, every fault with the JSON Pointer of its place.
func TestSaveRefusals(t *testing.T) {
	_, save := definitionApp(t)
	for name, c := range map[string]struct{ def, code, at string }{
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
		"an unknown decision":    {`{"steps":[{"stepId":"a","operationId":"evaluate_decision","parameters":{"id":"no-such-table"}}]}`, "unknown_decision", "/definition/steps/0/parameters/id"},
		"a Secret read":          {`{` + onCreate + `"steps":[{"stepId":"a","operationId":"create_payout","requestBody":{"amount":"$input.pin"}}]}`, "secret_field", "/definition/steps/0/requestBody/amount"},
		"a Secret written":       {`{"steps":[{"stepId":"a","operationId":"create_refund_request","requestBody":{"pin":"1234"}}]}`, "secret_field", "/definition/steps/0/requestBody/pin"},
		"a Strict field":         {`{"steps":[{"stepId":"a","operationId":"create_refund_request","requestBody":{"status":"approved"}}]}`, "strict_field", "/definition/steps/0/requestBody/status"},
		"a schedule":             {`{"trigger":{"schedule":{"every":"24h"}},"steps":[{"stepId":"a","delay":"1h"}]}`, "not_supported", "/definition/trigger/schedule"},
		"an at trigger":          {`{"trigger":{"at":{"resource":"invoice"}},"steps":[{"stepId":"a","delay":"1h"}]}`, "not_supported", "/definition/trigger/at"},
		"a duplicate stepId":     {`{"steps":[{"stepId":"a","delay":"1h"},{"stepId":"a","delay":"1h"}]}`, "duplicate_name", "/definition/steps/1/stepId"},
		"two actions":            {`{"steps":[{"stepId":"a","delay":"1h","wait":{}}]}`, "one_action", "/definition/steps/0"},
		"an unknown member":      {`{"steps":[{"stepId":"a","delay":"1h","sleep":1}]}`, "unknown_member", "/definition/steps/0/sleep"},
		"the option of a flow":   {`{"one_run_per_record":true,"steps":[{"stepId":"a","delay":"1h"}]}`, "unknown_member", "/definition/one_run_per_record"},
		"no step":                {`{"steps":[]}`, "schema", "/definition/steps"},
	} {
		t.Run(name, func(t *testing.T) {
			code, body := save(c.def)
			refusedAt(t, code, body, c.code, c.at)
		})
	}
}

// TestWaitSaveChecks: a wait is saved when its record is one of the app, its id a reference of an id's kind, its until reads fields of that
// record and no instant, and it ends within 90 days; each refusal has the pointer of its place.
func TestWaitSaveChecks(t *testing.T) {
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
		"a deadline":          {wait(`{` + rec + `,` + until + `,"deadline":"2027-01-01T00:00:00Z"}`), "not_supported", "/definition/steps/0/wait/deadline"},
		"a compensate":        {`{` + onCreate + `"steps":[{"stepId":"w","compensate":{"operationId":"get_refund_request"},"wait":{` + rec + `,` + until + `}}]}`, "no_compensate", "/definition/steps/0/compensate"},
		"a call and a member": {`{` + onCreate + `"steps":[{"stepId":"w","outputs":{},"wait":{` + rec + `,` + until + `}}]}`, "one_action", "/definition/steps/0/outputs"},
	} {
		t.Run(name, func(t *testing.T) {
			code, body := save(c.def)
			refusedAt(t, code, body, c.code, c.at)
		})
	}
}

// TestSaveKeepsTheRefundFlow: the flow of draft §4 is saved, with the type of its trigger written by the save and none a client sends.
func TestSaveKeepsTheRefundFlow(t *testing.T) {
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
	var w struct {
		TriggerType *string `json:"trigger_type"`
	}
	if err := json.Unmarshal([]byte(body), &w); code != 201 || err != nil || w.TriggerType != nil {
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
	_, h, again := hdo(t, "GET", ts.URL+"/flow_versions/"+v.ID, "")
	if !strings.Contains(again, d.ID) || strings.Contains(again, "refund-limit") {
		t.Errorf("after the rename the version reads %s", again)
	}
	if code, _, b := hdo(t, "POST", ts.URL+"/flow_versions/"+v.ID+"/activate", "", "If-Match", h.Get("ETag")); code != 200 {
		t.Errorf("activate: %d %s", code, b)
	}
}
