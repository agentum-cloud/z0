// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestFlowSeedOpens: the first tables of an app that has owners open the five flow resources as the draft says: the owner reads and authors flows and
// versions, activates one, starts a run by hand and reads runs, steps and waits, and writes the last two never; anyone else is refused on every road;
// an app with no decision tables (no owner, no seed) has all five closed, the owner of the other app included.
func TestFlowSeedOpens(t *testing.T) {
	onBothStores(t, func(t *testing.T, mk appMaker) {
		_, ts := mk(t, []Interface{Chargeback{}}, owned, asTestActor) // no withOpenFlowRules: the flow tables are the core seed's alone
		as := func(who, method, path, body string, h ...string) (int, string) {
			code, _, b := hdo(t, method, ts.URL+path, body, append([]string{"X-Test-Actor", who}, h...)...)
			return code, b
		}
		owner := tableOwner + ":person"
		made := func(path, body string) string {
			t.Helper()
			code, b := as(owner, "POST", path, body)
			var r struct{ ID string }
			if err := json.Unmarshal([]byte(b), &r); code != 201 || err != nil {
				t.Fatalf("the owner makes %s: %d %s", path, code, b)
			}
			return r.ID
		}
		fid := made("/flows", `{"name":"seeded"}`)
		vid := made("/flow_versions", `{"flow_id":"`+fid+`","definition":{"steps":[{"stepId":"hold","delay":"1h"}]}}`)
		code, b := as(owner, "GET", "/flow_versions/"+vid, "")
		if code != 200 {
			t.Fatalf("the owner reads a version: %d %s", code, b)
		}
		_, h, _ := hdo(t, "GET", ts.URL+"/flow_versions/"+vid, "", "X-Test-Actor", owner)
		if code, b := as(owner, "POST", "/flow_versions/"+vid+"/activate", "", "If-Match", h.Get("ETag")); code != 200 {
			t.Fatalf("the owner activates: %d %s", code, b)
		}
		run := made("/flow_runs", `{"flow_id":"`+fid+`","flow_version_id":"`+vid+`"}`)
		for _, p := range []string{"/flows", "/flow_versions", "/flow_runs/" + run, "/flow_steps", "/flow_waits"} {
			if code, b := as(owner, "GET", p, ""); code != 200 {
				t.Errorf("the owner reads %s: %d %s", p, code, b)
			}
		}
		// runs, steps and waits are the engine's: the owner reads them and writes none (a run moves only by a row an app adds)
		for _, c := range []struct{ path, body string }{
			{"/flow_steps", `{"flow_run_id":"` + run + `","node":"hold","try":1}`},
			{"/flow_waits", `{"flow_run_id":"` + run + `","node":"w","try":1,"resource":"chargeback","target_id":"` + run + `","until":{},"deadline":"2026-12-07T00:00:00Z","deadline_kind":"duration"}`},
		} {
			if code, b := as(owner, "POST", c.path, c.body); code != 403 {
				t.Errorf("the owner makes %s: %d %s", c.path, code, b)
			}
		}
		for _, mv := range []string{"retry", "pause", "resume", "compensate", "terminate"} { // a move is a row an app adds; retry and resume are refused by the state first
			want := 403
			if mv == "retry" || mv == "resume" {
				want = 422 // the run is running: the state refuses before the rows are asked
			}
			if code, b := as(owner, "POST", "/flow_runs/"+run+"/"+mv, "", "If-Match", `"1"`); code != want {
				t.Errorf("the owner asks %s: %d %s, want %d", mv, code, b, want)
			}
		}
		if _, b := as(owner, "GET", "/flow_runs/"+run, ""); !strings.Contains(b, `"status":"running"`) {
			t.Errorf("a move changed the run: %s", b)
		}
		for _, p := range []string{"/flows", "/flow_versions", "/flow_runs", "/flow_steps", "/flow_waits", "/flows/" + fid, "/flow_runs/" + run} {
			if code, _ := as("eve:person", "GET", p, ""); code != 403 {
				t.Errorf("another person reads %s: %d", p, code)
			}
		}
		if code, _ := as("eve:person", "POST", "/flows", `{"name":"other"}`); code != 403 {
			t.Errorf("another person makes a flow: %d", code)
		}

		_, ts2 := mk(t, []Interface{Chargeback{}}, asTestActor) // no decision tables: nothing is seeded
		for _, p := range []string{"/flows", "/flow_versions", "/flow_runs", "/flow_steps", "/flow_waits"} {
			if code, _, b := hdo(t, "GET", ts2.URL+p, "", "X-Test-Actor", owner); code != 403 || strings.Contains(b, `"id"`) {
				t.Errorf("an app with no tables opens %s to the owner: %d %s", p, code, b)
			}
		}
	})
}
