// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package ops_test

import (
	"context"
	"strconv"
	"testing"

	"github.com/agentum-cloud/z0/examples/erp/erptest"
)

// quote is a draft quote of the customer at the discount, with one line of 2 of the product, as tok writes it.
func (o *world) quote(tok string, discount int, product string) string {
	o.T.Helper()
	q := o.Make(tok, "/quotes", `{"customer_id":"`+o.customer+`","discount_pct":`+strconv.Itoa(discount)+`}`)
	o.Make(tok, "/quote_lines", `{"quote_id":"`+q+`","product_id":"`+product+`","qty":2}`)
	return q
}

// assist widens erp-assistant's allowed scopes by scopes, as the owner through the API under a row the world adds (agents' assist: a static
// client is first-install data, so a module added after it reaches the client as an admin's patch).
func (o *world) assist(scopes string) {
	o.T.Helper()
	var id, had string
	if err := o.Pool.QueryRow(context.Background(), `SELECT id::text, allowed_scopes FROM oauth_clients WHERE client_id = $1`, erptest.AssistantClient).Scan(&id, &had); err != nil {
		o.T.Fatal(err)
	}
	o.AddRows("oauth_client", `{"key":"world-owner-widens","when":{"all":[{"field":"$actor.id","eq":"`+o.OwnerID()+`"},{"field":"$request.action","in":["get","patch"]}]},"then":{"effect":"allow"}}`)
	if c := o.Patch(o.Owner(), "/oauth_clients/"+id, `{"allowed_scopes":"`+had+" "+scopes+`"}`); c != 200 {
		o.T.Fatalf("the owner widens erp-assistant: %d", c)
	}
}

// TestCase01QuoteFourEyes: a quote's discount decides its approval. Up to 10% the flow ops-quote approves it on submit; over 10% a staff
// member who wrote none of it approves it in person, citing an approval request with a vote of a person who wrote none of it; over 20% with
// two such votes. The writer's approve is refused (four-eyes), a writer's vote does not count, and an agent (a staff person's assistant)
// casts none (core). The agent's revision after the request moves the quote's version, so the request no longer stands for it (core's
// approval is bound to the version).
// The price of a line is the catalogue's, and a quote past its draft is frozen, its lines too. Each refusal names its row.
func TestCase01QuoteFourEyes(t *testing.T) {
	t.Parallel()
	o := newWorld(t, false)
	p := o.product("P1", "100.00")

	low := o.quote(o.sam, 5, p)
	if c := o.Move(o.sam, "/quotes/"+low, "submit", ""); c != 200 {
		t.Fatalf("submit the 5%% quote: %d", c)
	}
	if run := o.RunOn(o.FlowID("ops-quote"), low); o.Ends(run) != "completed" || o.Get(o.sam, "/quotes/"+low)["status"] != "approved" {
		t.Fatalf("the 5%% quote is not approved by the flow: %s", o.why(run))
	}
	if c, out, _ := o.Do(o.sam, "POST", "/quote_lines", `{"quote_id":"`+low+`","product_id":"`+p+`","qty":1,"unit_price":"1.00"}`); c != 400 {
		t.Errorf("a line names its own price: %d %v", c, out)
	}
	if l := o.Items(o.sam, "/quote_lines?quote_id="+low); len(l) != 1 || l[0]["unit_price"] != "100.00" {
		t.Errorf("the line's price is not the catalogue's: %v", l)
	}

	o.staffVote("sam", "kim", "lee", "max", "ann")
	mid := o.quote(o.sam, 15, p)
	if c := o.Move(o.sam, "/quotes/"+mid, "submit", ""); c != 200 {
		t.Fatalf("submit the 15%% quote: %d", c)
	}
	if run := o.RunOn(o.FlowID("ops-quote"), mid); o.Ends(run) != "completed" || o.Get(o.sam, "/quotes/"+mid)["status"] != "submitted" {
		t.Fatalf("the flow approved a 15%% quote: %s", o.why(run))
	}
	if c, out := cited(o.World, o.kim, "/quotes/"+mid, "approve", "", ""); !erptest.Waits(c, out, "discount-over-10") {
		t.Errorf("a 15%% quote approved with no vote: %d %v", c, out)
	}
	r := o.ask(o.kim, "approve_quote", mid)
	o.vote(o.lee, r)
	if c, out := cited(o.World, o.kim, "/quotes/"+mid, "approve", "", r); c != 200 {
		t.Errorf("a 15%% quote approved with a second person's vote: %d %v", c, out)
	}

	ann := o.Person("ann")
	// the agent is bob's assistant (erp-assistant, kind agent, Via the client), bob being staff outside the vote set
	const agentScopes = "quotes:read quotes:patch quotes:revise quotes:submit quotes:approve approvals:create"
	o.assist(agentScopes + " approval_requests:create")
	agent := o.Consent("bob", agentScopes)
	q := o.quote(ann, 25, p)
	if c := o.Move(ann, "/quotes/"+q, "submit", ""); c != 200 {
		t.Fatalf("submit the 25%% quote: %d", c)
	}
	if c, out := cited(o.World, ann, "/quotes/"+q, "approve", "", ""); !erptest.Refused(c, out, "four-eyes") || out["approvable"] != nil {
		t.Errorf("its writer approves the quote: %d %v", c, out)
	}
	if c, out := cited(o.World, o.kim, "/quotes/"+q, "approve", "", ""); !erptest.Waits(c, out, "discount-over-20") {
		t.Errorf("a 25%% quote approved with no vote: %d %v", c, out)
	}
	r = o.ask(o.kim, "approve_quote", q)
	o.vote(ann, r) // the writer's vote does not count
	o.vote(o.lee, r)
	if c, out := cited(o.World, o.kim, "/quotes/"+q, "approve", "", r); !erptest.Refused(c, out, "discount-over-20") {
		t.Errorf("a 25%% quote approved with one vote and the writer's: %d %v", c, out)
	}
	// the agent takes the quote back and raises the discount after the request was asked
	if c := o.Move(agent, "/quotes/"+q, "revise", ""); c != 200 {
		t.Fatalf("the agent revises: %d", c)
	}
	if c := o.Patch(agent, "/quotes/"+q, `{"discount_pct":30}`); c != 200 {
		t.Fatalf("the agent raises the discount: %d", c)
	}
	if c := o.Move(agent, "/quotes/"+q, "submit", ""); c != 200 {
		t.Fatalf("the agent submits again: %d", c)
	}
	o.vote(o.max, r)
	if c, out := cited(o.World, o.kim, "/quotes/"+q, "approve", "", r); c != 409 || out["code"] != "approval_refused" {
		t.Errorf("a request asked before the agent's edit cited after it: %d %v", c, out)
	}
	if c, out := cited(o.World, agent, "/quotes/"+q, "approve", "", ""); !erptest.Refused(c, out, "four-eyes") {
		t.Errorf("the agent approves: %d %v", c, out)
	}
	r = o.ask(o.kim, "approve_quote", q)
	// an agent casts no vote at all (core's approvals table: a vote is a person's)
	if c, out, _ := o.Do(agent, "POST", "/approvals", `{"approval_request_id":"`+r+`","verdict":"approve"}`); !erptest.Refused(c, out, "approve-person-only") {
		t.Errorf("the agent votes: %d %v", c, out)
	}
	o.vote(ann, r) // ann wrote the quote: their vote does not count
	o.vote(o.lee, r)
	if c, out := cited(o.World, o.kim, "/quotes/"+q, "approve", "", r); !erptest.Refused(c, out, "discount-over-20") {
		t.Errorf("a 30%% quote approved with one vote and the writer's: %d %v", c, out)
	}
	o.vote(o.max, r)
	if c, out := cited(o.World, o.kim, "/quotes/"+q, "approve", "", r); c != 200 {
		t.Fatalf("a 30%% quote approved with two votes: %d %v", c, out)
	}
	if c, out := patch(o.World, ann, "/quotes/"+q, `{"discount_pct":50}`); !erptest.Refused(c, out, "quote-frozen") {
		t.Errorf("an approved quote patched: %d %v", c, out)
	}
	if c, out, _ := o.Do(ann, "POST", "/quote_lines", `{"quote_id":"`+q+`","product_id":"`+p+`","qty":100}`); !erptest.Refused(c, out, "sent-quote-lines-kept") {
		t.Errorf("a line added to an approved quote: %d %v", c, out)
	}
	if got := o.Get(o.sam, "/quotes/"+q); got["discount_pct"] != float64(30) || got["status"] != "approved" {
		t.Errorf("the approved quote is %v", got)
	}
	// an assistant of a staff person who wrote none of the quote and cast no vote (kim's) approves nothing, even citing its own request
	// with two persons' votes: staff-approves asks a person with no Via, so no row allows it (default)
	kimsAgent := o.Consent("kim", "quotes:read quotes:approve approval_requests:create")
	q2 := o.quote(ann, 25, p)
	if c := o.Move(ann, "/quotes/"+q2, "submit", ""); c != 200 {
		t.Fatalf("submit the second 25%% quote: %d", c)
	}
	r = o.ask(kimsAgent, "approve_quote", q2)
	o.vote(o.lee, r)
	o.vote(o.max, r)
	if c, out := cited(o.World, kimsAgent, "/quotes/"+q2, "approve", "", r); !erptest.Refused(c, out, "default") {
		t.Errorf("kim's assistant approves a quote with two votes: %d %v", c, out)
	}
	if c := o.Patch(o.sam, "/products/"+p, `{"active":false}`); c != 200 {
		t.Fatalf("deactivate the product: %d", c)
	}
	draft := o.Make(o.sam, "/quotes", `{"customer_id":"`+o.customer+`"}`)
	if c, out, _ := o.Do(o.sam, "POST", "/quote_lines", `{"quote_id":"`+draft+`","product_id":"`+p+`","qty":1}`); !erptest.Refused(c, out, "product-inactive") {
		t.Errorf("a quote line of an inactive product: %d %v", c, out)
	}
}

// TestCase01AutoApproveBound: the flow approves a quote only up to 10% by the rows (auto-approve and discount-over-10 read the stored
// discount), not only by its step's when. With the when taken out of a version of ops-quote put in force, the run's approve of a 15% quote is
// refused (an incident, not_allowed: a step keeps the code, not the row) and the quote stays submitted.
func TestCase01AutoApproveBound(t *testing.T) {
	t.Parallel()
	o := newWorld(t, false)
	p := o.product("P1", "100.00")
	fid := o.FlowID("ops-quote")
	o.Activate(o.Make(o.Owner(), "/flow_versions", `{"flow_id":"`+fid+`","definition":{"trigger":{"type":"quote.submit"},"steps":[
		{"stepId":"approve","operationId":"approve_quote","parameters":{"id":"$input.id"}}]}}`))
	q := o.quote(o.sam, 15, p)
	if c := o.Move(o.sam, "/quotes/"+q, "submit", ""); c != 200 {
		t.Fatalf("submit the 15%% quote: %d", c)
	}
	if run := o.RunOn(fid, q); o.Ends(run) != "incident" || erptest.Code(o.Steps(run)["approve"]) != "not_allowed" {
		t.Errorf("the flow's approve of a 15%% quote: %s", o.why(run))
	}
	if s := o.Get(o.sam, "/quotes/"+q)["status"]; s != "submitted" {
		t.Errorf("the 15%% quote is %v", s)
	}
}
