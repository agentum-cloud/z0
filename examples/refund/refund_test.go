package refund_test

import (
	"testing"

	"github.com/agentum-cloud/z0/examples/refund"
)

// The rows of testdata/rules.json, said again: a table is put in force whole, so the rows that name the flow are added to these.
const (
	clerksRow   = `{"key":"clerks","then":{"effect":"allow"},"when":{"all":[{"field":"$request.kind","eq":"person"},{"field":"$request.action","in":["create","get","list","patch"]}]}}`
	managersRow = `{"key":"managers-approve","then":{"effect":"allow"},"when":{"all":[{"field":"$request.action","eq":"approve"},{"field":"$actor.id","in":["manager"]}]}}`
	aloneRow    = `{"key":"approved-by-the-step-alone","then":{"effect":"deny"},"when":{"all":[{"field":"$request.action","in":["create","update","patch"]},{"field":"$new.status","eq":"approved"},{"any":[{"field":"$old.status","eq":null},{"field":"$old.status","ne":"approved"}]}]}}`
	ownRow      = `{"key":"not-your-own","then":{"effect":"deny"},"when":{"all":[{"field":"$request.action","eq":"approve"},{"field":"$request.writers","intersects":{"set":[{"ref":"$actor.id"},{"ref":"$actor.via"}]}}]}}`
	staysRow    = `{"key":"approved-stays","then":{"effect":"deny"},"when":{"all":[{"field":"$request.action","in":["update","patch","delete"]},{"field":"$old.status","eq":"approved"},{"field":"$request.token","ne":"run"}]}}`
	requestRows = clerksRow + "," + ownRow + "," + staysRow + "," + aloneRow + "," + managersRow
	readRow     = `{"key":"people-read","then":{"effect":"allow"},"when":{"all":[{"field":"$request.kind","eq":"person"},{"field":"$request.action","in":["get","list"]}]}}`
)

// refundFlow makes the flow of the definition, gives it the rows it needs, and puts it in force: a request made now starts a run. A flow holds
// nothing until a row names its id: it reads and holds the requests, and pays a request that is approved or of 100 or less.
func (w *world) refundFlow(timeout string) string {
	w.t.Helper()
	fid, vid := w.flow("refund", refund.Definition(timeout))
	w.put("refund_request", tableJSON(requestRows+`,{"key":"flow","then":{"effect":"allow"},"when":{"all":[{"field":"$actor.id","eq":"`+fid+`"},{"field":"$request.action","in":["get","list","hold","release","patch"]}]}}`))
	w.put("payout", tableJSON(readRow+`,{"key":"flow-pays","then":{"effect":"allow"},"when":{"all":[{"field":"$actor.id","eq":"`+fid+`"},{"field":"$request.action","eq":"create"},{"field":"$input.settled","gte":1}]}}`,
		`{"name":"settled","value":{"count":{"resource":"refund_request","where":{"all":[{"field":"id","eq":{"ref":"$record.refund_request_id"}},`+
			`{"any":[{"field":"status","eq":"approved"},{"field":"amount","lte":100}]}]}}}}`))
	w.activate(vid)
	return fid
}

// TestRefund50: a request of 50 is held and paid at once: the approval step is skipped, the payout is made once with the hold.
//
//testhygiene:serial os.Setenv: the environment is the process's
func TestRefund50(t *testing.T) {
	w := newWorld(t)
	fid := w.refundFlow("72h")
	req := w.make("clerk", "/refund_requests", `{"amount":50,"channel":"web"}`)
	run := w.theRun(fid, 1)
	if got := w.ends(run); got != "completed" {
		t.Fatalf("the run is %s: %v", got, w.steps(run))
	}
	st := w.steps(run)
	if st["hold"]["status"] != "completed" || st["approval"]["status"] != "skipped" || st["pay"]["status"] != "completed" {
		t.Errorf("the steps: %v", st)
	}
	pays := w.items("admin", "/payouts")
	if len(pays) != 1 || pays[0]["refund_request_id"] != req || pays[0]["hold_id"] != "hold-"+req || pays[0]["created_by"] != fid {
		t.Errorf("the payouts: %v", pays)
	}
}

// TestRefund150Approved: a request of 150 waits for a manager; the run is the same before and after, and the payout is made once, after the
// approval and not before.
//
//testhygiene:serial os.Setenv: the environment is the process's
func TestRefund150Approved(t *testing.T) {
	w := newWorld(t)
	fid := w.refundFlow("72h")
	req := w.make("clerk", "/refund_requests", `{"amount":150,"channel":"phone"}`)
	run := w.theRun(fid, 1)
	w.eventually("the wait is made", func() bool { return w.waitStatus(run) == "waiting" })
	if n := len(w.items("admin", "/payouts")); n != 0 || w.get("admin", "/flow_runs/"+run)["status"] != "running" {
		t.Fatalf("before the approval: %d payouts", n)
	}
	if code := w.move("clerk", "/refund_requests/"+req, "approve"); code != 403 {
		t.Fatalf("the clerk approves: %d", code)
	}
	if code := w.move("manager", "/refund_requests/"+req, "approve"); code != 200 {
		t.Fatalf("the manager approves: %d", code)
	}
	if got := w.ends(run); got != "completed" {
		t.Fatalf("the run is %s: %v", got, w.steps(run))
	}
	pays := w.items("admin", "/payouts")
	if len(pays) != 1 || pays[0]["refund_request_id"] != req || w.waitStatus(run) != "matched" || len(w.runs(fid)) != 1 {
		t.Errorf("the payouts %v, the wait %s", pays, w.waitStatus(run))
	}
}

// TestRefund150Expires: nobody approves: at the deadline the wait ends in timeout, the run is an incident with the code on the step of the wait,
// and nothing is paid (the hold stays: undoing the steps before the wait is the move compensate, TestRefundCompensateAfterWait).
//
//testhygiene:serial os.Setenv: the environment is the process's
func TestRefund150Expires(t *testing.T) {
	w := newWorld(t)
	fid := w.refundFlow("2s")
	req := w.make("clerk", "/refund_requests", `{"amount":150,"channel":"web"}`)
	run := w.theRun(fid, 1)
	if got := w.ends(run); got != "incident" {
		t.Fatalf("the run is %s: %v", got, w.steps(run))
	}
	st := w.steps(run)
	if code(st["approval"]) != "wait_timeout" || st["pay"] != nil || w.waitStatus(run) != "timed_out" {
		t.Errorf("the steps %v, the wait %s", st, w.waitStatus(run))
	}
	if n := len(w.items("admin", "/payouts")); n != 0 || w.get("clerk", "/refund_requests/"+req)["hold"] != "held" {
		t.Errorf("%d payouts, the hold %v", n, w.get("clerk", "/refund_requests/"+req)["hold"])
	}
}

// ownersRow and engineRow are the two rows of the first table of flow_run (core's seed), said again: a table is put in force whole, so the row that
// lets a person compensate is added to these.
const (
	ownersRow = `{"key":"owners","then":{"effect":"allow"},"when":{"all":[{"field":"$request.action","in":["get","list","create"]},{"field":"$actor.id","in":["admin"]}]}}`
	engineRow = `{"key":"engine","then":{"effect":"allow"},"when":{"all":[{"field":"$request.action","in":["get","list","create","update","patch"]},{"field":"$request.handler","eq":"z0_flow"}]}}`
)

// TestRefundCompensateAfterWait: a request of 150 is held and waits, a manager approves it, and the table has no row that lets the flow pay, so the
// payment is never sent (its one step row is failed, code not_allowed, no effect) and the run is an incident with the hold still on the request. A person with a row for the move `compensate` undoes the step
// before the wait: the hold is released once (one undo step), the run is compensated, and the same move asked again changes nothing.
//
//testhygiene:serial os.Setenv: the environment is the process's
func TestRefundCompensateAfterWait(t *testing.T) {
	w := newWorld(t)
	fid, vid := w.flow("refund", refund.Definition("72h"))
	w.put("refund_request", tableJSON(requestRows+`,{"key":"flow","then":{"effect":"allow"},"when":{"all":[{"field":"$actor.id","eq":"`+fid+`"},{"field":"$request.action","in":["get","list","hold","release","patch"]}]}}`))
	w.put("payout", tableJSON(readRow)) // no row names the flow: the payment is refused
	w.activate(vid)
	req := w.make("clerk", "/refund_requests", `{"amount":150,"channel":"web"}`)
	run := w.theRun(fid, 1)
	w.eventually("the run waits", func() bool { return w.waitStatus(run) == "waiting" })
	if code := w.move("manager", "/refund_requests/"+req, "approve"); code != 200 {
		t.Fatalf("the manager approves: %d", code)
	}
	if got := w.ends(run); got != "incident" {
		t.Fatalf("the run is %s: %v", got, w.steps(run))
	}
	if st := w.steps(run); st["hold"]["status"] != "completed" || code(st["pay"]) != "not_allowed" || st["pay"]["status"] != "failed" || w.get("clerk", "/refund_requests/"+req)["hold"] != "held" {
		t.Fatalf("before the undo: %v", st)
	}
	if code := w.move("admin", "/flow_runs/"+run, "compensate"); code != 403 {
		t.Fatalf("a move no row names: %d", code)
	}
	w.put("flow_run", tableJSON(ownersRow+","+engineRow+`,{"key":"admin-compensates","then":{"effect":"allow"},"when":{"all":[{"field":"$actor.id","eq":"admin"},{"field":"$request.action","in":["compensate","patch"]}]}}`))
	if code := w.move("admin", "/flow_runs/"+run, "compensate"); code != 200 {
		t.Fatalf("the operator compensates: %d", code)
	}
	w.eventually("the run is compensated", func() bool { return w.get("admin", "/flow_runs/"+run)["status"] == "compensated" })
	got := w.get("clerk", "/refund_requests/"+req)
	if got["hold"] != "none" || got["hold_id"] != nil {
		t.Errorf("the hold is not released: %v", got)
	}
	undos := func() (out []map[string]any) {
		for _, s := range w.items("admin", "/flow_steps?flow_run_id="+run) {
			if s["node"] == "undo:hold" {
				out = append(out, s)
			}
		}
		return out
	}
	undo := undos()
	if len(undo) != 1 || undo[0]["status"] != "completed" || w.steps(run)["hold"]["status"] != "compensated" || len(w.items("admin", "/payouts")) != 0 {
		t.Errorf("the undo steps %v, the steps %v", undo, w.steps(run))
	}
	if code := w.move("admin", "/flow_runs/"+run, "compensate"); code == 200 || len(undos()) != 1 {
		t.Errorf("compensate of a compensated run: %d", code)
	}
}

// TestAManagerApprovesWhatWasAsked: whoever approves the request of somebody else changes nothing of it, in the same request or before it, for they would
// approve an amount of their own; and what is approved stays, for everybody. The rows of the tests beside the flow are those of the file.
//
//testhygiene:serial os.Setenv: the environment is the process's
func TestAManagerApprovesWhatWasAsked(t *testing.T) {
	w := newWorld(t)
	patch := func(who, req, body, version, row string) {
		t.Helper()
		if code, m, _ := w.do(who, "PATCH", req, body, "If-Match", version); code != 403 || m["row"] != row {
			t.Errorf("%s sends %s: %d %v, want 403 %s", who, body, code, m, row)
		}
	}
	for _, rows := range []string{"of the file", "of the tests"} {
		req := "/refund_requests/" + w.make("clerk", "/refund_requests", `{"amount":150}`)
		patch("manager", req, `{"amount":9000,"status":"approved"}`, `"1"`, "approved-by-the-step-alone")
		if got := w.get("clerk", req); got["amount"] != 150.0 || got["status"] != "new" {
			t.Errorf("the rows %s: after the refusal the request is %v", rows, got)
		}
		if code := w.move("manager", req, "approve"); code != 200 {
			t.Errorf("the rows %s: the manager approves: %d", rows, code)
		}
		for _, who := range []string{"clerk", "manager"} {
			patch(who, req, `{"amount":77}`, `"2"`, "approved-stays")
		}
		edited := "/refund_requests/" + w.make("clerk", "/refund_requests", `{"amount":150}`)
		if code, m, _ := w.do("manager", "PATCH", edited, `{"amount":9000}`, "If-Match", `"1"`); code != 200 {
			t.Fatalf("the rows %s: the manager edits: %d %v", rows, code, m)
		}
		if code, m, _ := w.do("manager", "POST", edited+"/approve", "", "If-Match", `"2"`); code != 403 || m["row"] != "not-your-own" {
			t.Errorf("the rows %s: the manager approves an amount of their own: %d %v", rows, code, m)
		}
		w.put("refund_request", tableJSON(requestRows))
	}
}
