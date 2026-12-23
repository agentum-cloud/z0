// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"strings"
	"testing"
	"time"

	fl "github.com/agentum-cloud/z0/internal/flow"
	"github.com/agentum-cloud/z0/internal/flow/driver"
)

// RT98: the version in force of a flow is the pointer of the flow (active_version_id), written by its activate action alone. The flow engine reads
// that pointer in each of its four places: a manual start, a write that triggers a flow, the row of a schedule and the create of a due instant's run.

// point puts the version in force: the activate action of the flow, with the ETag the flow has now.
func (w *flowWorld) point(fid, vid string) {
	w.t.Helper()
	_, h, _ := hdo(w.t, "GET", w.base+"/flows/"+fid, "")
	if code, _, b := hdo(w.t, "POST", w.base+"/flows/"+fid+"/activate", `{"active_version_id":"`+vid+`"}`, "If-Match", h.Get("ETag")); code != 200 {
		w.t.Fatalf("activate %s of %s: %d %s", vid, fid, code, b)
	}
}

// stampOf is the activated_at of the flow: the instant of its latest activation, which is the At of the row that activation left.
func (w *flowWorld) stampOf(fid string) time.Time {
	w.t.Helper()
	_, f := w.call("GET", "/flows/"+fid, "")
	at, err := time.Parse(time.RFC3339Nano, driver.Str(f, fl.FieldActivatedAt))
	if err != nil {
		w.t.Fatalf("the flow %s has no activated_at: %v", fid, f)
	}
	return at
}

// deliverRow is the delivery of the row the activation made at `at` left for the version vid of the flow, as a runner makes it.
func (w *flowWorld) deliverRow(fid, vid string, at time.Time) error {
	w.t.Helper()
	r := &driver.Runner{Engine: w.app.flow, Ctx: w.app.carry(w.t.Context()), API: w.app.engineAPI}
	return r.Fire(Event{RecordID: fid, At: at}, vid)
}

// versionsOf are the versions of the runs of the flow, by record.
func versionsOf(runs []map[string]any) map[string]string {
	out := map[string]string{}
	for _, r := range runs {
		out[driver.Str(r, "record_id")] = driver.Str(r, "flow_version_id")
	}
	return out
}

// TestATriggerFlowRunsTheVersionInForce: a write that matches the trigger of the version in force makes its run, and after an activation changes
// the pointer the next write makes the run of the new version and never of the old one; the rollback (the old version put in force again) is the
// same, and no write makes a run of two versions of one flow.
func TestATriggerFlowRunsTheVersionInForce(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		fid := w.make("/flows", `{"name":"created","one_run_per_record":false}`) // a record may have several runs, so two versions firing would show
		v1 := w.make("/flow_versions", `{"flow_id":"`+fid+`","definition":`+trigDef(`{"type":"refund.create"}`, "1h")+`}`)
		v2 := w.make("/flow_versions", `{"flow_id":"`+fid+`","definition":`+trigDef(`{"type":"refund.create"}`, "2h")+`}`)
		w.rows(fid)
		w.point(fid, v1)
		r1 := w.make("/refunds", `{"amount":1}`)
		w.waitRuns(fid, 1)
		_, h, _ := hdo(t, "GET", w.base+"/flows/"+fid, "")
		code, _, b := hdo(t, "POST", w.base+"/flows/"+fid+"/activate", `{"active_version_id":"`+v1+`"}`, "If-Match", h.Get("ETag"))
		mustHave(t, "an activate of the version in force", code, b, 422, `"code":"already_active"`)
		w.point(fid, v2) // v1 is no longer in force
		r2 := w.make("/refunds", `{"amount":2}`)
		w.waitRuns(fid, 2)
		w.point(fid, v1) // the rollback
		r3 := w.make("/refunds", `{"amount":3}`)
		w.waitRuns(fid, 3)
		w.quiet()
		runs := w.runsOf(fid, 0)
		if got := versionsOf(runs); len(runs) != 3 || got[r1] != v1 || got[r2] != v2 || got[r3] != v1 {
			t.Errorf("the runs %v: want %s of version %s, %s of %s, %s of %s", got, r1, v1, r2, v2, r3, v1)
		}
	})
}

// TestAVersionNotInForceMakesNoRun: a version that is no longer in force, and one that never was, makes no run, though its trigger is the very one of
// the write; a flow none of whose versions is in force makes none; the control is the same write after the activation.
func TestAVersionNotInForceMakesNoRun(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		fid := w.make("/flows", `{"name":"retired","one_run_per_record":false}`)
		v1 := w.make("/flow_versions", `{"flow_id":"`+fid+`","definition":`+trigDef(`{"type":"refund.patch"}`, "1h")+`}`)  // in force first, then replaced
		v2 := w.make("/flow_versions", `{"flow_id":"`+fid+`","definition":`+trigDef(`{"type":"refund.create"}`, "1h")+`}`) // never in force until the control
		draft := w.make("/flows", `{"name":"draft","one_run_per_record":false}`)                                           // no version in force at all
		w.make("/flow_versions", `{"flow_id":"`+draft+`","definition":`+trigDef(`{"type":"refund.create"}`, "1h")+`}`)
		activate(t, w.app, "", Refund{}, `[{"key":"people","when":{"field":"$request.kind","eq":"person"},"then":{"effect":"allow"}},`+
			`{"key":"flows","when":{"field":"$actor.id","in":["`+fid+`","`+draft+`"]},"then":{"effect":"allow"}}]`)
		w.point(fid, v1)
		rec := w.make("/refunds", `{"amount":1}`) // refund.create: only v2 (not in force) has it
		w.edit("PATCH", rec, `{"amount":2}`)      // refund.patch: v1 is in force, so it runs
		w.waitRuns(fid, 1)
		w.point(fid, v2) // v1 is retired
		w.edit("PATCH", rec, `{"amount":3}`)
		w.quiet()
		if runs := w.runsOf(fid, 0); len(runs) != 1 || runs[0]["flow_version_id"] != v1 {
			t.Fatalf("runs %v: want one, of v1, for the patch it was in force for", runs)
		}
		if runs := w.runsOf(draft, 0); len(runs) != 0 {
			t.Errorf("a flow with no version in force made runs: %v", runs)
		}
		w.make("/refunds", `{"amount":4}`) // the control: v2 is in force now
		w.waitRuns(fid, 2)
		w.quiet()
		if runs := w.runsOf(fid, 0); len(runs) != 2 || len(w.runsOf(draft, 0)) != 0 {
			t.Errorf("after the activation of v2: %v", runs)
		}
	})
}

// TestAManualStartNamesTheVersionInForce: a person starts a run of the version in force, by its id or by the flow's; another version of the flow,
// a draft or one that was replaced, is refused as not_active (a fault of the Hook, so 422 with the code, never a run).
func TestAManualStartNamesTheVersionInForce(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		fid, v1 := w.flow("manual", defOf(delayed))
		v2 := w.make("/flow_versions", `{"flow_id":"`+fid+`","definition":`+defOf(delayed)+`}`)
		w.rows(fid)
		w.point(fid, v1)
		refused := func(body string) {
			t.Helper()
			if code, m := w.call("POST", "/flow_runs", body); code != 422 || !strings.Contains(toJSON(m["errors"]), "not_active") {
				t.Errorf("start %s: %d %v, want 422 not_active", body, code, m)
			}
		}
		refused(`{"flow_version_id":"` + v2 + `"}`) // a draft
		code, m := w.call("POST", "/flow_runs", `{"flow_version_id":"`+v1+`"}`)
		if code != 201 || m["flow_version_id"] != v1 {
			t.Fatalf("start of the version in force: %d %v", code, m)
		}
		w.point(fid, v2)
		refused(`{"flow_version_id":"` + v1 + `"}`) // replaced
		// v1 is not in force, but the live run it made names it: it is not deleted (409 referenced) until the run ends
		_, h, _ := hdo(t, "GET", w.base+"/flow_versions/"+v1, "")
		if code, _, b := hdo(t, "DELETE", w.base+"/flow_versions/"+v1, "", "If-Match", h.Get("ETag")); code != 409 || !strings.Contains(b, "referenced") {
			t.Errorf("delete of a version a live run names: %d %.200s, want 409 referenced", code, b)
		}
		code, m = w.call("POST", "/flow_runs", `{"flow_id":"`+fid+`"}`)
		if code != 201 || m["flow_version_id"] != v2 {
			t.Fatalf("start of the flow: %d %v, want a run of %s", code, m, v2)
		}
	})
}

// scheduleRows counts the rows of the outbox that the activations of the version left for its schedule (handler z0_flow, tag schedule:<vid>).
func (w *flowWorld) scheduleRows(vid string) (n int) {
	w.t.Helper()
	if err := w.pool.QueryRow(w.t.Context(), `SELECT count(*) FROM z0_outbox WHERE handler = $1 AND $2 = ANY(tags)`, fl.HandlerName, driver.ScheduleTag+":"+vid).Scan(&n); err != nil {
		w.t.Fatal(err)
	}
	return n
}

// driverRuns lets the runner of the app deliver the rows of the version's schedule under the engine's clock, and waits until the flow has n runs: a
// row that was delivered under the earlier clock waits for the next real hour, so each pass makes the pending ones due now. It never calls fire.
func (w *flowWorld) driverRuns(fid, vid string, n int) (runs []map[string]any) {
	w.t.Helper()
	eventually(w.t, "the runner makes the run of the schedule row", func() bool {
		_, err := w.pool.Exec(w.t.Context(), `UPDATE z0_outbox SET due_at = now() WHERE handler = $1 AND status = 'pending' AND due_at > now() AND $2 = ANY(tags)`, fl.HandlerName, driver.ScheduleTag+":"+vid)
		runs = w.runsOf(fid, 0)
		return err == nil && len(runs) >= n
	})
	return runs
}

// TestAScheduledFlowRunsTheVersionInForce: the activation that changes the pointer leaves the row of the new version's schedule, which the runner
// delivers and which makes the run of the last due instant of the new version; the row of the version it replaced ends and makes none, and so does
// the older row of a version put in force again; the create of the run of a due instant refuses a version not in force and an instant before the
// start of the flow's schedule. The versions differ in their schedule (v1 every hour, v2 every two).
func TestAScheduledFlowRunsTheVersionInForce(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		w.setNow(time.Now().Add(-time.Hour)) // the rows the first activation leaves deliver at once and make no run
		fid, v1 := w.flow("nightly", hourly)
		v2 := w.make("/flow_versions", `{"flow_id":"`+fid+`","definition":`+strings.Replace(hourly, `"every":"1h"`, `"every":"2h"`, 1)+`}`)
		w.rows(fid)
		w.point(fid, v1)
		act1 := w.stampOf(fid)
		w.quiet()

		// The pointer moves BEFORE the clock: the row v1 left waits for its next due instant on the real clock, so an hour boundary may fall due
		// between the two steps, and a v1 row delivered under the advanced clock while v1 is in force makes a (correct) run of v1. Moved first, v2
		// is in force whenever that row is delivered and it ends. The activation of v2 left its own row (tagged by Match); the runner delivers it
		// under the new clock, and its first delivery under the old clock made no run.
		w.point(fid, v2)
		if n := w.scheduleRows(v2); n != 1 {
			t.Fatalf("the activation of v2 left %d schedule rows, want 1", n)
		}
		act2 := w.stampOf(fid)
		w.setNow(time.Now().Add(3*time.Hour + time.Minute)) // one or two due instants of v2 are past: its row makes the run of the last
		if runs := w.driverRuns(fid, v2, 1); runs[0]["flow_version_id"] != v2 {
			t.Fatalf("the run of the new version: %v", runs)
		}
		w.quiet()
		if err := w.deliverRow(fid, v1, act1); err != nil { // the row of the replaced version, delivered late
			t.Errorf("the row of the replaced version answered %v, want it done", err)
		}
		create := func(vid string, due time.Time) (int, string) {
			code, _, b := apiReq(w.app.carry(t.Context()), w.app.engineAPI, "POST", "/flow_runs", `{"flow_id":"`+fid+`","flow_version_id":"`+vid+`","trigger_key":"`+scheduleKey(fid, due)+`"}`)
			return code, b
		}
		later := hourAfter(time.Now().Add(9 * time.Hour))
		if code, b := create(v1, later); code != 422 || !strings.Contains(b, "not_active") {
			t.Errorf("the due instant of a version not in force: %d %s, want 422 not_active", code, b)
		}
		if code, b := create(v2, hourAfter(act2).Add(-2*time.Hour)); code != 422 || !strings.Contains(b, "before_start") { // the start of the schedule is act1's, kept by the handover
			t.Errorf("a due instant before the start of the schedule: %d %s, want 422 before_start", code, b)
		}
		if got := w.keys(fid); len(got) != 1 {
			t.Fatalf("runs %v after the late row and the refused creates, want the one of v2", got)
		}

		// The clock goes back first, as in phase 1: the clock is still at +3h1m, so the fresh row of v1's second activation would be due at once, and
		// a runner that delivered it before the clock moves on would make a run of v1 at an instant that is not v2's. At now-1h that row has no instant
		// (its activation is after the clock) and waits.
		w.setNow(time.Now().Add(-time.Hour))
		w.point(fid, v1) // v1 over v2: the rollback, before the clock for the reason above (v2's row may fall due on the real clock in between)
		if n := w.scheduleRows(v1); n != 2 {
			t.Fatalf("the two activations of v1 left %d schedule rows, want 2", n)
		}
		w.setNow(time.Now().Add(5*time.Hour + time.Minute))
		runs := w.driverRuns(fid, v1, 2) // the older row of v1 is made due too: its activation is not the latest, so it ends
		w.quiet()
		if got := versionsOf(runs); len(runs) != 2 || driver.Str(runs[0], "flow_version_id") == driver.Str(runs[1], "flow_version_id") {
			t.Fatalf("runs %v, want one of v2 and one of v1", got)
		}
		for _, row := range []struct {
			name, vid string
			at        time.Time
		}{{"v2 replaced by the rollback", v2, act2}, {"v1's row of its first activation, put in force again since", v1, act1}} {
			if err := w.deliverRow(fid, row.vid, row.at); err != nil {
				t.Errorf("the row of %s answered %v, want it done", row.name, err)
			}
		}
		if got := w.keys(fid); len(got) != 2 {
			t.Errorf("runs %v: a row that ended made one", got)
		}
		if err := w.deliverRow(fid, v1, w.stampOf(fid)); err == nil { // RetryAt: the row of the version in force waits for its next instant
			t.Error("the row of the version in force was done, want it kept for its next instant")
		}
	})
}
