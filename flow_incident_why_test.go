// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"net/http"
	"strings"
	"testing"

	fl "github.com/agentum-cloud/z0/internal/flow"
)

// An incident run says why (docs/flow.md, "An incident"): the run keeps the step it stopped at (node) and the code (why), and a call refused before
// it was sent leaves a failed row of its step.

// noReadsRows lets a person do everything and the flow make and pay, but never read: its read of the record of a call is refused.
func noReadsRows(grant string) string {
	return `[{"key":"people","when":{"field":"$request.kind","eq":"person"},"then":{"effect":"allow"}},` +
		`{"key":"flow","when":{"all":[{"field":"$actor.id","eq":"` + grant + `"},{"field":"$request.action","in":["create","pay"]}]},"then":{"effect":"allow"}}]`
}

// refusedRow is the one failed row a call refused before it was sent leaves, with its code and no effect.
func refusedRow(t *testing.T, w *flowWorld, run, node, code string) {
	t.Helper()
	rows := w.stepRows(run, node)
	if len(rows) != 1 || rows[0]["status"] != fl.StepFailed || rows[0]["try"] != float64(1) || codeOf(rows[0]) != code {
		t.Fatalf("the rows of %s: %v, want one failed row with %s", node, rows, code)
	}
	if out, _ := rows[0]["outcome"].(map[string]any); len(out) != 1 || out["no"].(map[string]any)["status"] == nil {
		t.Errorf("the outcome keeps %v", out)
	}
}

func says(t *testing.T, w *flowWorld, run, node, why string) {
	t.Helper()
	if r := w.run(run); r["status"] != fl.RunIncident || r["node"] != nilIfEmpty(node) || r["incident_code"] != why {
		t.Errorf("the run says %v at %v (status %v), want %s at %q", r["incident_code"], r["node"], r["status"], why, node)
	}
}

func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// TestIncidentNotAllowedSaysWhy (the trial's Case B): the rules refuse the call: the run is an incident at the step with why not_allowed, the step has
// ONE failed row, try 1, and nothing was sent. The retry clears both, makes try 2 (the failed row stays), and with the rules restored the run is done.
func TestIncidentNotAllowedSaysWhy(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		w.rows("")
		fid, vid := w.flow("refund", defOf(mkStep))
		run := w.start(fid, vid, "bob", "", "k1")
		if got := w.ends(run); got != fl.RunIncident {
			t.Fatalf("%s", got)
		}
		says(t, w, run, "mk", fl.IncidentNotAllowed)
		refusedRow(t, w, run, "mk", fl.IncidentNotAllowed)
		if n := len(w.refunds()); n != 0 {
			t.Errorf("%d refunds were made", n)
		}
		w.rows(fid)
		if code := w.move(run, "retry"); code != 200 {
			t.Fatalf("retry: %d", code)
		}
		eventually(t, "the run is done", func() bool { return w.run(run)["status"] == fl.RunCompleted })
		rows := w.stepRows(run, "mk")
		if len(rows) != 2 || rows[0]["status"] != fl.StepFailed || rows[1]["try"] != float64(2) || rows[1]["status"] != fl.StepCompleted {
			t.Errorf("the rows of the step: %v", rows)
		}
		if r := w.run(run); r["node"] != nil || r["incident_code"] != nil {
			t.Errorf("the retry left %v at %v", r["incident_code"], r["node"])
		}
	})
}

// TestIncidentReadRefusedSaysWhy: the account of the run may not read the record the call acts on: why is read_refused, one failed row, nothing sent.
func TestIncidentReadRefusedSaysWhy(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		id := w.make("/refunds", `{"amount":40}`)
		fid, vid := w.flow("refund", defOf(payStep(id)))
		activate(t, w.app, "", Refund{}, noReadsRows(fid))
		run := w.start(fid, vid, "bob", "", "k1")
		if got := w.ends(run); got != fl.RunIncident {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
		says(t, w, run, "pay", fl.IncidentReadRefused)
		refusedRow(t, w, run, "pay", fl.IncidentReadRefused)
		if _, m := w.call("GET", "/refunds/"+id, ""); m["status"] != "open" {
			t.Errorf("the refund is %v", m["status"])
		}
	})
}

// TestIncidentOfASentRefusalSaysItsCode: a call that was sent and refused 409 precondition_failed, with no `expect`: why is that code.
func TestIncidentOfASentRefusalSaysItsCode(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		tapPay(t, http.StatusConflict, "precondition_failed")
		w := newFlowWorld(t, mk)
		fid, vid := w.flow("refund", defT(stepMk, stepPayMk))
		w.rows(fid)
		run := w.startIn(map[string]any{"amount": 1}, fid, vid, "bob", "", "k1")
		if got := w.ends(run); got != fl.RunIncident {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
		says(t, w, run, "pay", "precondition_failed")
		if statusOf(w, run, "mk") != fl.StepCompleted {
			t.Errorf("rows %v", w.steps(run))
		}
	})
}

// TestIncidentOfTheEnginesOwnReasons: a `when`, a value and an `end` that cannot be computed say their constant and the step.
func TestIncidentOfTheEnginesOwnReasons(t *testing.T) {
	t.Parallel()
	look := `{"stepId":"look","when":{"field":"$steps.hold.hs","eq":"open"},"operationId":"create_refund","requestBody":{"amount":3}}`
	pay := `{"stepId":"pay","operationId":"pay_refund","parameters":{"id":"$steps.hold.hid"}}`
	fin := `{"stepId":"fin","operationId":"create_refund","requestBody":{"amount":3},"end":{"field":"$steps.hold.hs","eq":"open"}}`
	for _, c := range []struct{ name, def, node, why string }{
		{"when", defT(stepHold, look), "look", fl.IncidentWhen},
		{"value", defT(stepHold, pay), "pay", fl.IncidentValue},
		{"end", defT(stepHold, fin), "fin", fl.IncidentEnd},
	} {
		t.Run(c.name, func(t *testing.T) {
			onPostgres(t, func(t *testing.T, mk appMaker) {
				w := newFlowWorld(t, mk)
				fid, vid := w.flow("refund", c.def)
				w.rows(fid)
				run := w.startIn(map[string]any{"amount": 50}, fid, vid, "bob", "", "k1")
				if got := w.ends(run); got != fl.RunIncident {
					t.Fatalf("%s: %v", got, w.steps(run))
				}
				says(t, w, run, c.node, c.why)
			})
		})
	}
}

// TestIncidentOfTheDriverHasNoNode: a driver that panics for a run makes it an incident with why driver and no step.
func TestIncidentOfTheDriverHasNoNode(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		tap(t, func(next http.Handler, w http.ResponseWriter, r *http.Request) {
			if r.Method == "GET" && strings.HasPrefix(r.URL.Path, "/flow_steps") {
				panic("the driver fails")
			}
			next.ServeHTTP(w, r)
		})
		w := newFlowWorld(t, mk)
		fid, vid := w.flow("refund", defOf(mkStep))
		w.rows(fid)
		run := w.start(fid, vid, "bob", "", "k1")
		if got := w.ends(run); got != fl.RunIncident {
			t.Fatalf("%s", got)
		}
		says(t, w, run, "", fl.IncidentDriver)
	})
}

// TestARefusedCallIsNeverKept: a save refuses `expect` of a code of a call refused before it was sent (the list of codes a step may expect is closed),
// and a row of such a call is never "kept" whatever `expect` lists, so a flow never walks past a call the rules refused.
func TestARefusedCallIsNeverKept(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		fid := w.make("/flows", `{"name":"refund"}`)
		body := `{"flow_id":"` + fid + `","definition":` + defOf(`{"stepId":"mk","operationId":"create_refund","requestBody":{"amount":40},"expect":["not_allowed"]}`) + `}`
		if code, m := w.call("POST", "/flow_versions", body); code != 422 || !strings.Contains(toJSON(m), "bad_code") {
			t.Errorf("a save that expects not_allowed: %d %v", code, m)
		}
		for _, gone := range []string{"stale_record", "not_dead"} { // core no longer answers either, so a step may not expect it
			if code, m := w.call("POST", "/flow_versions", strings.Replace(body, "not_allowed", gone, 1)); code != 422 || !strings.Contains(toJSON(m), "bad_code") {
				t.Errorf("a save that expects %s: %d %v", gone, code, m)
			}
		}
	}) // a row of such a call is never kept: internal/flow TestARefusedCallIsNeverKept
}

// TestNoClientWritesWhyOrNode: a patch or a move that writes node or why is refused; the engine's rows are the only writer.
func TestNoClientWritesWhyOrNode(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		w.rows("")
		fid, vid := w.flow("refund", defOf(mkStep))
		run := w.start(fid, vid, "bob", "", "k1")
		if got := w.ends(run); got != fl.RunIncident {
			t.Fatalf("%s", got)
		}
		for _, body := range []string{`{"incident_code":"mine"}`, `{"node":"elsewhere"}`} {
			if code, _ := w.call("PATCH", "/flow_runs/"+run, body, "If-Match", w.etag("/flow_runs/"+run), "Content-Type", "application/merge-patch+json"); code < 400 {
				t.Errorf("patch %s: %d", body, code)
			}
		}
		says(t, w, run, "mk", fl.IncidentNotAllowed)
	})
}

// TestTerminateKeepsWhy: a terminated run keeps the pair, the record of why it ended.
func TestTerminateKeepsWhy(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		w.rows("")
		fid, vid := w.flow("refund", defOf(mkStep))
		run := w.start(fid, vid, "bob", "", "k1")
		if got := w.ends(run); got != fl.RunIncident {
			t.Fatalf("%s", got)
		}
		if code := w.move(run, "terminate"); code != 200 {
			t.Fatalf("terminate: %d", code)
		}
		if r := w.run(run); r["status"] != fl.RunTerminated || r["node"] != "mk" || r["incident_code"] != fl.IncidentNotAllowed {
			t.Errorf("the terminated run: %v", r)
		}
	})
}

// TestStepHookAdmitsOnlyTheRefusalCodes: the engine may make a failed row of a call refused before it was sent; a failed create with any other code, or
// with a code of the list and no status, is refused.
func TestStepHookAdmitsOnlyTheRefusalCodes(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		fid, vid := w.flow("refund", defOf(mkStep))
		tuneOf(t).FlowStopped.Store(true)
		t.Cleanup(func() { tuneOf(t).FlowStopped.Store(false) })
		run := w.start(fid, vid, "bob", "", "k1")
		ctx := w.app.carry(t.Context())
		for i, c := range []struct {
			no   string
			want int
		}{
			{`{"status":403,"code":"not_allowed"}`, 201},
			{`{"status":403,"code":"anything_else"}`, 422},
			{`{"code":"not_allowed"}`, 422},
			{`{"status":403,"code":"not_allowed","note":"x"}`, 422},
			// 19.8: the row of the target's table that refused, and the match's mark with it
			{`{"status":403,"code":"not_allowed","row":"locked"}`, 201},
			{`{"status":403,"code":"not_allowed","row":"locked","expected":true}`, 201},
			{`{"status":403,"code":"read_refused","row":"locked"}`, 422},
			{`{"status":403,"code":"not_allowed","row":""}`, 422},
			{`{"status":403,"code":"not_allowed","expected":true}`, 422},
			{`{"status":403,"code":"not_allowed","row":"locked","expected":false}`, 422},
		} {
			body := `{"flow_run_id":"` + run + `","node":"mk","try":` + itoa(i+1) + `,"status":"failed","outcome":{"no":` + c.no + `},` + decidedNow + `}`
			if code, _, b := apiReq(ctx, w.app.engineAPI, "POST", "/flow_steps", body); code != c.want {
				t.Errorf("%s: %d %s, want %d", c.no, code, b, c.want)
			}
		}
	})
}
