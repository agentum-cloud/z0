// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	fl "github.com/agentum-cloud/z0/internal/flow"
	"github.com/agentum-cloud/z0/internal/flow/driver"
	"github.com/agentum-cloud/z0/pgtest"
)

// A committed write starts the runs of the versions in force whose trigger it matches, once for each event and version; a person starts a
// run by hand; a flow has at most one live run for a record.

func trigDef(trigger string, delay string) string {
	return `{"trigger":` + trigger + `,"steps":[{"stepId":"hold","delay":"` + delay + `"}]}`
}

// logged keeps the messages the engine writes to the log, for the test.
func logged(t *testing.T) func(substr string) int {
	t.Helper()
	var mu sync.Mutex
	var msgs []string
	was := slog.Default()
	slog.SetDefault(slog.New(recorder{func(r slog.Record) { mu.Lock(); msgs = append(msgs, r.Message); mu.Unlock() }}))
	t.Cleanup(func() { slog.SetDefault(was) })
	return func(substr string) (n int) {
		mu.Lock()
		defer mu.Unlock()
		for _, m := range msgs {
			if strings.Contains(m, substr) {
				n++
			}
		}
		return n
	}
}

func (w *flowWorld) activateVersion(v string) {
	w.t.Helper()
	activateFlowVersion(w.t, w.base, v)
}

// activateFlowVersion puts a version in force the way RT98 has it: the flow's activate, with the flow's ETag and the version named in the body.
func activateFlowVersion(t *testing.T, base, v string) {
	t.Helper()
	_, _, vb := hdo(t, "GET", base+"/flow_versions/"+v, "")
	var ver struct {
		FlowID string `json:"flow_id"`
	}
	if err := json.Unmarshal([]byte(vb), &ver); err != nil || ver.FlowID == "" {
		t.Fatalf("the version %s: %s", v, vb)
	}
	_, h, _ := hdo(t, "GET", base+"/flows/"+ver.FlowID, "")
	if code, _, b := hdo(t, "POST", base+"/flows/"+ver.FlowID+"/activate", `{"active_version_id":"`+v+`"}`, "If-Match", h.Get("ETag")); code != 200 {
		t.Fatalf("activate: %d %s", code, b)
	}
}

// edit writes the refund by PATCH or PUT as ann and answers the status; it ends the test on any other than 200, so a write that did not land is
// never read as one that made no event.
func (w *flowWorld) edit(method, id, body string) int {
	w.t.Helper()
	_, h, _ := hdo(w.t, "GET", w.base+"/refunds/"+id, "")
	hs := []string{"If-Match", h.Get("ETag"), "Content-Type", "application/json"}
	if method == "PATCH" {
		hs[3] = "application/merge-patch+json"
	}
	code, _, b := hdo(w.t, method, w.base+"/refunds/"+id, body, hs...)
	if code != 200 {
		w.t.Fatalf("%s %s: %d %s", method, id, code, b)
	}
	return code
}

// runsOf are the runs of a flow, after the outbox had a moment to deliver.
func (w *flowWorld) runsOf(flowID string, wait time.Duration) []map[string]any {
	time.Sleep(wait)
	_, page := w.call("GET", "/flow_runs?flow_id="+flowID, "")
	var out []map[string]any
	items, _ := page["items"].([]any)
	for _, x := range items {
		out = append(out, x.(map[string]any))
	}
	return out
}

func (w *flowWorld) waitRuns(flowID string, n int) []map[string]any {
	w.t.Helper()
	var got []map[string]any
	for end := time.Now().Add(pgtest.Patience); time.Now().Before(end); {
		if got = w.runsOf(flowID, 50*time.Millisecond); len(got) >= n {
			return got
		}
	}
	w.t.Fatalf("flow %s has %d runs, want %d", flowID, len(got), n)
	return nil
}

// TestOneEventOneRun: an event delivered twice makes one run (trigger_key event:version); the run knows the record and holds it as its input.
func TestOneEventOneRun(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		fid := w.make("/flows", `{"name":"created","one_run_per_record":false}`) // the record may have several runs: the key alone makes one of an event
		vid := w.make("/flow_versions", `{"flow_id":"`+fid+`","definition":`+trigDef(`{"type":"refund.create"}`, "1h")+`}`)
		w.rows(fid)
		w.activateVersion(vid)
		rec := w.make("/refunds", `{"amount":7}`)
		runs := w.waitRuns(fid, 1)
		if runs[0]["record_id"] != rec || runs[0]["started_by"] != "ann" || runs[0]["flow_version_id"] != vid {
			t.Fatalf("the run: %v", runs[0])
		}
		if in, _ := runs[0]["input"].(map[string]any); in["id"] != rec || in["amount"] != json.Number("7") && in["amount"] != float64(7) {
			t.Errorf("input %v", runs[0]["input"])
		}
		ev := Event{ID: "evt-1", Resource: "refund", RecordID: rec, Op: OpCreate, Actor: "ann"}
		r := &driver.Runner{Engine: w.app.flow, Ctx: w.app.carry(t.Context()), API: w.app.engineAPI}
		for range 2 {
			if err := r.Trigger(ev, vid, ""); err != nil {
				t.Fatal(err)
			}
		}
		if got := w.runsOf(fid, 100*time.Millisecond); len(got) != 2 { // the real event's run and the one of evt-1
			t.Errorf("%d runs after two deliveries of one event, want 2 in all", len(got))
		}
	})
}

// TestRetiredVersionDoesNotFire: only the version in force fires: a draft never, and one an activation retired no more.
func TestRetiredVersionDoesNotFire(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		fid, v1 := w.flow("created", trigDef(`{"type":"refund.create"}`, "1h"))
		w.rows(fid)
		v2 := w.make("/flow_versions", `{"flow_id":"`+fid+`","definition":`+trigDef(`{"type":"refund.create"}`, "2h")+`}`)
		_ = w.make("/flow_versions", `{"flow_id":"`+fid+`","definition":`+trigDef(`{"type":"refund.create"}`, "3h")+`}`) // a draft
		w.activateVersion(v1)
		w.activateVersion(v2) // v1 is retired
		w.make("/refunds", `{"amount":7}`)
		w.waitRuns(fid, 1)
		w.quiet()
		if runs := w.runsOf(fid, 0); len(runs) != 1 || runs[0]["flow_version_id"] != v2 {
			t.Errorf("runs %v", runs)
		}
	})
}

// TestFieldsFilter: with fields, a run starts when one of them changed between the old and the new record.
func TestFieldsFilter(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		fid, vid := w.flow("changed", trigDef(`{"type":"refund.patch","fields":["amount"]}`, "1s"))
		w.rows(fid)
		w.activateVersion(vid)
		rec := w.make("/refunds", `{"amount":7}`)
		w.edit("PATCH", rec, `{"amount":8}`)
		first := w.waitRuns(fid, 1)
		w.ends(first[0]["id"].(string))            // the first run is done
		w.edit("PATCH", rec, `{"amount":8}`)       // the same value
		w.edit("PATCH", rec, `{"note":"another"}`) // another field
		w.quiet()
		if runs := w.runsOf(fid, 0); len(runs) != 1 {
			t.Errorf("%d runs, want 1", len(runs))
		}
	})
}

// TestUpdateAndPatchAreTwoEvents: a PUT is refund.update, a PATCH is refund.patch.
func TestUpdateAndPatchAreTwoEvents(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		upd, uv := w.flow("upd", trigDef(`{"type":"refund.update"}`, "1h"))
		pat, pv := w.flow("pat", trigDef(`{"type":"refund.patch"}`, "1h"))
		w.rows(upd)
		activate(t, w.app, "", Refund{}, `[{"key":"people","when":{"field":"$request.kind","eq":"person"},"then":{"effect":"allow"}},`+
			`{"key":"flows","when":{"field":"$actor.id","in":["`+upd+`","`+pat+`"]},"then":{"effect":"allow"}}]`)
		w.activateVersion(uv)
		w.activateVersion(pv)
		rec := w.make("/refunds", `{"amount":7}`)
		w.edit("PATCH", rec, `{"amount":8}`)
		w.waitRuns(pat, 1)
		w.quiet()
		if runs := w.runsOf(upd, 0); len(runs) != 0 {
			t.Fatalf("a patch started the update flow: %v", runs)
		}
		w.edit("PUT", rec, `{"amount":9}`)
		w.waitRuns(upd, 1)
		w.quiet()
		if runs := w.runsOf(pat, 0); len(runs) != 1 {
			t.Errorf("a put started the patch flow: %v", runs)
		}
	})
}

// TestOneLiveRunPerRecord: while a run of the flow lives for a record a second event makes no run and logs one line; after it is done a run is
// made; two flows of one record have a run each.
//
//testhygiene:serial slog.SetDefault: it reads the process log
func TestOneLiveRunPerRecord(t *testing.T) {
	onPostgres(t, func(t *testing.T, mk appMaker) {
		lines := logged(t)
		w := newFlowWorld(t, mk)
		a, av := w.flow("a", trigDef(`{"type":"refund.patch"}`, "2s"))
		b, bv := w.flow("b", trigDef(`{"type":"refund.patch"}`, "2s"))
		activate(t, w.app, "", Refund{}, `[{"key":"people","when":{"field":"$request.kind","eq":"person"},"then":{"effect":"allow"}},`+
			`{"key":"flows","when":{"field":"$actor.id","in":["`+a+`","`+b+`"]},"then":{"effect":"allow"}}]`)
		w.activateVersion(av)
		w.activateVersion(bv)
		rec := w.make("/refunds", `{"amount":7}`)
		w.edit("PATCH", rec, `{"amount":8}`)
		w.waitRuns(a, 1)
		w.waitRuns(b, 1)
		w.edit("PATCH", rec, `{"amount":9}`) // while both live; edit ends the test on any answer but 200
		// a row not yet due by the database's clock, or a delivery waiting for its retry, is within two polls
		w.quiet()
		if runs := w.runsOf(a, 0); len(runs) != 1 || len(w.runsOf(b, 0)) != 1 {
			t.Fatalf("a second event made a run: %v", runs)
		}
		if n := lines("a run of the flow is live"); n != 2 { // one for each flow
			t.Errorf("%d log lines, want 2 (one for each flow)", n)
		}
		eventually(t, "the run of a is done", func() bool { runs := w.runsOf(a, 0); return len(runs) == 1 && runs[0]["status"] == fl.RunCompleted })
		w.edit("PATCH", rec, `{"amount":10}`)
		w.waitRuns(a, 2)
	})
}

// TestManualStartRefusals: a person's POST /flow_runs is refused 422 not_found for a record they cannot read, the same answer as for a record
// that is not there; 422 for a version not in force and for a record that fails the criteria, 403 with no create row; a good one makes a run.
func TestManualStartRefusals(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		fid, vid := w.flow("hand", trigDef(`{"type":"refund.update","criteria":{"field":"$input.amount","gt":100}}`, "1s"))
		w.rows(fid)
		rec := w.make("/refunds", `{"amount":7}`)
		big := w.make("/refunds", `{"amount":700}`)
		start := func(version, record string) (int, map[string]any) {
			return w.call("POST", "/flow_runs", `{"flow_version_id":"`+version+`","record_id":"`+record+`"}`)
		}
		if code, m := start(vid, big); code != 422 || !strings.Contains(m["detail"].(string)+toJSON(m["errors"]), "not_active") { // still a draft
			t.Errorf("a draft version: %d %v", code, m)
		}
		w.activateVersion(vid)
		if code, m := start(vid, rec); code != 422 || !strings.Contains(toJSON(m["errors"]), "criteria_not_met") {
			t.Errorf("criteria: %d %v", code, m)
		}
		hidden := w.make("/refunds", `{"amount":9000}`)
		activate(t, w.app, "", Refund{}, `[{"key":"hide","when":{"all":[{"field":"$request.action","eq":"get"},{"field":"amount","gt":8000}]},"then":{"effect":"deny"}},`+refundRows(fid)[1:])
		gone, nowhere := start(vid, hidden)
		code, absent := start(vid, "7c9e6679-7425-40de-944b-e07fc1f90ae7")
		if gone != 422 || code != 422 || !strings.Contains(toJSON(absent["errors"]), "unknown_reference") || absent["code"] != "hook_refused" {
			t.Errorf("a record that is not there: %d %v; unreadable: %d %v", code, absent, gone, nowhere)
		}
		for _, m := range []map[string]any{absent, nowhere} { // what differs by request only
			delete(m, "instance")
			delete(m, "request_id")
		}
		if toJSON(absent) != toJSON(nowhere) {
			t.Errorf("a record that may not be read is told from one that is not there:\n%v\n%v", nowhere, absent)
		}
		activate(t, w.app, "", Refund{}, refundRows(fid))
		code, m := start(vid, big)
		if code != 201 || m["record_id"] != big || m["started_by"] != "ann" {
			t.Fatalf("a good start: %d %v", code, m)
		}
		if got := w.ends(m["id"].(string)); got != fl.RunCompleted {
			t.Errorf("the run is %s", got)
		}
		activate(t, w.app, "", flowRun{}, `[{"key":"read","when":{"field":"$request.action","in":["get","list"]},"then":{"effect":"allow"}}]`)
		if code, m := start(vid, big); code != 403 {
			t.Errorf("no create row: %d %v", code, m)
		}
	})
}

// TestManualStartInputIsASnapshot: the input of a manual start is the starter's read of the record when the run is made; the record edited before
// the driver gets to the run changes nothing: the steps read the old value.
func TestManualStartInputIsASnapshot(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		mk1 := `{"stepId":"mk","operationId":"create_refund","requestBody":{"amount":"$input.amount"}}`
		fid, vid := w.flow("hand", `{"trigger":{"type":"refund.update"},"steps":[`+mk1+`]}`)
		w.rows(fid)
		w.activateVersion(vid)
		rec := w.make("/refunds", `{"amount":7}`)
		tuneOf(t).FlowStopped.Store(true)
		t.Cleanup(func() { tuneOf(t).FlowStopped.Store(false) })
		code, m := w.call("POST", "/flow_runs", `{"flow_id":"`+fid+`","record_id":"`+rec+`"}`)
		if code != 201 {
			t.Fatalf("start: %d %v", code, m)
		}
		if w.edit("PATCH", rec, `{"amount":8}`) != 200 { // between the POST and the delivery
			t.Fatal("edit")
		}
		w.quiet() // both rows delivered as nothing, so the runner cannot meet the manual drive below on the key
		tuneOf(t).FlowStopped.Store(false)
		run := m["id"].(string)
		if err := (&driver.Runner{Engine: w.app.flow, Ctx: w.app.carry(t.Context()), API: w.app.engineAPI, ID: run}).Drive(); err != nil {
			t.Fatal(err)
		}
		if in, _ := w.run(run)["input"].(map[string]any); in["amount"] != float64(7) {
			t.Errorf("the input of the run is %v, want the amount the starter read, 7", in)
		}
		var made []any
		for _, r := range w.refunds() {
			if r["id"] != rec {
				made = append(made, r["amount"])
			}
		}
		if len(made) != 1 || made[0] != float64(7) {
			t.Errorf("the step made refunds of %v, want one of 7", made)
		}
	})
}

// maskedRefundRows: a person reads a refund as the `fields` of starter show it and may do everything else; the flows of fids read it as those of
// flowSees show it.
func maskedRefundRows(fids []string, starter, flowSees string) string {
	get := func(key, who, fields string) string {
		return `{"key":"get-` + key + `","when":{"all":[` + who + `,{"field":"$request.action","eq":"get"}]},"then":{"effect":"allow","fields":` + fields + `}}`
	}
	person := `{"field":"$request.kind","eq":"person"}`
	flow := `{"field":"$actor.id","in":["` + strings.Join(fids, `","`) + `"]}`
	return "[" + get("person", person, starter) + "," + get("flow", flow, flowSees) + `,{"key":"people","when":{"all":[` + person +
		`,{"field":"$request.action","in":["create","list","update","patch","pay"]}]},"then":{"effect":"allow"}}]`
}

// TestManualStartInputIsMasked: the input of a manual start holds the fields that BOTH the starter's get and the flow account's get show: a field
// hidden from either is absent from the stored input, from the answer of the start and from every later read, and the criteria are judged on that
// input, so a hidden field is undetermined and its value is no oracle.
func TestManualStartInputIsMasked(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		fid, vid := w.flow("hand", trigDef(`{"type":"refund.update"}`, "1h"))
		cid, cv := w.flow("gated", trigDef(`{"type":"refund.update","criteria":{"field":"$input.amount","gt":100}}`, "1h"))
		w.activateVersion(vid)
		w.activateVersion(cv)
		grant := func(starter, flowSees string) {
			doc := tableOf(maskedRefundRows([]string{fid, cid}, starter, flowSees))
			doc["outputs"] = []any{map[string]any{"name": "effect", "values": []string{"deny", "allow"}}, map[string]any{"name": "fields", "type": "list"}}
			activateTable(t, w.app, "", Refund{}, doc)
		}
		start := func(version, record string) (int, map[string]any) {
			return w.call("POST", "/flow_runs", `{"flow_version_id":"`+version+`","record_id":"`+record+`"}`)
		}
		has := func(m map[string]any, k string) bool { _, ok := m[k]; return ok }

		grant(`["note","status"]`, `["amount","status"]`) // the starter's get hides the amount, the flow's hides the note
		rec := w.make("/refunds", `{"amount":700,"note":"n1"}`)
		if _, m := w.call("GET", "/refunds/"+rec, ""); has(m, "amount") || !has(m, "note") {
			t.Fatalf("the starter's get: %v", m)
		}
		code, m := start(vid, rec)
		in, _ := m["input"].(map[string]any)
		if code != 201 || has(in, "amount") || has(in, "note") || !has(in, "status") {
			t.Fatalf("a start with a field hidden from each side: %d %v", code, m)
		}
		if in, _ := w.run(m["id"].(string))["input"].(map[string]any); has(in, "amount") || has(in, "note") {
			t.Errorf("a later read of the run shows %v", in)
		}

		for _, seen := range [][2]string{{`["note","status"]`, `["amount","status"]`}, {`["amount","status"]`, `["note","status"]`}} { // the oracle, from either side
			grant(seen[0], seen[1])
			for _, amount := range []int{7, 700} {
				id := w.make("/refunds", `{"amount":`+itoa(amount)+`}`)
				if code, m := start(cv, id); code != 422 || !strings.Contains(toJSON(m["errors"]), "criteria_not_met") {
					t.Errorf("amount %d hidden (%v): %d %v, want 422 criteria_not_met whatever the value", amount, seen, code, m)
				}
			}
		}
		grant(`["amount","status"]`, `["amount","status"]`) // the control: neither side hides it, so the criteria read it
		if code, m := start(cv, w.make("/refunds", `{"amount":700}`)); code != 201 {
			t.Errorf("the amount shown to both: %d %v", code, m)
		}
		if code, m := start(cv, w.make("/refunds", `{"amount":7}`)); code != 422 || !strings.Contains(toJSON(m["errors"]), "criteria_not_met") {
			t.Errorf("a small amount shown to both: %d %v", code, m)
		}
	})
}

// TestManualStartBody: the body names exactly one of flow_id (the version in force of that flow) and flow_version_id, and the record: neither and
// both are 422 one_of, and the run made has both ids whichever was given.
func TestManualStartBody(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		fid, vid := w.flow("hand", trigDef(`{"type":"refund.update"}`, "1h"))
		other, ov := w.flow("other", trigDef(`{"type":"refund.update"}`, "1h"))
		draft, _ := w.flow("draft", trigDef(`{"type":"refund.update"}`, "1h")) // no version in force
		activate(t, w.app, "", Refund{}, `[{"key":"people","when":{"field":"$request.kind","eq":"person"},"then":{"effect":"allow"}},`+
			`{"key":"flows","when":{"field":"$actor.id","in":["`+fid+`","`+other+`"]},"then":{"effect":"allow"}}]`)
		w.activateVersion(vid)
		w.activateVersion(ov)
		a := make([]string, 3)
		for i := range a {
			a[i] = w.make("/refunds", `{"amount":7}`)
		}
		start := func(body string) (int, map[string]any) { return w.call("POST", "/flow_runs", body) }
		for name, body := range map[string]string{
			"neither": `{"record_id":"` + a[0] + `"}`,
			"both":    `{"flow_id":"` + fid + `","flow_version_id":"` + vid + `","record_id":"` + a[0] + `"}`,
		} {
			if code, m := start(body); code != 422 || !strings.Contains(toJSON(m["errors"]), "one_of") {
				t.Errorf("%s: %d %v", name, code, m)
			}
		}
		if code, m := start(`{"flow_id":"` + draft + `","record_id":"` + a[0] + `"}`); code != 422 || !strings.Contains(toJSON(m["errors"]), "not_active") {
			t.Errorf("a flow with no version in force: %d %v", code, m)
		}
		if code, m := start(`{"flow_id":"7c9e6679-7425-40de-944b-e07fc1f90ae7","record_id":"` + a[0] + `"}`); code != 422 || !strings.Contains(toJSON(m["errors"]), "unknown_reference") {
			t.Errorf("a flow that is not there: %d %v", code, m)
		}
		if runs := append(w.runsOf(fid, 0), append(w.runsOf(other, 0), w.runsOf(draft, 0)...)...); len(runs) != 0 {
			t.Errorf("a refused start made a run: %v", runs)
		}
		if code, m := start(`{"flow_id":"` + fid + `","record_id":"` + a[0] + `"}`); code != 201 || m["flow_id"] != fid || m["flow_version_id"] != vid {
			t.Errorf("the flow's version in force: %d %v", code, m)
		}
		if code, m := start(`{"flow_version_id":"` + ov + `","record_id":"` + a[1] + `"}`); code != 201 || m["flow_id"] != other || m["flow_version_id"] != ov {
			t.Errorf("a version: %d %v", code, m)
		}
	})
}

func toJSON(x any) string { b, _ := json.Marshal(x); return string(b) }

// TestSelfTriggerNeverFires: a flow whose steps would make its own event is refused at the save; a flow that writes the record its trigger is
// about, as another event, makes no run of itself.
func TestSelfTriggerNeverFires(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		fid := w.make("/flows", `{"name":"self"}`)
		code, _ := w.call("POST", "/flow_versions", `{"flow_id":"`+fid+`","definition":`+
			`{"trigger":{"type":"refund.create"},"steps":[`+stepMk+`]}}`)
		if code != 422 {
			t.Fatalf("a flow that creates what starts it: %d", code)
		}
		pid, pv := w.flow("payer", `{"trigger":{"type":"refund.update"},"steps":[{"stepId":"pay","operationId":"pay_refund","parameters":{"id":"$input.id"}}]}`)
		w.rows(pid)
		w.activateVersion(pv)
		rec := w.make("/refunds", `{"amount":7}`)
		w.edit("PUT", rec, `{"amount":8}`)
		w.waitRuns(pid, 1)
		w.quiet()
		if runs := w.runsOf(pid, 0); len(runs) != 1 {
			t.Errorf("%d runs", len(runs))
		}
		if paid, _ := paidRefunds(w); paid != 1 {
			t.Errorf("paid %d", paid)
		}
	})
}

var _ = context.Background

// TestOnePerRecordOfAnEngineRunIsTheFlows: the option of a run the engine makes is read from the flow in the transaction of the insert, whatever
// the body of the engine says: the owner may turn it on between the engine's read of the flow and the insert, and a run that did not ask for it
// must not go live then.
func TestOnePerRecordOfAnEngineRunIsTheFlows(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		for _, c := range []struct {
			name           string
			flowOn, bodyOn bool
		}{{"on", true, false}, {"off", false, true}} {
			fid := w.make("/flows", `{"name":"`+c.name+`","one_run_per_record":`+strconv.FormatBool(c.flowOn)+`}`)
			vid := w.make("/flow_versions", `{"flow_id":"`+fid+`","definition":`+trigDef(`{"type":"refund.update"}`, "1h")+`}`)
			body := `{"flow_id":"` + fid + `","flow_version_id":"` + vid + `","started_by":"bob","trigger_key":"k-` + c.name + `","one_run_per_record":` + strconv.FormatBool(c.bodyOn) + `}`
			code, _, b := apiReq(w.app.carry(t.Context()), w.app.engineAPI, "POST", "/flow_runs", body)
			var run struct {
				One bool `json:"one_run_per_record"`
			}
			if err := json.Unmarshal([]byte(b), &run); code != 201 || err != nil || run.One != c.flowOn {
				t.Errorf("a flow with the option %v and a body that says %v: %d %s", c.flowOn, c.bodyOn, code, b)
			}
		}
	})
}

// RT106 item 4b (G4): a flow whose trigger is core's approval.create starts its run when a vote is made, as for an app's resource: the run holds
// the vote as its record and its input, started by the voter, and ends. An AI employee's module wakes a task on a vote this way.
// Law: FlowTrigger.activated_then_fires
func TestAVoteStartsTheFlowOfApprovalCreate(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := worldOf(t, mk, []Interface{Refund{}}, append([]Option{withOpenFlowRules(), asAnnUnlessOwner}, seedTables(openTables()...)...)...)
		fid, vid := w.flow("on-vote", trigDef(`{"type":"approval.create"}`, "1s"))
		w.activateVersion(vid)
		req := w.make("/approval_requests", `{"operation":"create_refund","input":{"amount":5},"expires_at":"`+inAnHour()+`"}`)
		vote := w.make("/approvals", `{"approval_request_id":"`+req+`","verdict":"approve"}`)
		run := w.waitRuns(fid, 1)[0]
		if in, _ := run["input"].(map[string]any); run["record_id"] != vote || run["started_by"] != "ann" || in["id"] != vote || in["approval_request_id"] != req {
			t.Fatalf("the run of the vote: %v", run)
		}
		if got := w.ends(run["id"].(string)); got != fl.RunCompleted {
			t.Errorf("the run is %s", got)
		}
	})
}

// TestMoreThan200VersionsOfAnEventTypeAreAllRead: the versions in force of one event type are read page by page, never cut at one page: with 201 of
// them, the newest still makes its run.
func TestMoreThan200VersionsOfAnEventTypeAreAllRead(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		activate(t, w.app, "", Refund{}, `[{"key":"people","when":{"field":"$request.kind","eq":"person"},"then":{"effect":"allow"}},`+
			`{"key":"flows","when":{"field":"$request.kind","eq":"service"},"then":{"effect":"allow"}}]`)
		never := trigDef(`{"type":"refund.create","criteria":{"field":"$input.amount","gt":1000000}}`, "1h")
		for i := range 200 {
			_, v := w.flow("never"+strconv.Itoa(i), never)
			w.activateVersion(v)
		}
		last, v := w.flow("last", trigDef(`{"type":"refund.create"}`, "1h")) // the 201st, the newest
		w.activateVersion(v)
		w.make("/refunds", `{"amount":7}`)
		if runs := w.waitRuns(last, 1); len(runs) != 1 {
			t.Errorf("the newest of 201 versions made %d runs", len(runs))
		}
	})
}
