package refund_test

import (
	"strings"
	"testing"
)

// The trial scenarios of docs/trial-flow/erp.md that 15.8 can run, one test each: the flow as data, the rows that bound it, and what a person sees.
// Where erp.md chains flows through a person's move, one run waits (`wait`); where it made a refusal by state an incident, the step lists the code in
// `expect`; where a duration is days, the test says seconds.

// flowAll lets the flow do everything to a resource: the row of a flow whose rights are the whole of its resource.
func flowAll(fid string) string {
	return `{"key":"flow","then":{"effect":"allow"},"when":{"field":"$actor.id","eq":"` + fid + `"}}`
}

// letFlow gives the flow every right on the resources, and persons theirs (the first table of each).
func (w *world) letFlow(fid string, resources ...string) {
	w.t.Helper()
	for _, r := range resources {
		w.put(r, tableJSON(peopleRow+","+flowAll(fid)))
	}
}

// start makes the flow of the definition, lets it act on the resources and puts it in force; it answers the id of the flow.
func (w *world) start(name, def string, resources ...string) string {
	w.t.Helper()
	fid, vid := w.flow(name, def)
	w.letFlow(fid, resources...)
	w.activate(vid)
	return fid
}

// valueTable makes a decision of the name with a table that computes values from the inputs a caller gives.
func (w *world) valueTable(name, table string) {
	w.t.Helper()
	d := w.make("admin", "/decisions", `{"name":"`+name+`"}`)
	v := w.make("admin", "/decision_versions", `{"decision_id":"`+d+`","table":`+table+`}`)
	if c := w.activateOn("decisions", d, v); c != 200 {
		w.t.Fatalf("activate the table %s: %d", name, c)
	}
}

// letFlowEvaluate lets the flows read and evaluate the decisions: a row added to the table of `decision`, beside the owner's.
func (w *world) letFlowEvaluate(fids ...string) {
	w.t.Helper()
	ids := `"` + strings.Join(fids, `","`) + `"`
	w.put("decision", tableJSON(`{"key":"owners","then":{"effect":"allow"},"when":{"all":[{"field":"$request.action","in":["get","list","create","update","patch","delete","restore","evaluate","activate"]},{"field":"$actor.id","in":["admin"]}]}},`+
		`{"key":"keep-the-permission-tables","then":{"effect":"deny"},"when":{"all":[{"field":"$request.action","eq":"delete"},{"field":"resource","ne":null}]}},`+
		`{"key":"flows-evaluate","then":{"effect":"allow"},"when":{"all":[{"field":"$actor.id","in":[`+ids+`]},{"field":"$request.action","in":["get","evaluate"]}]}}`))
}

// status is the status of a record as admin.
func (w *world) status(path string) any { return w.get("admin", path)["status"] }

// TestScenario2PurchaseOrderAndMatch: an approved requisition makes its purchase order once, by a flow; the vendor's bill is approved only for what
// was received, a row that sums the receipts of the order (the three-way match, by totals).
//
//testhygiene:serial os.Setenv: the environment is the process's
func TestScenario2PurchaseOrderAndMatch(t *testing.T) {
	w := newWorld(t)
	fid := w.start("po", `{"trigger":{"type":"requisition.approve"},"steps":[{"stepId":"po","operationId":"create_purchase_order","requestBody":{"requisition_id":"$input.id","amount":"$input.amount"}}]}`,
		"requisition", "purchase_order")
	w.put("vendor_bill", tableJSON(`{"key":"basic","then":{"effect":"allow"},"when":{"all":[{"field":"$request.kind","eq":"person"},{"field":"$request.action","in":["create","get","list","patch"]}]}},`+
		`{"key":"approve-matched","then":{"effect":"allow"},"when":{"all":[{"field":"$request.action","eq":"approve"},{"field":"amount","lte":{"ref":"$input.received"}}]}}`,
		`{"name":"received","value":{"sum":{"resource":"receipt","field":"amount","where":{"field":"purchase_order_id","eq":{"ref":"$record.purchase_order_id"}}}}}`))
	req := w.make("clerk", "/requisitions", `{"vendor":"acme","amount":100}`)
	if c := w.move("manager", "/requisitions/"+req, "approve"); c != 200 {
		t.Fatalf("approve the requisition: %d", c)
	}
	run := w.theRun(fid, 1)
	if got := w.ends(run); got != "done" {
		t.Fatalf("the run is %s: %v", got, w.steps(run))
	}
	pos := w.items("admin", "/purchase_orders")
	if len(pos) != 1 || pos[0]["requisition_id"] != req || pos[0]["amount"] != float64(100) || pos[0]["created_by"] != fid {
		t.Fatalf("the orders: %v", pos)
	}
	po := pos[0]["id"].(string)
	bill := w.make("clerk", "/vendor_bills", `{"purchase_order_id":"`+po+`","amount":100}`)
	if c := w.move("manager", "/vendor_bills/"+bill, "approve"); c != 403 {
		t.Errorf("a bill of goods not received: %d", c)
	}
	w.make("clerk", "/receipts", `{"purchase_order_id":"`+po+`","amount":60}`)
	if c := w.move("manager", "/vendor_bills/"+bill, "approve"); c != 403 {
		t.Errorf("a bill of 100 for 60 received: %d", c)
	}
	w.make("clerk", "/receipts", `{"purchase_order_id":"`+po+`","amount":40}`)
	if c := w.move("manager", "/vendor_bills/"+bill, "approve"); c != 200 {
		t.Errorf("a bill of 100 for 100 received: %d", c)
	}
}

// TestScenario13AccessThatExpires: an approved access request gives a membership, and the same run revokes it after the time; a revoke by hand
// meanwhile is not an incident: the step lists action_refused, so the run is done. The hand revoke waits for the delay step of the run to be made,
// and the delay is longer than a loaded gate needs to get there, so it always lands inside the time.
//
//testhygiene:serial os.Setenv: the environment is the process's
func TestScenario13AccessThatExpires(t *testing.T) {
	w := newWorld(t)
	fid := w.start("access", `{"trigger":{"type":"access_request.approve"},"steps":[
	  {"stepId":"grant","operationId":"create_membership","requestBody":{"team":"$input.team","member":"$input.member"},"outputs":{"mid":"$response.body#/id"}},
	  {"stepId":"term","delay":"4s"},
	  {"stepId":"revoke","operationId":"revoke_membership","parameters":{"id":"$steps.grant.mid"},"expect":["action_refused"]}]}`, "access_request", "membership")
	one := w.make("clerk", "/access_requests", `{"team":"ops","member":"ann"}`)
	if c := w.move("manager", "/access_requests/"+one, "approve"); c != 200 {
		t.Fatalf("approve: %d", c)
	}
	run1 := w.theRun(fid, 1)
	w.eventually("the membership is made", func() bool { return len(w.items("admin", "/memberships")) == 1 })
	if s := w.items("admin", "/memberships")[0]["status"]; s != "active" {
		t.Fatalf("the membership before the end of the time: %v", s)
	}
	if got := w.ends(run1); got != "done" || w.items("admin", "/memberships")[0]["status"] != "revoked" || w.steps(run1)["revoke"]["status"] != "completed" {
		t.Fatalf("the first run is %s: %v", got, w.steps(run1))
	}
	two := w.make("clerk", "/access_requests", `{"team":"ops","member":"bob"}`)
	if c := w.move("manager", "/access_requests/"+two, "approve"); c != 200 {
		t.Fatalf("approve: %d", c)
	}
	run2 := w.theRun(fid, 2)
	w.eventually("the second membership is made", func() bool { return len(w.items("admin", "/memberships")) == 2 })
	w.eventually("the second run is in its delay", func() bool { return w.steps(run2)["term"]["status"] == "active" })
	for _, m := range w.items("admin", "/memberships") {
		if m["member"] == "bob" {
			if c := w.move("carol", "/memberships/"+m["id"].(string), "revoke"); c != 200 {
				t.Fatalf("revoke by hand: %d", c)
			}
		}
	}
	got := w.ends(run2)
	st := w.steps(run2)["revoke"]
	if got != "done" || st["status"] != "failed" || code(st) != "action_refused" {
		t.Errorf("the second run is %s: the revoke is %v", got, st)
	}
}

// TestScenario16RequireASecondFactor: a group that needs a second factor is data: a row denies a create to a member of the group whose login has no
// mfa, and a member that is removed is free again. No flow: a row and a record.
//
//testhygiene:serial os.Setenv: the environment is the process's
func TestScenario16RequireASecondFactor(t *testing.T) {
	w := newWorld(t)
	w.put("vault_entry", tableJSON(peopleRow+`,{"key":"mfa-group","then":{"effect":"deny"},"when":{"all":[{"field":"$request.action","eq":"create"},`+
		`{"field":"$input.in_mfa_group","gte":1},{"field":"$request.amr","lacks":"mfa"}]}}`,
		`{"name":"in_mfa_group","value":{"count":{"resource":"group_member","where":{"all":[{"field":"member","eq":{"ref":"$actor.id"}},{"field":"team","eq":"mfa-required"}]}}}}`))
	create := func(tok string) int {
		code, _, _ := w.do(tok, "POST", "/vault_entries", `{"note":"x"}`)
		return code
	}
	if c := create("ann-pwd"); c != 201 {
		t.Fatalf("outside the group, by password: %d", c)
	}
	gm := w.make("admin", "/group_members", `{"member":"ann","team":"mfa-required"}`)
	if c, d := create("ann-pwd"), create("ann-mfa"); c != 401 || d != 201 { // 401: the step-up of RFC 9470, a login that proves more is asked
		t.Errorf("in the group: by password %d, with a second factor %d", c, d)
	}
	if c, _, _ := w.do("admin", "DELETE", "/group_members/"+gm, "", "If-Match", w.etag("admin", "/group_members/"+gm)); c != 204 && c != 200 {
		t.Fatalf("remove from the group: %d", c)
	}
	if c := create("ann-pwd"); c != 201 {
		t.Errorf("after the removal: %d", c)
	}
}

// etag is the version of a record as the token tok.
func (w *world) etag(tok, path string) string {
	_, _, h := w.do(tok, "GET", path, "")
	return h.Get("ETag")
}
