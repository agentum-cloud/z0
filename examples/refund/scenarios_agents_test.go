package refund_test

import (
	"strconv"
	"testing"
)

func strconvItoa(n int) string { return strconv.Itoa(n) }

// The scenarios of an agent that acts (docs/trial-flow/erp.md 18, 19, 20): what it may do is rows of data, and a flow that waits for a person acts for
// the agent that started it, never for more. Agents are the tokens bot and bot2; carol is a person.

// agentsRow lets an agent do the actions on a resource.
func agentsRow(actions string) string {
	return `{"key":"agents","then":{"effect":"allow"},"when":{"all":[{"field":"$request.kind","eq":"agent"},{"field":"$request.action","in":[` + actions + `]}]}}`
}

// TestScenario18AgentProposesPersonAccepts: an agent proposes a category and a priority for a ticket; the flow waits for a person's accept and then
// patches the ticket, once. The agent's own accept is refused. The flow acts for the agent that started it, so a row that says no ticket of a vip is
// written on an agent's behalf holds through the wait: the run is an incident and the vip ticket is as it was.
//
//testhygiene:serial os.Setenv: the environment is the process's
func TestScenario18AgentProposesPersonAccepts(t *testing.T) {
	w := newWorld(t)
	fid := w.start("triage", `{"trigger":{"type":"agent_task.propose"},"steps":[
	  {"stepId":"accepted","wait":{"record":{"resource":"agent_task","id":"$input.id"},"until":{"field":"status","eq":"accepted"},"timeout":"1h"}},
	  {"stepId":"apply","operationId":"patch_ticket","parameters":{"id":"$input.ticket_id"},"requestBody":{"category":"$input.proposal_category","priority":"$input.proposal_priority"}}]}`,
		"agent_task", "ticket")
	w.put("agent_task", tableJSON(peopleRow+","+flowAll(fid)+","+agentsRow(`"create","get","list","patch","propose"`)))
	w.put("ticket", tableJSON(peopleRow+","+flowAll(fid)+","+agentsRow(`"get","list"`)+`,{"key":"vip-not-on-an-agents-behalf","then":{"effect":"deny"},"when":{"all":[`+
		`{"field":"$request.action","eq":"patch"},{"field":"customer_tier","eq":"vip"},{"field":"$actor.via","has":"bot"}]}}`))
	plain := w.make("clerk", "/tickets", `{"customer_tier":"standard","channel":"mail"}`)
	vip := w.make("clerk", "/tickets", `{"customer_tier":"vip","channel":"mail"}`)
	propose := func(ticket string) string {
		task := w.make("bot", "/agent_tasks", `{"ticket_id":"`+ticket+`","proposal_category":"billing","proposal_priority":"p2","confidence":70}`)
		if c := w.move("bot", "/agent_tasks/"+task, "propose"); c != 200 {
			t.Fatalf("propose: %d", c)
		}
		return task
	}

	task := propose(plain)
	run := w.runOn(fid, task)
	w.eventually("the wait is made", func() bool { return w.waitStatus(run) == "waiting" })
	if c := w.move("bot", "/agent_tasks/"+task, "accept"); c != 403 {
		t.Errorf("the agent accepts its own proposal: %d", c)
	}
	if tk := w.get("admin", "/tickets/"+plain); tk["category"] != nil || w.status("/agent_tasks/"+task) != "proposed" {
		t.Fatalf("before the accept: %v", tk)
	}
	if c := w.move("carol", "/agent_tasks/"+task, "accept"); c != 200 {
		t.Fatalf("the person accepts: %d", c)
	}
	if got := w.ends(run); got != "done" {
		t.Fatalf("the run is %s: %v", got, w.steps(run))
	}
	if tk := w.get("admin", "/tickets/"+plain); tk["category"] != "billing" || tk["priority"] != "p2" || tk["version"] != float64(2) || tk["updated_by"] != fid {
		t.Errorf("the ticket: %v", tk)
	}

	vtask := propose(vip)
	vrun := w.runOn(fid, vtask)
	w.eventually("the second wait is made", func() bool { return w.waitStatus(vrun) == "waiting" })
	if c := w.move("carol", "/agent_tasks/"+vtask, "accept"); c != 200 {
		t.Fatalf("the person accepts: %d", c)
	}
	if got := w.ends(vrun); got != "incident" || code(w.steps(vrun)["apply"]) != "not_allowed" {
		t.Errorf("the vip run is %s: %v", got, w.steps(vrun))
	}
	if tk := w.get("admin", "/tickets/"+vip); tk["category"] != nil || tk["version"] != float64(1) {
		t.Errorf("the vip ticket was written: %v", tk)
	}
}

// TestScenario19AgentPaysWithinItsEnvelope: an agent pays a known vendor up to its envelope, by a row; beyond it, or a new vendor, is refused and it
// proposes; the flow waits for a person, then pays once, or at the deadline the run is an incident and nothing is paid.
//
//testhygiene:serial os.Setenv: the environment is the process's
func TestScenario19AgentPaysWithinItsEnvelope(t *testing.T) {
	w := newWorld(t)
	fid := w.start("pay-proposals", `{"trigger":{"type":"payment_proposal.create"},"steps":[
	  {"stepId":"approval","wait":{"record":{"resource":"payment_proposal","id":"$input.id"},"until":{"field":"status","eq":"approved"},"timeout":"3s"}},
	  {"stepId":"pay","operationId":"create_payment","requestBody":{"vendor":"$input.vendor","amount":"$input.amount","payment_proposal_id":"$input.id"}}]}`, "payment_proposal")
	w.put("payment_proposal", tableJSON(peopleRow+","+flowAll(fid)+","+agentsRow(`"create","get","list"`)))
	w.put("payment", tableJSON(peopleRow+`,{"key":"agent-within-envelope","then":{"effect":"allow"},"when":{"all":[{"field":"$request.kind","eq":"agent"},{"field":"$request.action","eq":"create"},`+
		`{"field":"amount","lte":1000},{"field":"$input.agent_payments_24h","lt":3},{"field":"$input.paid_before","gte":1}]}},`+
		`{"key":"flow-pays-approved","then":{"effect":"allow"},"when":{"all":[{"field":"$actor.id","eq":"`+fid+`"},{"field":"$request.action","eq":"create"},{"field":"$input.approved","gte":1}]}}`,
		`{"name":"paid_before","value":{"count":{"resource":"payment","where":{"field":"vendor","eq":{"ref":"$record.vendor"}}}}}`,
		`{"name":"agent_payments_24h","value":{"count":{"resource":"payment","where":{"all":[{"field":"created_by","eq":{"ref":"$actor.id"}},{"field":"created_at","gte":{"now":"-24h"}}]}}}}`,
		`{"name":"approved","value":{"count":{"resource":"payment_proposal","where":{"all":[{"field":"id","eq":{"ref":"$record.payment_proposal_id"}},{"field":"status","eq":"approved"}]}}}}`))

	w.make("carol", "/payments", `{"vendor":"acme","amount":200}`) // a person paid acme before
	pay := func(tok, vendor string, amount int) int {
		c, _, _ := w.do(tok, "POST", "/payments", `{"vendor":"`+vendor+`","amount":`+strconvItoa(amount)+`}`)
		return c
	}
	if c := pay("bot", "acme", 500); c != 201 {
		t.Fatalf("within the envelope: %d", c)
	}
	if c := pay("bot", "acme", 5000); c != 403 {
		t.Errorf("over the envelope: %d", c)
	}
	if c := pay("bot", "newco", 100); c != 403 {
		t.Errorf("a vendor nobody paid before: %d", c)
	}
	paid := w.make("bot", "/payment_proposals", `{"vendor":"acme","amount":5000}`)
	lapsed := w.make("bot", "/payment_proposals", `{"vendor":"newco","amount":7000}`)
	if c := w.move("bot", "/payment_proposals/"+paid, "approve"); c != 403 {
		t.Errorf("the agent approves its own proposal: %d", c)
	}
	if c := w.move("carol", "/payment_proposals/"+paid, "approve"); c != 200 {
		t.Fatalf("the person approves: %d", c)
	}
	run1, run2 := w.runOn(fid, paid), w.runOn(fid, lapsed)
	if got := w.ends(run1); got != "done" {
		t.Fatalf("the approved run is %s: %v", got, w.steps(run1))
	}
	if got := w.ends(run2); got != "incident" || code(w.steps(run2)["approval"]) != "wait_timeout" || w.steps(run2)["pay"] != nil {
		t.Errorf("the lapsed run is %s: %v", got, w.steps(run2))
	}
	byProposal := map[any]int{}
	for _, p := range w.items("admin", "/payments") {
		byProposal[p["payment_proposal_id"]]++
	}
	if byProposal[paid] != 1 || byProposal[lapsed] != 0 || len(w.items("admin", "/payments")) != 3 { // the person's, the agent's, the flow's
		t.Errorf("the payments by proposal: %v", byProposal)
	}
}

// TestScenario20OutreachByMode: what an agent may send is the mode in its profile, a record a person edits: plan drafts only, ask leaves the send to a
// person, auto sends up to a cap; and a flow tells the sponsor of each draft an agent made.
//
//testhygiene:serial os.Setenv: the environment is the process's
func TestScenario20OutreachByMode(t *testing.T) {
	w := newWorld(t)
	fid := w.start("outreach", `{"trigger":{"type":"outbound_message.create","criteria":{"field":"$input.created_kind","eq":"agent"}},"steps":[
	  {"stepId":"tell","operationId":"create_notification","requestBody":{"outbound_message_id":"$input.id","text":"a draft by an agent"}}]}`, "notification")
	w.put("outbound_message", tableJSON(peopleRow+","+flowAll(fid)+","+agentsRow(`"create","get","list"`)+`,{"key":"agent-sends-in-auto","then":{"effect":"allow"},"when":{"all":[`+
		`{"field":"$request.kind","eq":"agent"},{"field":"$request.action","eq":"send"},{"field":"$input.auto","gte":1},{"field":"$input.sent","lt":3}]}}`, // the cap counts the draft a person sent that the agent made
		`{"name":"auto","value":{"count":{"resource":"agent_profile","where":{"all":[{"field":"principal","eq":{"ref":"$actor.id"}},{"field":"mode","eq":"auto"}]}}}}`,
		`{"name":"sent","value":{"count":{"resource":"outbound_message","where":{"all":[{"field":"created_by","eq":{"ref":"$actor.id"}},{"field":"status","eq":"sent"}]}}}}`))
	profile := w.make("admin", "/agent_profiles", `{"principal":"bot","mode":"plan"}`)
	draft := func() string { return w.make("bot", "/outbound_messages", `{"recipient":"lead@example.com"}`) }
	mode := func(m string) {
		if c := w.patch("admin", "/agent_profiles/"+profile, `{"mode":"`+m+`"}`); c != 200 {
			t.Fatalf("mode %s: %d", m, c)
		}
	}

	d1 := draft()
	if c := w.move("bot", "/outbound_messages/"+d1, "send"); c != 403 {
		t.Errorf("plan: the agent sends: %d", c)
	}
	mode("ask")
	if c := w.move("bot", "/outbound_messages/"+d1, "send"); c != 403 {
		t.Errorf("ask: the agent sends: %d", c)
	}
	if c := w.move("carol", "/outbound_messages/"+d1, "send"); c != 200 {
		t.Errorf("ask: the person sends: %d", c)
	}
	mode("auto")
	for i, want := range []int{200, 200, 403} {
		if c := w.move("bot", "/outbound_messages/"+draft(), "send"); c != want {
			t.Errorf("auto: send %d: %d, want %d", i+1, c, want)
		}
	}
	w.make("carol", "/outbound_messages", `{"recipient":"other@example.com"}`) // a person's draft is no agent's: no notice
	w.eventually("a notice for each of the agent's drafts", func() bool { return len(w.items("admin", "/notifications")) == 4 })
	if len(w.runs(fid)) != 4 {
		t.Errorf("%d runs for 4 drafts of the agent", len(w.runs(fid)))
	}
}
