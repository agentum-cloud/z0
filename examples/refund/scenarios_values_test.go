package refund_test

import (
	"strconv"
	"testing"
	"time"
)

// The scenarios that ask a table of values (docs/trial-flow/erp.md 1, 3, 10, 11): the step names the table, gives it the inputs from the record
// that started the run, and keeps the output it asks for.

// startEval is start for a flow that asks tables: the flow may also read and evaluate the decisions.
func (w *world) startEval(name, def string, resources ...string) string {
	w.t.Helper()
	fid, vid := w.flow(name, def)
	w.letFlow(fid, resources...)
	w.letFlowEvaluate(fid)
	w.activate(vid)
	return fid
}

// runOn is the run of the flow that the record started.
func (w *world) runOn(fid, record string) string {
	w.t.Helper()
	var id string
	w.eventually("the run of the record", func() bool {
		for _, r := range w.runs(fid) {
			if r["record_id"] == record {
				id, _ = r["id"].(string)
				return true
			}
		}
		return false
	})
	return id
}

// TestScenario1DiscountApproval: the table says the level a discount needs; a quote of level 0 is approved by the flow, one of a higher level waits
// in the same run for that many other persons to approve it (a row counts their approvals) and then for a person's approve.
//
//testhygiene:serial os.Setenv: the environment is the process's
func TestScenario1DiscountApproval(t *testing.T) {
	w := newWorld(t)
	// the outputs of a table are text to a flow: the level is "0", "1" or "2", and a row asks for as many approvals as its level says
	w.valueTable("discount-level", `{"hit":"FIRST","inputs":[{"name":"discount","type":"decimal"}],"outputs":[{"name":"level","type":"string"}],"default":{"level":"0"},"rows":[
	  {"key":"over20","when":{"field":"$input.discount","gt":20},"then":{"level":"2"}},{"key":"over10","when":{"field":"$input.discount","gt":10},"then":{"level":"1"}}]}`)
	fid, vid := w.flow("quotes", `{"trigger":{"type":"quote.submit"},"steps":[
	  {"stepId":"lvl","operationId":"evaluate_decision","parameters":{"id":"discount-level"},"requestBody":{"inputs":{"discount":"$input.discount_pct"}},"outputs":{"level":"$response.body#/outputs/level"}},
	  {"stepId":"auto","when":{"field":"$steps.lvl.level","eq":"0"},"operationId":"approve_quote","parameters":{"id":"$input.id"}},
	  {"stepId":"ask","when":{"field":"$steps.lvl.level","ne":"0"},"operationId":"patch_quote","parameters":{"id":"$input.id"},"requestBody":{"approval_level":"$steps.lvl.level"}},
	  {"stepId":"approved","when":{"field":"$steps.lvl.level","ne":"0"},"wait":{"record":{"resource":"quote","id":"$input.id"},"until":{"field":"status","eq":"approved"},"timeout":"1h"}}]}`)
	w.letFlowEvaluate(fid)
	enough := func(level string, n int) string {
		return `{"key":"approve-` + level + `","then":{"effect":"allow"},"when":{"all":[{"field":"$request.action","eq":"approve"},{"field":"approval_level","eq":"` + level + `"},{"field":"$input.approvals","gte":` + strconv.Itoa(n) + `}]}},`
	}
	w.put("quote", tableJSON(`{"key":"basic","then":{"effect":"allow"},"when":{"all":[{"field":"$request.kind","eq":"person"},{"field":"$request.action","in":["create","get","list","patch","submit"]}]}},`+
		`{"key":"flow-edits","then":{"effect":"allow"},"when":{"all":[{"field":"$actor.id","eq":"`+fid+`"},{"field":"$request.action","in":["get","list","patch"]}]}},`+
		enough("0", 0)+enough("1", 1)+enough("2", 2)+
		`{"key":"no-self-approve","then":{"effect":"deny"},"when":{"all":[{"field":"$request.action","eq":"approve"},{"field":"created_by","eq":{"ref":"$actor.id"}}]}}`,
		`{"name":"approvals","value":{"count":{"resource":"quote_approval","where":{"field":"quote_id","eq":{"ref":"$record.id"}}}}}`))
	w.activate(vid)

	small := w.make("clerk", "/quotes", `{"discount_pct":5,"total":1000}`)
	if c := w.move("clerk", "/quotes/"+small, "submit"); c != 200 {
		t.Fatalf("submit: %d", c)
	}
	run1 := w.runOn(fid, small)
	if got := w.ends(run1); got != "done" || w.status("/quotes/"+small) != "approved" {
		t.Fatalf("a quote of level 0: the run is %s, the quote %v: %v", got, w.status("/quotes/"+small), w.steps(run1))
	}
	if st := w.steps(run1); st["auto"]["status"] != "completed" || st["ask"]["status"] != "skipped" {
		t.Errorf("the steps: %v", st)
	}

	big := w.make("clerk", "/quotes", `{"discount_pct":25,"total":9000}`)
	if c := w.move("clerk", "/quotes/"+big, "submit"); c != 200 {
		t.Fatalf("submit: %d", c)
	}
	run2 := w.runOn(fid, big)
	w.eventually("the wait is made", func() bool { return w.waitStatus(run2) == "waiting" })
	if w.get("admin", "/quotes/"+big)["approval_level"] != "2" {
		t.Fatalf("the level of the quote: %v", w.get("admin", "/quotes/"+big))
	}
	if c := w.move("manager", "/quotes/"+big, "approve"); c != 403 {
		t.Errorf("no approvals: %d", c)
	}
	w.make("bob", "/quote_approvals", `{"quote_id":"`+big+`"}`)
	if c := w.move("manager", "/quotes/"+big, "approve"); c != 403 {
		t.Errorf("one approval of two: %d", c)
	}
	w.make("carol", "/quote_approvals", `{"quote_id":"`+big+`"}`)
	if c := w.move("clerk", "/quotes/"+big, "approve"); c != 403 {
		t.Errorf("its own maker approves: %d", c)
	}
	if c := w.move("manager", "/quotes/"+big, "approve"); c != 200 {
		t.Fatalf("two approvals of two: %d", c)
	}
	if got := w.ends(run2); got != "done" || w.steps(run2)["approved"]["status"] != "completed" || len(w.runs(fid)) != 2 {
		t.Errorf("the run is %s: %v", got, w.steps(run2))
	}
}

// TestScenario3ReorderOnce: every issue of stock below the level starts a run; the second run, made after the first is done, asks for the same
// product and meets the unique index, and its refusal is a result the step listed, not an incident. The two runs go one after the other, so the
// index is met in order and not by a concurrent pair (that race is the index's own test, TestOneLiveRunIndex in the root package).
//
//testhygiene:serial os.Setenv: the environment is the process's
func TestScenario3ReorderOnce(t *testing.T) {
	w := newWorld(t)
	w.valueTable("reorder", `{"hit":"FIRST","inputs":[{"name":"product","type":"string"},
	  {"name":"on_hand","value":{"sum":{"resource":"stock_move","field":"qty_signed","where":{"field":"product","eq":{"ref":"$input.product"}}}}}],
	  "outputs":[{"name":"order","type":"string"}],"default":{"order":"no"},"rows":[{"key":"low","when":{"field":"$input.on_hand","lt":10},"then":{"order":"yes"}}]}`)
	fid := w.startEval("reorder", `{"trigger":{"type":"stock_move.create","criteria":{"field":"$input.direction","eq":"out"}},"steps":[
	  {"stepId":"need","operationId":"evaluate_decision","parameters":{"id":"reorder"},"requestBody":{"inputs":{"product":"$input.product"}},"outputs":{"order":"$response.body#/outputs/order"}},
	  {"stepId":"req","when":{"field":"$steps.need.order","eq":"yes"},"operationId":"create_reorder","requestBody":{"product":"$input.product","qty":20},"expect":["unique_conflict"]}]}`,
		"stock_move", "reorder")
	w.make("clerk", "/stock_moves", `{"product":"bolt","qty_signed":12,"direction":"in"}`)
	time.Sleep(300 * time.Millisecond)
	if n := len(w.runs(fid)); n != 0 {
		t.Fatalf("goods in started %d runs", n)
	}
	first := w.make("clerk", "/stock_moves", `{"product":"bolt","qty_signed":-5,"direction":"out"}`)
	run1 := w.runOn(fid, first)
	if got := w.ends(run1); got != "done" || len(w.items("admin", "/reorders")) != 1 || w.items("admin", "/reorders")[0]["qty"] != float64(20) {
		t.Fatalf("the first run is %s: %v", got, w.steps(run1))
	}
	second := w.make("clerk", "/stock_moves", `{"product":"bolt","qty_signed":-1,"direction":"out"}`)
	run2 := w.runOn(fid, second)
	got := w.ends(run2)
	st := w.steps(run2)
	if got != "done" || st["req"]["status"] != "failed" || code(st["req"]) != "unique_conflict" || len(w.items("admin", "/reorders")) != 1 {
		t.Errorf("the second run is %s: %v", got, st)
	}
}

// TestScenario10TicketEscalation: the table gives the priority, the flow waits the time of it and escalates a ticket nobody answered; one that was
// answered meanwhile refuses the move, which the step listed, so its run is done and the ticket is as the person left it.
//
//testhygiene:serial os.Setenv: the environment is the process's
func TestScenario10TicketEscalation(t *testing.T) {
	w := newWorld(t)
	w.valueTable("sla", `{"hit":"FIRST","inputs":[{"name":"tier","type":"string"},{"name":"channel","type":"string"}],"outputs":[{"name":"priority","type":"string"}],
	  "default":{"priority":"p3"},"rows":[{"key":"gold","when":{"field":"$input.tier","eq":"gold"},"then":{"priority":"p1"}}]}`)
	fid := w.startEval("sla", `{"trigger":{"type":"ticket.create"},"steps":[
	  {"stepId":"p","operationId":"evaluate_decision","parameters":{"id":"sla"},"requestBody":{"inputs":{"tier":"$input.customer_tier","channel":"$input.channel"}},"outputs":{"prio":"$response.body#/outputs/priority"}},
	  {"stepId":"set","operationId":"patch_ticket","parameters":{"id":"$input.id"},"requestBody":{"priority":"$steps.p.prio"}},
	  {"stepId":"w1","when":{"field":"$steps.p.prio","eq":"p1"},"delay":"1s"},
	  {"stepId":"w2","when":{"field":"$steps.p.prio","ne":"p1"},"delay":"1h"},
	  {"stepId":"esc","operationId":"escalate_ticket","parameters":{"id":"$input.id"},"expect":["action_refused"]}]}`, "ticket")
	silent := w.make("clerk", "/tickets", `{"customer_tier":"gold","channel":"mail"}`)
	answered := w.make("clerk", "/tickets", `{"customer_tier":"gold","channel":"web"}`)
	if c := w.move("carol", "/tickets/"+answered, "reply"); c != 200 {
		t.Fatalf("reply: %d", c)
	}
	plain := w.make("clerk", "/tickets", `{"customer_tier":"silver","channel":"web"}`)
	r1, r2 := w.runOn(fid, silent), w.runOn(fid, answered)
	if got := w.ends(r1); got != "done" || w.status("/tickets/"+silent) != "escalated" || w.get("admin", "/tickets/"+silent)["priority"] != "p1" {
		t.Errorf("the silent ticket: the run is %s, the ticket %v", got, w.get("admin", "/tickets/"+silent))
	}
	got := w.ends(r2)
	st := w.steps(r2)["esc"]
	if got != "done" || st["status"] != "failed" || code(st) != "action_refused" || w.status("/tickets/"+answered) != "replied" {
		t.Errorf("the answered ticket: the run is %s, the step %v, the ticket %v", got, st, w.status("/tickets/"+answered))
	}
	w.eventually("the priority of the plain ticket", func() bool { return w.get("admin", "/tickets/"+plain)["priority"] == "p3" })
	if st := w.steps(w.runOn(fid, plain)); st["w1"]["status"] != "skipped" || st["w2"]["status"] != "active" {
		t.Errorf("the plain ticket waits the long time: %v", st)
	}
}

// TestScenario11LeadNurture: the table grades the lead, the flow waits, looks at the lead again and stops when a person has taken it; else it sends
// the first mail.
//
//testhygiene:serial os.Setenv: the environment is the process's
func TestScenario11LeadNurture(t *testing.T) {
	w := newWorld(t)
	w.valueTable("lead-grade", `{"hit":"FIRST","inputs":[{"name":"size","type":"decimal"}],"outputs":[{"name":"grade","type":"string"}],"default":{"grade":"C"},"rows":[
	  {"key":"big","when":{"field":"$input.size","gt":100},"then":{"grade":"A"}},{"key":"mid","when":{"field":"$input.size","gt":20},"then":{"grade":"B"}}]}`)
	fid := w.startEval("nurture", `{"trigger":{"type":"lead.create"},"steps":[
	  {"stepId":"g","operationId":"evaluate_decision","parameters":{"id":"lead-grade"},"requestBody":{"inputs":{"size":"$input.size"}},"outputs":{"grade":"$response.body#/outputs/grade"}},
	  {"stepId":"set","operationId":"patch_lead","parameters":{"id":"$input.id"},"requestBody":{"grade":"$steps.g.grade"}},
	  {"stepId":"d1","delay":"1s"},
	  {"stepId":"look","operationId":"get_lead","parameters":{"id":"$input.id"},"outputs":{"s":"$response.body#/status"},"end":{"field":"$steps.look.s","ne":"new"}},
	  {"stepId":"mail","operationId":"create_email_send","requestBody":{"lead_id":"$input.id","template":"day1"}}]}`, "lead", "email_send")
	idle := w.make("clerk", "/leads", `{"size":150}`)
	taken := w.make("clerk", "/leads", `{"size":30}`)
	if c := w.move("carol", "/leads/"+taken, "contact"); c != 200 {
		t.Fatalf("contact: %d", c)
	}
	r1, r2 := w.runOn(fid, idle), w.runOn(fid, taken)
	if got, got2 := w.ends(r1), w.ends(r2); got != "done" || got2 != "done" {
		t.Fatalf("the runs are %s and %s", got, got2)
	}
	mails := w.items("admin", "/email_sends")
	if len(mails) != 1 || mails[0]["lead_id"] != idle || mails[0]["template"] != "day1" {
		t.Errorf("the mails: %v", mails)
	}
	if w.get("admin", "/leads/"+idle)["grade"] != "A" || w.get("admin", "/leads/"+taken)["grade"] != "B" || w.steps(r2)["mail"] != nil {
		t.Errorf("the grades %v %v, the taken lead's steps %v", w.get("admin", "/leads/"+idle)["grade"], w.get("admin", "/leads/"+taken)["grade"], w.steps(r2))
	}
}
