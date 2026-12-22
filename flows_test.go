// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	fl "github.com/agentum-cloud/z0/internal/flow"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/pgtest"
)

// flowResources are the seven resources the flow engine keeps its records in, by name.
var flowResources = []string{"flow", "flow_version", "flow_run", "flow_step", "flow_wait", "flow_scan", "flow_task"}

// withOpenFlowRules opens the named flow resources (all seven when none is named) to every request: an allow-all table each, put beside the
// seed the options before it gave.
func withOpenFlowRules(names ...string) Option {
	if len(names) == 0 {
		names = flowResources
	}
	return func(c *config) {
		var ts []map[string]any
		for _, r := range names {
			ts = append(ts, map[string]any{"name": "allow-" + r, "resource": r, "table": tableOf("[" + allowRow + "]")})
		}
		b, _ := json.Marshal(ts)
		WithSeed(b)(c)
	}
}

// asAnn makes every request of a test app come from the person ann: the hooks of core's rows ask the rules about an actor.
var asAnn = WithMiddleware(func(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r.WithContext(model.WithActor(r.Context(), model.Actor{ID: "ann", Kind: KindPerson})))
	})
})

// TestASettlerFitsTheStepRow: the step row records who settled it as the run records who started it: settled_by is as wide as started_by (an
// actor id; an OpenID subject is at most 255 characters), and settled_kind, 40 characters in the OpenAPI document, holds every kind of principal.
func TestASettlerFitsTheStepRow(t *testing.T) {
	t.Parallel()
	width := func(fs []Field, name string) int {
		t.Helper()
		for _, f := range fs {
			if m, _, err := f.build(); err == nil && m.Name == name {
				return m.MaxLength
			}
		}
		t.Fatalf("no field %s", name)
		return 0
	}
	by, started, kind := width(flowStep{}.Fields(), fl.FieldSettledBy), width(flowRun{}.Fields(), "started_by"), width(flowStep{}.Fields(), fl.FieldSettledKind)
	if by != started || by != 255 || kind != 40 {
		t.Errorf("settled_by %d, started_by %d, settled_kind %d; want 255, 255, 40", by, started, kind)
	}
	for _, k := range []model.Kind{model.KindPerson, model.KindAgent, model.KindService} {
		if len(k) > kind {
			t.Errorf("the kind %s does not fit settled_kind", k)
		}
	}
}

// TestFlowResourcesClosed: the seven flow resources are core's, and with no table in force every road to them is 403, whichever the method.
func TestFlowResourcesClosed(t *testing.T) {
	t.Parallel()
	_, ts := postgresApp(t, []Interface{Bare{}})
	id := "5b7c0f0e-3a0e-4f35-9d1a-0d6a3a4f9a11"
	for plural, c := range map[string]struct {
		moves []string
		body  string
	}{
		"flows":         {[]string{"activate"}, `{"name":"a"}`},
		"flow_versions": {nil, `{"flow_id":"` + id + `","definition":{}}`},
		"flow_runs":     {[]string{"retry", "pause", "resume", "compensate", "terminate", "settle"}, `{"flow_id":"` + id + `","flow_version_id":"` + id + `"}`},
		"flow_steps":    {nil, `{"flow_run_id":"` + id + `","node":"n","try":1,` + decidedNow + `}`},
		"flow_waits":    {nil, `{"flow_run_id":"` + id + `","node":"w","try":1,"resource":"wicket","record_id":"` + id + `","until":{},"deadline":"2026-12-07T00:00:00Z","deadline_kind":"duration",` + decidedNow + `}`},
		"flow_scans":    {nil, `{"flow_version_id":"` + id + `"}`},
		"flow_tasks":    {nil, `{"flow_id":"` + id + `","schedule_started_at":"2026-12-07T00:00:00Z","due_at":"2026-12-07T01:00:00Z"}`},
	} {
		moves := c.moves
		roads := []struct{ method, path, body string }{
			{"GET", "/" + plural, ""}, {"GET", "/" + plural + "/" + id, ""}, {"POST", "/" + plural, c.body}, {"PUT", "/" + plural + "/" + id, c.body},
			{"PATCH", "/" + plural + "/" + id, `{"node":"a"}`}, {"DELETE", "/" + plural + "/" + id, ""}, {"POST", "/" + plural + "/" + id + "/restore", ""},
		}
		for _, m := range moves {
			roads = append(roads, struct{ method, path, body string }{"POST", "/" + plural + "/" + id + "/" + m, ""})
		}
		for _, r := range roads {
			h := []string{"If-Match", `"1"`}
			if r.method == "PATCH" {
				h = append(h, "Content-Type", "application/merge-patch+json")
			}
			code, _, body := hdo(t, r.method, ts.URL+r.path, r.body, h...)
			// a road to a record that is not there may answer 404 (no table can have made one), never a record
			byID := strings.Contains(r.path, id) && r.method != "GET"
			// an immutable version has no road to write it (RT98): the method is not taken
			noRoad := (plural == "flow_versions" || plural == "flow_tasks") && (r.method == "PUT" || r.method == "PATCH") && code == 405
			if code != 403 && !noRoad && (!byID || code != 404) || strings.Contains(body, `"id":"`) {
				t.Errorf("%s %s: %d %.200s, want 403", r.method, r.path, code, body)
			}
		}
	}
}

// (RT98: TestVersionLifeShared is gone with the status, the retire and the discard; versions_test.go pins the immutable version and the activate
// of the parent, for decisions and for flows.)

// apiReq is one request through the api of a handler; it returns the status, the headers and the body.
func apiReq(ctx context.Context, api http.Handler, method, path, body string, h ...string) (int, http.Header, string) {
	req := httptest.NewRequestWithContext(ctx, method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for i := 0; i < len(h); i += 2 {
		req.Header.Set(h[i], h[i+1])
	}
	w := httptest.NewRecorder()
	api.ServeHTTP(w, req)
	return w.Code, w.Header(), w.Body.String()
}

// flowFixture makes a flow and a version of it, as ann.
func flowFixture(t *testing.T, base, name string) (flow, version string) {
	t.Helper()
	made := func(path, body string) string {
		code, _, b := hdo(t, "POST", base+path, body)
		var r struct{ ID string }
		if err := json.Unmarshal([]byte(b), &r); code != 201 || err != nil {
			t.Fatalf("POST %s: %d %s", path, code, b)
		}
		return r.ID
	}
	flow = made("/flows", `{"name":"`+name+`"}`)
	return flow, made("/flow_versions", `{"flow_id":"`+flow+`","definition":{"steps":[{"stepId":"d","delay":"1h"}]}}`)
}

// engineApp serves an App with the five flow resources open to every request, calls setup with its address, and runs one handler of each
// name in names, one after another, once each, on the first write of a Wicket, with its own api; it returns once all have run.
func engineApp(t *testing.T, mk appMaker, names []string, setup func(base string), handlers map[string]func(ctx context.Context, api http.Handler)) *httptest.Server {
	t.Helper()
	var opts []Option
	var wg sync.WaitGroup
	var prev chan struct{}
	tuneOf(t).FlowStopped.Store(true) // these tests write the rows of a run themselves; core's own handler z0_flow would drive them
	t.Cleanup(func() { tuneOf(t).FlowStopped.Store(false) })
	for _, n := range names {
		if n == fl.HandlerName { // core's handler is registered by the app: its api is the one that runs below, last
			continue
		}
		wg.Add(1)
		var once sync.Once
		wait, done := prev, make(chan struct{})
		prev = done
		opts = append(opts, withHandler(Handler{Name: n, Resources: []string{"wicket"}, Func: func(ctx context.Context, api http.Handler, _ Event) error {
			once.Do(func() {
				if wait != nil {
					<-wait
				}
				handlers[n](ctx, api)
				close(done)
				wg.Done()
			})
			return nil
		}}))
	}
	app, ts := mk(t, []Interface{Wicket{}}, append(append([]Option{withTuning(tuneOf(t))}, opts...), withOpenFlowRules(), asAnn)...)
	setup(ts.URL)
	if c, b := send(t, "POST", ts.URL+"/wickets", `{"title":"wake"}`, ""); c != 201 {
		t.Fatalf("%d %s", c, b)
	}
	ok := make(chan struct{})
	go func() { wg.Wait(); close(ok) }()
	select {
	case <-ok:
	case <-time.After(pgtest.Patience):
		t.Fatal("the handlers did not run")
	}
	if f := handlers[fl.HandlerName]; slices.Contains(names, fl.HandlerName) {
		f(app.carry(t.Context()), app.engineAPI)
	}
	return ts
}

// TestFlowRunsEngineOnly: a run, a step and a wait are written by the handler z0_flow through its api and by nobody else: not a client, not
// another handler, not that handler without the mark (WithoutInternal). A client's move of a run is a patch of its status and nothing else.
func TestFlowRunsEngineOnly(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		var fid, vid string
		const target = "7c9e6679-7425-40de-944b-e07fc1f90ae7"
		var run, step, wait string
		got := map[string]int{}
		var mu sync.Mutex
		note := func(k string, c int) { mu.Lock(); got[k] = c; mu.Unlock() }
		body := func(rid string) map[string]string {
			return map[string]string{
				"flow_runs":  `{"flow_id":"` + fid + `","flow_version_id":"` + vid + `","trigger_key":"k-` + rid + `"}`,
				"flow_steps": `{"flow_run_id":"` + rid + `","node":"n","try":1,` + decidedNow + `}`,
				"flow_waits": `{"flow_run_id":"` + rid + `","node":"w","try":1,"resource":"wicket","record_id":"` + target + `","until":{"field":"title","eq":"x"},"deadline":"2026-12-07T00:00:00Z","deadline_kind":"duration",` + decidedNow + `}`,
			}
		}
		id := func(b string) string { var r struct{ ID string }; _ = json.Unmarshal([]byte(b), &r); return r.ID }
		ts := engineApp(t, mk, []string{"other", "z0_flow"}, func(base string) { fid, vid = flowFixture(t, base, "engine") }, map[string]func(context.Context, http.Handler){
			"other": func(ctx context.Context, api http.Handler) { // an Internal request of another handler: refused
				for _, p := range []string{"flow_runs", "flow_steps", "flow_waits"} {
					c, _, _ := apiReq(ctx, api, "POST", "/"+p, body("5b7c0f0e-3a0e-4f35-9d1a-0d6a3a4f9a11")[p])
					note("other "+p, c)
				}
			},
			"z0_flow": func(ctx context.Context, api http.Handler) {
				c, _, b := apiReq(ctx, api, "POST", "/flow_runs", body("")["flow_runs"])
				note("engine flow_runs", c)
				run = id(b)
				c, _, b = apiReq(ctx, api, "POST", "/flow_steps", body(run)["flow_steps"])
				note("engine flow_steps", c)
				step = id(b)
				c, _, b = apiReq(ctx, api, "POST", "/flow_waits", body(run)["flow_waits"])
				note("engine flow_waits", c)
				wait = id(b)
				c, _, _ = apiReq(WithAuthority(ctx, As(Principal{})), api, "POST", "/flow_runs", body("")["flow_runs"])
				note("unmarked", c)
			},
		})
		for _, k := range []string{"engine flow_runs", "engine flow_steps"} {
			if got[k] != 201 {
				t.Errorf("%s: %d, want 201", k, got[k])
			}
		}
		// the engine's wait is judged by the Hook of the wait (S09): the node of this fixture is no wait step of its version, so the create is refused as one
		// of a wait that is not there; the waits the engine does make are in flow_wait_test.go
		if got["engine flow_waits"] != 422 {
			t.Errorf("engine flow_waits: %d, want 422 (not_a_wait)", got["engine flow_waits"])
		}
		for _, k := range []string{"other flow_runs", "other flow_steps", "other flow_waits", "unmarked"} {
			if got[k] < 400 || got[k] >= 500 {
				t.Errorf("%s: %d, want a refusal", k, got[k])
			}
		}
		// a client creates, patches and deletes none of them
		for p, rid := range map[string]string{"flow_runs": run, "flow_steps": step, "flow_waits": wait} {
			if code, _, b := hdo(t, "POST", ts.URL+"/"+p, body(run)[p]); code < 400 || code >= 500 {
				t.Errorf("a client created %s: %d %s", p, code, b)
			}
			_, h, _ := hdo(t, "GET", ts.URL+"/"+p+"/"+rid, "")
			for _, r := range []struct{ method, body string }{{"PATCH", `{"node":"x"}`}, {"DELETE", ""}} {
				path := "/" + p + "/" + rid
				if code, _, b := hdo(t, r.method, ts.URL+path, r.body, "If-Match", h.Get("ETag"), "Content-Type", "application/merge-patch+json"); code < 400 || code >= 500 {
					t.Errorf("a client made %s %s: %d %s", r.method, path, code, b)
				}
			}
		}
		_, h, _ := hdo(t, "GET", ts.URL+"/flow_runs/"+run, "")
		patch := func(body string) int {
			code, _, _ := hdo(t, "PATCH", ts.URL+"/flow_runs/"+run, body, "If-Match", h.Get("ETag"), "Content-Type", "application/merge-patch+json")
			return code
		}
		if code := patch(`{"status":"completed"}`); code < 400 || code >= 500 {
			t.Errorf("a client ended a run: %d (no move leads there)", code)
		}
		if code := patch(`{"status":"paused","node":"x"}`); code < 400 || code >= 500 {
			t.Errorf("a client paused a run and changed its node: %d", code)
		}
		if code, _, b := hdo(t, "POST", ts.URL+"/flow_runs/"+run+"/pause", "", "If-Match", h.Get("ETag")); code != 200 || !strings.Contains(b, `"status":"paused"`) {
			t.Errorf("the move pause: %d %s", code, b)
		}
	})
}

// TestOneLiveRunIndex: a flow has one live run (running, paused, incident or compensating) for a record, among the runs that ask for it; a
// run that is done frees the slot; with the flag off, or for another flow, there is no limit. The second is the 409 unique_conflict of the
// index of PostgreSQL (the partial index).
func TestOneLiveRunIndex(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		const rec1, rec2 = "7c9e6679-7425-40de-944b-e07fc1f90ae7", "9f1c2d3e-4a5b-4c6d-8e7f-0a1b2c3d4e5f"
		got := map[string]string{}
		var fa, va, fb, vb, fc, vc string
		engineApp(t, mk, []string{fl.HandlerName}, func(base string) {
			fa, va = flowFixture(t, base, "one")
			fb, vb = flowFixture(t, base, "two")
			code, _, b := hdo(t, "POST", base+"/flows", `{"name":"three","one_run_per_record":false}`) // the option is the flow's: the body of a run cannot turn it off
			var f struct{ ID string }
			if err := json.Unmarshal([]byte(b), &f); code != 201 || err != nil {
				t.Fatalf("POST /flows: %d %s", code, b)
			}
			fc = f.ID
			code, _, b = hdo(t, "POST", base+"/flow_versions", `{"flow_id":"`+fc+`","definition":{"steps":[{"stepId":"d","delay":"1h"}]}}`)
			if err := json.Unmarshal([]byte(b), &f); code != 201 || err != nil {
				t.Fatalf("POST /flow_versions: %d %s", code, b)
			}
			vc = f.ID
		}, map[string]func(context.Context, http.Handler){
			fl.HandlerName: func(ctx context.Context, api http.Handler) {
				create := func(key, flow, version, rec string, one bool) (string, string) {
					flag := "false"
					if one {
						flag = "true"
					}
					c, _, b := apiReq(ctx, api, "POST", "/flow_runs", `{"flow_id":"`+flow+`","flow_version_id":"`+version+`","record_id":"`+rec+`","one_run_per_record":`+flag+`,"trigger_key":"`+key+`"}`)
					var r struct{ ID, Code string }
					_ = json.Unmarshal([]byte(b), &r)
					got[key] = http.StatusText(c)
					if c == 201 {
						got[key] = "201"
					}
					if c == 409 {
						got[key] = "409 " + r.Code
					}
					return r.ID, got[key]
				}
				setStatus := func(id, status string) {
					_, h, _ := apiReq(ctx, api, "GET", "/flow_runs/"+id, "")
					if c, _, b := apiReq(ctx, api, "PATCH", "/flow_runs/"+id, `{"status":"`+status+`"}`, "If-Match", h.Get("ETag"), "Content-Type", "application/merge-patch+json"); c != 200 {
						t.Errorf("status %s: %d %s", status, c, b)
					}
				}
				first, _ := create("a1", fa, va, rec1, true)
				create("a2", fa, va, rec1, true)  // the second live run of one (flow, record): 409
				create("b1", fb, vb, rec1, true)  // another flow, the same record
				create("c1", fc, vc, rec2, false) // the flow's option is off:
				create("c2", fc, vc, rec2, false) // no limit
				setStatus(first, fl.RunPaused)
				create("a3", fa, va, rec1, true) // a paused run is live
				setStatus(first, fl.RunIncident)
				create("a4", fa, va, rec1, true) // so is an incident
				setStatus(first, fl.RunCompleted)
				create("a5", fa, va, rec1, true) // a done run frees the slot
				create("a6", fa, va, rec1, true) // and the new one holds it
			},
		})
		want := map[string]string{"a1": "201", "a2": "409 unique_conflict", "b1": "201", "c1": "201", "c2": "201", "a3": "409 unique_conflict", "a4": "409 unique_conflict", "a5": "201", "a6": "409 unique_conflict"}
		for k, w := range want {
			if got[k] != w {
				t.Errorf("run %s: %q, want %q", k, got[k], w)
			}
		}
	})
}

// TestOnePerRecordDefault: a flow asks for one live run per record unless it says otherwise (the column is TRUE at its creation), and the option
// changes only while no run of the flow is live (running, paused, incident or compensating); a run that is done frees it.
func TestOnePerRecordDefault(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		var fid, vid string
		got := map[string]string{}
		engineApp(t, mk, []string{fl.HandlerName}, func(base string) { fid, vid = flowFixture(t, base, "opt") }, map[string]func(context.Context, http.Handler){
			fl.HandlerName: func(ctx context.Context, api http.Handler) {
				_, _, b := apiReq(ctx, api, "GET", "/flows/"+fid, "")
				var f struct {
					One bool `json:"one_run_per_record"`
				}
				_ = json.Unmarshal([]byte(b), &f)
				got["default"] = strconv.FormatBool(f.One)
				set := func(key string, on bool) {
					_, h, _ := apiReq(ctx, api, "GET", "/flows/"+fid, "")
					c, _, b := apiReq(ctx, api, "PATCH", "/flows/"+fid, `{"one_run_per_record":`+strconv.FormatBool(on)+`}`, "If-Match", h.Get("ETag"), "Content-Type", "application/merge-patch+json")
					got[key] = strconv.Itoa(c)
					if c == 422 && strings.Contains(b, "run_live") {
						got[key] = "run_live"
					}
				}
				set("off, no run", false)
				set("on again", true)
				_, _, b = apiReq(ctx, api, "POST", "/flow_runs", `{"flow_id":"`+fid+`","flow_version_id":"`+vid+`","record_id":"7c9e6679-7425-40de-944b-e07fc1f90ae7","one_run_per_record":true,"trigger_key":"r1"}`)
				var r struct{ ID string }
				_ = json.Unmarshal([]byte(b), &r)
				for _, s := range []string{"", fl.RunPaused, fl.RunIncident} {
					if s != "" {
						_, h, _ := apiReq(ctx, api, "GET", "/flow_runs/"+r.ID, "")
						apiReq(ctx, api, "PATCH", "/flow_runs/"+r.ID, `{"status":"`+s+`"}`, "If-Match", h.Get("ETag"), "Content-Type", "application/merge-patch+json")
					}
					set("off while "+s, false)
				}
				_, h, _ := apiReq(ctx, api, "GET", "/flow_runs/"+r.ID, "")
				apiReq(ctx, api, "PATCH", "/flow_runs/"+r.ID, `{"status":"completed"}`, "If-Match", h.Get("ETag"), "Content-Type", "application/merge-patch+json")
				set("off after done", false)
			},
		})
		want := map[string]string{"default": "true", "off, no run": "200", "on again": "200", "off while ": "run_live", "off while paused": "run_live", "off while incident": "run_live", "off after done": "200"}
		for k, w := range want {
			if got[k] != w {
				t.Errorf("%s: %q, want %q", k, got[k], w)
			}
		}
	})
}
