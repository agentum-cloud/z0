// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestAnOldNameOfTheFlowEngineIsRefused: a name the flow engine no longer has (CHANGELOG, v0.5.0, Breaking) is a fault that names it, in the rows of a
// table, in a filter of a list and in the body of an action: never a row or a filter that matches nothing. The new name beside it is taken.
func TestAnOldNameOfTheFlowEngineIsRefused(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newAuthWorld(t, mk)
		row := func(when string) string { return `[{"key":"r","when":` + when + `,"then":{"effect":"allow"}}]` }
		for _, c := range []struct{ resource, old, now string }{
			{"flow_run", `{"field":"why","eq":"driver"}`, `{"field":"incident_code","eq":"driver"}`},
			{"flow_run", `{"field":"undoing","eq":true}`, `{"field":"compensation_started","eq":true}`},
			{"flow_run", `{"field":"one_per_record","eq":true}`, `{"field":"one_run_per_record","eq":true}`},
			{"flow_run", `{"field":"status","eq":"done"}`, `{"field":"status","eq":"completed"}`},
			{"flow_run", `{"field":"status","in":["running","done"]}`, `{"field":"status","in":["running","completed"]}`},
			{"flow_wait", `{"field":"target_id","eq":"x"}`, `{"field":"record_id","eq":"x"}`},
			{"flow_wait", `{"field":"woken_by","ne":null}`, `{"field":"wake_event_id","ne":null}`},
			{"flow_wait", `{"field":"status","eq":"timeout"}`, `{"field":"status","eq":"timed_out"}`},
		} {
			if code, b := w.saveRows(c.resource, row(c.old)); code != 422 || !strings.Contains(b, "/rows/0/when") {
				t.Errorf("a row of %s with %s: %d %s", c.resource, c.old, code, b)
			}
			if code, b := w.saveRows(c.resource, row(c.now)); code != 201 {
				t.Errorf("a row of %s with %s: %d %s", c.resource, c.now, code, b)
			}
		}
		// in the where of what a table counts too: a deny row on the count would never fire
		for _, c := range []struct{ resource, old, now string }{{"flow_run", "done", "completed"}, {"flow_wait", "timeout", "timed_out"}} {
			save := func(status string) (int, string) {
				table := tableOf(`[{"key":"r","when":{"field":"$input.n","gt":0},"then":{"effect":"deny"}}]`)
				table["inputs"] = json.RawMessage(`[{"name":"n","value":{"count":{"resource":"` + c.resource + `","where":{"field":"status","eq":"` + status + `"}}}}]`)
				return w.saveTable("flow_run", table)
			}
			if code, b := save(c.old); code != 422 || !strings.Contains(b, `"bad_value"`) || !strings.Contains(b, "/inputs/0/value") {
				t.Errorf("a count of %s with status %s: %d %s", c.resource, c.old, code, b)
			}
			if code, b := save(c.now); code != 201 {
				t.Errorf("a count of %s with status %s: %d %s", c.resource, c.now, code, b)
			}
		}
		for old, now := range map[string]string{
			"/flow_runs?status=done":        "/flow_runs?status=completed",
			"/flow_waits?status=timeout":    "/flow_waits?status=timed_out",
			"/flow_waits?target_id=" + recA: "/flow_waits?record_id=" + recA,
		} {
			if code, _, b := w.as("ann", "GET", old, ""); code != 400 {
				t.Errorf("GET %s: %d %s", old, code, b)
			}
			if code, _, b := w.as("ann", "GET", now, ""); code != 200 {
				t.Errorf("GET %s: %d %s", now, code, b)
			}
		}
		fid, vid := w.flow("hold", defOf(`{"stepId":"hold","delay":"1h"}`))
		run := w.start(fid, vid, "bob", "", "k1")
		body := `{"status":"incident","why":"driver"}`
		if code, _, b := apiReq(w.app.carry(t.Context()), w.app.engineAPI, "PATCH", "/flow_runs/"+run, body, "If-Match", w.etag("/flow_runs/"+run), "Content-Type", "application/merge-patch+json"); code != 400 || !strings.Contains(b, `"/why"`) {
			t.Errorf("the engine's own patch with %s: %d %s", body, code, b)
		}
		if code, _, b := w.as("ann", "POST", "/flow_runs/"+run+"/settle", `{"settled":{"node":"hold","landed":false}}`, "If-Match", w.etag("/flow_runs/"+run)); code != 400 || !strings.Contains(b, `"/settled"`) {
			t.Errorf("a settle with the body of before: %d %s", code, b)
		}
	})
}
