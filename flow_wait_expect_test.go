// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"slices"
	"testing"
	"time"

	fl "github.com/agentum-cloud/z0/internal/flow"
)

// 18.55: a wait that lists expect: ["wait_timeout"] goes on after its timeout, and the next step's `when` reads $steps.<wait>.code (docs/flow.md,
// "Waiting"): NULL when the wait matched, "wait_timeout" when it timed out.

const (
	afterTimeout = `{"stepId":"late","when":{"field":"$steps.approval.code","ne":null},"operationId":"create_refund","requestBody":{"amount":41}}`
	afterMatched = `{"stepId":"fine","when":{"field":"$steps.approval.code","eq":null},"operationId":"create_refund","requestBody":{"amount":42}}`
)

// waitExpectDef is waitDef with expect on the wait, and the two branches after it: a refund of 41 once it timed out, one of 42 once it matched.
func waitExpectDef(until, timeout string) string {
	return `{"trigger":{"type":"refund.patch"},"steps":[{"stepId":"approval","expect":["wait_timeout"],"wait":{"record":{"resource":"refund","id":"$input.id"},"until":` +
		until + `,"timeout":"` + timeout + `"}},` + afterTimeout + `,` + afterMatched + `]}`
}

// amounts are the amounts of the refunds, sorted: 100 is the record waited for, 41 and 42 the effects of the two branches.
func (w *flowWorld) amounts() []float64 {
	var out []float64
	for _, r := range w.refunds() {
		a, _ := r["amount"].(float64)
		out = append(out, a)
	}
	slices.Sort(out)
	return out
}

// TestWaitTimeoutExpectedGoesOn (Lean wait_timeout_expected_goes_on): the wait times out, its row is failed wait_timeout, the run goes on: the step
// that reads code ne null is sent, the one that reads eq null is skipped, and the run is done.
func TestWaitTimeoutExpectedGoesOn(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		w := newFlowWorld(t, mk)
		rec := w.refund(`{"amount":100}`)
		_, run := w.waitOn(waitExpectDef(paidUntil, "1s"), rec)
		if got := w.ends(run); got != fl.RunCompleted {
			t.Fatalf("%s: %v %v", got, w.steps(run), w.waits(run))
		}
		st := w.steps(run)
		if w.waitStatus(run) != fl.WaitTimedOut || st["approval"]["status"] != fl.StepFailed || codeOf(st["approval"]) != fl.IncidentWaitTimeout ||
			st["late"]["status"] != fl.StepCompleted || st["fine"]["status"] != fl.StepSkipped {
			t.Errorf("the wait %v, the steps %v", w.waits(run), st)
		}
		if got := w.amounts(); !slices.Equal(got, []float64{41, 100}) {
			t.Errorf("the refunds: %v", got)
		}
	})
}

// eqTimeoutDef (F9) is a wait that expects wait_timeout and a step that runs when its code is equal to "wait_timeout": a refund of 43.
func eqTimeoutDef(timeout string) string {
	return `{"trigger":{"type":"refund.patch"},"steps":[{"stepId":"approval","expect":["wait_timeout"],"wait":{"record":{"resource":"refund","id":"$input.id"},"until":` +
		paidUntil + `,"timeout":"` + timeout + `"}},` +
		`{"stepId":"late_eq","when":{"field":"$steps.approval.code","eq":"wait_timeout"},"operationId":"create_refund","requestBody":{"amount":43}}]}`
}

// TestWaitCodeEqualsWaitTimeout (F9): after a timeout the step with `eq "wait_timeout"` runs. After a matched wait the code is NULL, and NULL eq a
// string is unknown, so the `when` is the incident when_unknown at that step, nothing sent (the reviewer's incident: say `eq null` or `ne` to
// branch on a wait that may have matched).
func TestWaitCodeEqualsWaitTimeout(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		w := newFlowWorld(t, mk)
		rec := w.refund(`{"amount":100}`)
		_, run := w.waitOn(eqTimeoutDef("1s"), rec)
		if got := w.ends(run); got != fl.RunCompleted || w.steps(run)["late_eq"]["status"] != fl.StepCompleted || !slices.Equal(w.amounts(), []float64{43, 100}) {
			t.Errorf("after a timeout: the run is %s, the step late_eq %v, the refunds %v", got, w.steps(run)["late_eq"]["status"], w.amounts())
		}
	})
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		rec := w.refund(`{"amount":100}`)
		w.pay(rec)
		_, run := w.waitOn(eqTimeoutDef("1h"), rec)
		if got := w.ends(run); got != fl.RunIncident {
			t.Fatalf("after a matched wait: %s, the steps %v", got, w.steps(run))
		}
		if r := w.run(run); r["incident_code"] != fl.IncidentWhen || r["node"] != "late_eq" || !slices.Equal(w.amounts(), []float64{100}) {
			t.Errorf("the incident is %v at %v, the refunds %v: want when_unknown at late_eq and no refund", r["incident_code"], r["node"], w.amounts())
		}
	})
}

// TestWaitMatchedKeepsNoCode (Lean wait_matched_no_code): a matched wait that lists expect has no code: the eq null step runs, the ne null step
// is skipped.
func TestWaitMatchedKeepsNoCode(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		rec := w.refund(`{"amount":100}`)
		w.pay(rec)
		_, run := w.waitOn(waitExpectDef(paidUntil, "1h"), rec)
		if got := w.ends(run); got != fl.RunCompleted {
			t.Fatalf("%s: %v %v", got, w.steps(run), w.waits(run))
		}
		st := w.steps(run)
		if st["approval"]["status"] != fl.StepCompleted || st["late"]["status"] != fl.StepSkipped || st["fine"]["status"] != fl.StepCompleted {
			t.Errorf("the steps %v", st)
		}
		if got := w.amounts(); !slices.Equal(got, []float64{42, 100}) {
			t.Errorf("the refunds: %v", got)
		}
	})
}

// TestWaitDeadlinePastExpected: a deadline already past when the wait is made is a timeout at once, and with expect the run goes on at once.
func TestWaitDeadlinePastExpected(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := deadlineWorld(t, mk)
		def := `{"trigger":{"type":"promise.create"},"steps":[{"stepId":"approval","expect":["wait_timeout"],"wait":{"record":{"resource":"promise","id":"$input.id"},"until":` +
			noteOK + `,"deadline":"$input.promised_at"}},` + afterTimeout + `,` + afterMatched + `]}`
		_, run, _ := w.promiseRun(def, `{"note":"x","promised_at":"`+fromNow(-time.Hour)+`"}`)
		if got := w.ends(run); got != fl.RunCompleted || w.waitStatus(run) != fl.WaitTimedOut {
			t.Fatalf("the run is %s, the waits %v, the steps %v", got, w.waits(run), w.steps(run))
		}
		if st := w.steps(run); st["late"]["status"] != fl.StepCompleted || st["fine"]["status"] != fl.StepSkipped {
			t.Errorf("the steps %v", st)
		}
	})
}

// TestWaitRecordGoneStaysIncident: expect lists wait_timeout only: a record that is deleted while the run waits is still an incident, and neither
// branch is sent.
func TestWaitRecordGoneStaysIncident(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		w := newFlowWorld(t, mk)
		rec := w.refund(`{"amount":100}`)
		_, run := w.waitOn(waitExpectDef(paidUntil, "1h"), rec)
		eventually(t, "the wait is made", func() bool { return w.waitStatus(run) == fl.WaitWaiting })
		if code, _, b := hdo(t, "DELETE", w.base+"/refunds/"+rec, "", "If-Match", w.etag("/refunds/"+rec)); code != 204 && code != 200 {
			t.Fatalf("DELETE: %d %s", code, b)
		}
		if got := w.ends(run); got != fl.RunIncident {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
		st := w.steps(run)
		if w.waitStatus(run) != fl.WaitGone || codeOf(st["approval"]) != fl.IncidentWaitRecordGone || st["late"] != nil || st["fine"] != nil {
			t.Errorf("the wait %v, the steps %v", w.waits(run), st)
		}
	})
}
