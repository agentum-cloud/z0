// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"strings"
	"sync"
	"testing"
)

// 18.56: the criteria of an event trigger read the row a write replaced as $old and the row it left as $new ($input is the same as $new), so a
// flow can start on a threshold crossing, not on a level.

const crossing = `{"all":[{"field":"$old.amount","gt":10},{"field":"$new.amount","lte":10}]}`

// crossingFlow makes a flow that may have several runs for a record (so a live run never hides an event), with the trigger, activated.
func (w *flowWorld) crossingFlow(name, trigger string) (fid string) {
	w.t.Helper()
	fid = w.make("/flows", `{"name":"`+name+`","one_run_per_record":false}`)
	vid := w.make("/flow_versions", `{"flow_id":"`+fid+`","definition":`+trigDef(trigger, "1h")+`}`)
	w.rows(fid)
	w.activateVersion(vid)
	return fid
}

// TestThresholdCrossingStartsOneRun: 12 to 8 crosses 10 and starts one run; 8 to 5 (already under) and 12 to 11 (still over) start none.
func TestThresholdCrossingStartsOneRun(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		fid := w.crossingFlow("crossing", `{"type":"refund.patch","criteria":`+crossing+`}`)
		a := w.make("/refunds", `{"amount":12}`)
		w.edit("PATCH", a, `{"amount":8}`)
		w.waitRuns(fid, 1)
		w.edit("PATCH", a, `{"amount":5}`)
		b := w.make("/refunds", `{"amount":12}`)
		w.edit("PATCH", b, `{"amount":11}`)
		w.quiet()
		if runs := w.runsOf(fid, 0); len(runs) != 1 || runs[0]["record_id"] != a {
			t.Errorf("runs %v, want one, for the record that crossed", runs)
		}
	})
}

// TestConcurrentCrossingsStartOneRun: two patches of one record, 12 to 9 and 12 to 8, race on one ETag; the loser is refused 412, reads again and
// patches again, so its $old is the row the winner left, and only the first write crossed: one run.
func TestConcurrentCrossingsStartOneRun(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		fid := w.crossingFlow("crossing", `{"type":"refund.patch","criteria":`+crossing+`}`)
		rec := w.make("/refunds", `{"amount":12}`)
		tag := w.etag("/refunds/" + rec)
		var wg sync.WaitGroup
		for _, body := range []string{`{"amount":9}`, `{"amount":8}`} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				code, _, b := hdo(t, "PATCH", w.base+"/refunds/"+rec, body, "If-Match", tag, "Content-Type", "application/merge-patch+json")
				if code == 412 { // the other won: read again
					code, _, b = hdo(t, "PATCH", w.base+"/refunds/"+rec, body, "If-Match", w.etag("/refunds/"+rec), "Content-Type", "application/merge-patch+json")
				}
				if code != 200 {
					t.Errorf("PATCH %s: %d %s", body, code, b)
				}
			}()
		}
		wg.Wait()
		w.quiet()
		if runs := w.runsOf(fid, 0); len(runs) != 1 {
			t.Errorf("%d runs, want 1", len(runs))
		}
	})
}

// TestFieldsAndOldTogether: `fields` still asks that a listed field changed; $old is read after it.
func TestFieldsAndOldTogether(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		fid := w.crossingFlow("both", `{"type":"refund.patch","fields":["amount"],"criteria":{"field":"$old.amount","gt":10}}`)
		rec := w.make("/refunds", `{"amount":12}`)
		w.edit("PATCH", rec, `{"note":"x"}`) // $old.amount is 12, but amount did not change
		w.quiet()
		if runs := w.runsOf(fid, 0); len(runs) != 0 {
			t.Fatalf("a patch of another field started %v", runs)
		}
		w.edit("PATCH", rec, `{"amount":8}`)
		w.waitRuns(fid, 1)
		w.edit("PATCH", rec, `{"amount":7}`) // $old.amount is 8 now
		w.quiet()
		if runs := w.runsOf(fid, 0); len(runs) != 1 {
			t.Errorf("%d runs, want 1", len(runs))
		}
	})
}

// TestHandStartHasNoOld: a start by hand follows no write, so $old is undetermined and the criteria are not met (422 criteria_not_met); a flow
// that reads only $new starts, as one that reads $input does.
func TestHandStartHasNoOld(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		oldFlow := w.crossingFlow("old", `{"type":"refund.patch","criteria":{"field":"$old.amount","gt":10}}`)
		newFlow := w.crossingFlow("new", `{"type":"refund.patch","criteria":{"field":"$new.amount","gt":10}}`)
		w.rowsFor(oldFlow, newFlow)
		rec := w.make("/refunds", `{"amount":12}`)
		if code, m := w.call("POST", "/flow_runs", `{"flow_id":"`+oldFlow+`","record_id":"`+rec+`"}`); code != 422 || !strings.Contains(toJSON(m["errors"]), "criteria_not_met") {
			t.Errorf("a $old flow by hand: %d %v", code, m)
		}
		if code, m := w.call("POST", "/flow_runs", `{"flow_id":"`+newFlow+`","record_id":"`+rec+`"}`); code != 201 {
			t.Errorf("a $new flow by hand: %d %v", code, m)
		}
	})
}
