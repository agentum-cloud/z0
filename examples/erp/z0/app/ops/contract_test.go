// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package ops_test

import (
	"testing"
	"time"

	"github.com/agentum-cloud/z0/examples/erp/internal/erptest"
)

// TestCase12SignAndRenew: a contract over 50,000 is approved in person by a staff member who wrote none of it, after a legal review (a vote
// of a person who wrote none of it; the writer's vote does not count); a submitted contract is frozen and no value is negative. The flow
// ops-contract sends it to the e-signature service (the handler ops, at the owner's address) and waits; the service, and only it, signs the
// envelope, and the run signs the contract. Sixty days before it ends, the date flow ops-renew flags it for renewal.
func TestCase12SignAndRenew(t *testing.T) {
	t.Parallel()
	o := newWorld(t, true)
	ann := o.Person("ann")
	if c, out, _ := o.Do(ann, "POST", "/contracts", `{"customer_id":"`+o.customer+`","value":"-1.00","ends_at":"2030-01-01T00:00:00Z"}`); c != 422 || out["detail"] != "contracts_value_check" {
		t.Errorf("a negative contract: %d %v", c, out)
	}
	ends := time.Now().Add(1440*time.Hour + 90*time.Second).UTC().Format(time.RFC3339)
	k := o.Make(ann, "/contracts", `{"customer_id":"`+o.customer+`","value":"80000.00","ends_at":"`+ends+`"}`)
	path := "/contracts/" + k
	if c := o.Move(ann, path, "submit", ""); c != 200 {
		t.Fatalf("submit: %d", c)
	}
	if c, out := patch(o.World, ann, path, `{"value":"10.00"}`); !erptest.Refused(c, out, "contract-frozen") {
		t.Errorf("a submitted contract patched: %d %v", c, out)
	}
	if c, out := cited(o.World, ann, path, "approve", "", ""); !erptest.Refused(c, out, "four-eyes") {
		t.Errorf("its writer approves the contract: %d %v", c, out)
	}
	if c, out := cited(o.World, o.kim, path, "approve", "", ""); !erptest.Waits(c, out, "legal-review") {
		t.Errorf("a contract over 50,000 approved with no review: %d %v", c, out)
	}
	o.staffVote("kim", "lee", "ann")
	r := o.ask(o.kim, "approve_contract", k)
	o.vote(ann, r)
	if c, out := cited(o.World, o.kim, path, "approve", "", r); !erptest.Refused(c, out, "legal-review") {
		t.Errorf("a contract approved with the writer's vote alone: %d %v", c, out)
	}
	o.vote(o.lee, r)
	if c, out := cited(o.World, o.kim, path, "approve", "", r); c != 200 {
		t.Fatalf("approve after the review: %d %v", c, out)
	}
	run := o.RunOn(o.FlowID("ops-contract"), k)
	env := o.one(o.sam, "/signature_requests?contract_id="+k, "the envelope is sent", func(r map[string]any) bool { return r["status"] == "sent" })
	if m, n := o.parties.Held(env["id"].(string)); m.Party != "esign" || n != 1 || env["ref"] != "ESIGN-1" {
		t.Errorf("the service holds %v after %d posts; the envelope is %v", m, n, env)
	}
	if c, out := cited(o.World, o.sam, "/signature_requests/"+env["id"].(string), "sign", "", ""); !erptest.Refused(c, out, "default") {
		t.Errorf("staff sign the envelope: %d %v", c, out)
	}
	if c, out := attempt(o.World, o.sam, o.caller["gateway"], "/signature_requests/"+env["id"].(string), "sign"); !erptest.RefusedOrHidden(c, out, "default") {
		t.Errorf("the gateway signs the envelope: %d %v", c, out)
	}
	if c, out := cited(o.World, o.caller["esign"], "/signature_requests/"+env["id"].(string), "sign", "", ""); c != 200 {
		t.Fatalf("the service signs: %d %v", c, out)
	}
	if got := o.Ends(run); got != "completed" || o.Get(o.sam, path)["status"] != "signed" {
		t.Fatalf("the contract is not signed: %s", o.why(run))
	}
	if !waitFor(3*time.Minute, func() bool { return o.Get(o.sam, path)["renewal"] == "due" }) {
		t.Errorf("the contract was not flagged for renewal: %v", o.Runs(o.FlowID("ops-renew")))
	}
}
