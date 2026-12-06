package refund_test

import (
	"testing"

	"github.com/agentum-cloud/z0/examples/refund"
)

// The rows of policy/seed.json, said again: a table is put in force whole, so the rows that name the flow are added to these.
const (
	clerksRow   = `{"key":"clerks","then":{"effect":"allow"},"when":{"all":[{"field":"$request.kind","eq":"person"},{"field":"$request.action","in":["create","get","list","patch"]}]}}`
	managersRow = `{"key":"managers-approve","then":{"effect":"allow"},"when":{"all":[{"field":"$request.action","eq":"approve"},{"field":"$actor.id","in":["manager"]},{"field":"created_by","ne":{"ref":"$actor.id"}}]}}`
	readRow     = `{"key":"people-read","then":{"effect":"allow"},"when":{"all":[{"field":"$request.kind","eq":"person"},{"field":"$request.action","in":["get","list"]}]}}`
)

// refundFlow makes the flow of the definition, gives it the rows it needs, and puts it in force: a request made now starts a run. A flow holds
// nothing until a row names its id: it reads and holds the requests, and pays a request that is approved or of 100 or less.
func (w *world) refundFlow(timeout string) string {
	w.t.Helper()
	fid, vid := w.flow("refund", refund.Definition(timeout))
	w.put("refund_request", tableJSON(clerksRow+","+managersRow+`,{"key":"flow","then":{"effect":"allow"},"when":{"all":[{"field":"$actor.id","eq":"`+fid+`"},{"field":"$request.action","in":["get","list","hold","release","patch"]}]}}`))
	w.put("payout", tableJSON(readRow+`,{"key":"flow-pays","then":{"effect":"allow"},"when":{"all":[{"field":"$actor.id","eq":"`+fid+`"},{"field":"$request.action","eq":"create"},{"field":"$input.settled","gte":1}]}}`,
		`{"name":"settled","value":{"count":{"resource":"refund_request","where":{"all":[{"field":"id","eq":{"ref":"$record.refund_request_id"}},`+
			`{"any":[{"field":"status","eq":"approved"},{"field":"amount","lte":100}]}]}}}}`))
	w.activate(vid)
	return fid
}

// TestRefund50: a request of 50 is held and paid at once: the approval step is skipped, the payout is made once with the hold.
func TestRefund50(t *testing.T) {
	w := newWorld(t)
	fid := w.refundFlow("72h")
	req := w.make("clerk", "/refund_requests", `{"amount":50,"channel":"web"}`)
	run := w.theRun(fid, 1)
	if got := w.ends(run); got != "done" {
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
	if got := w.ends(run); got != "done" {
		t.Fatalf("the run is %s: %v", got, w.steps(run))
	}
	pays := w.items("admin", "/payouts")
	if len(pays) != 1 || pays[0]["refund_request_id"] != req || w.waitStatus(run) != "matched" || len(w.runs(fid)) != 1 {
		t.Errorf("the payouts %v, the wait %s", pays, w.waitStatus(run))
	}
}

// TestRefund150Expires: nobody approves: at the deadline the wait ends in timeout, the run is an incident with the code on the step of the wait,
// and nothing is paid (the hold stays: undoing the steps before the wait is compensate, 15.9).
func TestRefund150Expires(t *testing.T) {
	w := newWorld(t)
	fid := w.refundFlow("2s")
	req := w.make("clerk", "/refund_requests", `{"amount":150,"channel":"web"}`)
	run := w.theRun(fid, 1)
	if got := w.ends(run); got != "incident" {
		t.Fatalf("the run is %s: %v", got, w.steps(run))
	}
	st := w.steps(run)
	if code(st["approval"]) != "wait_timeout" || st["pay"] != nil || w.waitStatus(run) != "timeout" {
		t.Errorf("the steps %v, the wait %s", st, w.waitStatus(run))
	}
	if n := len(w.items("admin", "/payouts")); n != 0 || w.get("clerk", "/refund_requests/"+req)["hold"] != "held" {
		t.Errorf("%d payouts, the hold %v", n, w.get("clerk", "/refund_requests/"+req)["hold"])
	}
}
