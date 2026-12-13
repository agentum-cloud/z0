// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"encoding/json"
	"testing"
	"time"
)

// F7 (W5-F): a delete trigger's run reads the deleted record by the get of a deleted record (the table asked as for a live one, then with
// IncludeDeleted), as the flow's account; a table that refuses that read makes the same no-run as an unreadable update trigger.

func (w *flowWorld) remove(id string) {
	w.t.Helper()
	if code, _, b := hdo(w.t, "DELETE", w.base+"/refunds/"+id, "", "If-Match", w.etag("/refunds/"+id)); code != 200 && code != 204 {
		w.t.Fatalf("DELETE %s: %d %s", id, code, b)
	}
}

// TestADeleteTriggerStartsOneRunOnTheDeletedRow: the run's input is the deleted row, with no document member of the hypermedia answer.
func TestADeleteTriggerStartsOneRunOnTheDeletedRow(t *testing.T) {
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		fid := w.crossingFlow("gone", `{"type":"refund.delete","criteria":{"field":"$old.amount","gt":10}}`)
		small := w.make("/refunds", `{"amount":5}`)
		big := w.make("/refunds", `{"amount":12,"note":"bye"}`)
		w.remove(small) // $old.amount is 5: no run
		w.remove(big)
		w.waitRuns(fid, 1)
		w.quiet()
		runs := w.runsOf(fid, 0)
		if len(runs) != 1 || runs[0]["record_id"] != big {
			t.Fatalf("runs %v, want one, for the record that was deleted with amount over 10", runs)
		}
		in, _ := runs[0]["input"].(map[string]any)
		if in["id"] != big || in["note"] != "bye" || in["deleted_at"] == nil || in["amount"] != json.Number("12") && in["amount"] != float64(12) {
			t.Errorf("input %v, want the deleted row", in)
		}
		for k := range in {
			if k[0] == '_' {
				t.Errorf("input holds %q, a member of the document", k)
			}
		}
	})
}

// TestADeleteTriggerOnATableThatRefusesTheRead: the table the flow's account is asked refuses the deleted record (as it refuses the live one): the
// run is not made and the delivery is done, as for an update trigger whose record the flow cannot read; a record the table allows makes its run.
func TestADeleteTriggerOnATableThatRefusesTheRead(t *testing.T) {
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		made := logged(t)
		flowPoll.Set(50 * time.Millisecond) // a delivery that met a busy database and must be tried again is tried again at once
		t.Cleanup(func() { flowPoll.Set(0) })
		fid := w.crossingFlow("gone", `{"type":"refund.delete"}`)
		activate(t, w.app, "", Refund{}, `[{"key":"people","when":{"field":"$request.kind","eq":"person"},"then":{"effect":"allow"}},`+
			`{"key":"flow","when":{"all":[{"field":"$actor.id","eq":"`+fid+`"},{"field":"note","eq":"ok"}]},"then":{"effect":"allow"}}]`)
		hidden := w.make("/refunds", `{"amount":12,"note":"hidden"}`)
		w.remove(hidden)
		// wait on what the test is about, the delivery said it made no run: the outbox looks at rest (quiet) while a delivery that met a busy
		// database waits for its retry, so its state does not say the event was met
		eventually(t, "a line: the trigger of the delete made no run", func() bool { return made("a trigger made no run") >= 1 })
		w.quiet()
		if runs := w.runsOf(fid, 0); len(runs) != 0 || made("a trigger made no run") != 1 {
			t.Fatalf("runs %v, no-run lines %d, want none and one", runs, made("a trigger made no run"))
		}
		shown := w.make("/refunds", `{"amount":12,"note":"ok"}`)
		w.remove(shown)
		if runs := w.waitRuns(fid, 1); runs[0]["record_id"] != shown {
			t.Errorf("runs %v", runs)
		}
	})
}

// TestARestoreTriggerReadsOld: a restore leaves a live record and replaces the deleted one, which is $old.
func TestARestoreTriggerReadsOld(t *testing.T) {
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		fid := w.crossingFlow("back", `{"type":"refund.restore","criteria":{"field":"$old.amount","gt":10}}`)
		small := w.make("/refunds", `{"amount":5}`)
		big := w.make("/refunds", `{"amount":12}`)
		for _, id := range []string{small, big} {
			w.remove(id)
			if code, _, b := hdo(t, "POST", w.base+"/refunds/"+id+"/restore", "", "If-Match", `"2"`); code != 200 {
				t.Fatalf("restore %s: %d %s", id, code, b)
			}
		}
		w.waitRuns(fid, 1)
		w.quiet()
		runs := w.runsOf(fid, 0)
		if len(runs) != 1 || runs[0]["record_id"] != big {
			t.Fatalf("runs %v, want one, for the record restored with amount over 10", runs)
		}
		if in, _ := runs[0]["input"].(map[string]any); in["deleted_at"] != nil {
			t.Errorf("input %v: a restored record is live", in)
		}
	})
}
