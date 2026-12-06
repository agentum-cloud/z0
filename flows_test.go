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
)

// flowResources are the five resources the flow engine keeps its records in, by name.
var flowResources = []string{"flow", "flow_version", "flow_run", "flow_step", "flow_wait"}

// withOpenFlowRules opens the named flow resources (all five when none is named) to every request: an allow-all table each, put beside the
// seed the options before it gave.
func withOpenFlowRules(names ...string) Option {
	if len(names) == 0 {
		names = flowResources
	}
	return func(c *config) {
		var ts []map[string]any
		_ = json.Unmarshal(c.decisions.Seed, &ts)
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

// TestFlowResourcesClosed: the five flow resources are core's, and with no table in force every road to them is 403, whichever the method.
func TestFlowResourcesClosed(t *testing.T) {
	_, ts := memoryApp(t, []Interface{Bare{}})
	id := "5b7c0f0e-3a0e-4f35-9d1a-0d6a3a4f9a11"
	for plural, c := range map[string]struct {
		moves []string
		body  string
	}{
		"flows":         {nil, `{"name":"a"}`},
		"flow_versions": {[]string{"activate", "discard", "retire"}, `{"flow_id":"` + id + `","definition":{}}`},
		"flow_runs":     {[]string{"retry", "pause", "resume", "compensate", "terminate"}, `{"flow_id":"` + id + `","flow_version_id":"` + id + `"}`},
		"flow_steps":    {nil, `{"flow_run_id":"` + id + `","node":"n","try":1}`},
		"flow_waits":    {nil, `{"flow_run_id":"` + id + `","node":"w","try":1,"resource":"wicket","target_id":"` + id + `","until":{},"deadline":"2026-12-07T00:00:00Z","deadline_kind":"duration"}`},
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
			if code != 403 && (!byID || code != 404) || strings.Contains(body, `"id":"`) {
				t.Errorf("%s %s: %d %.200s, want 403", r.method, r.path, code, body)
			}
		}
	}
}

// versionLifeCases are the two users of the one version life: the decision tables and the flows.
var versionLifeCases = []struct {
	name, parent, version, key, parentBody, content, a, b, edit string // three contents that differ under a merge patch too
}{
	{"decision", "/decisions", "/decision_versions", "decision_id", `{"name":"d1"}`, "table",
		`{"hit":"FIRST","outputs":[{"name":"n","type":"int"}],"default":{"n":7},"rows":[]}`, `{"hit":"FIRST","outputs":[{"name":"n","type":"int"}],"default":{"n":8},"rows":[]}`,
		`{"hit":"FIRST","outputs":[{"name":"n","type":"int"}],"default":{"n":9},"rows":[]}`},
	{"flow", "/flows", "/flow_versions", "flow_id", `{"name":"f1"}`, "definition", `{"steps":[{"stepId":"d","delay":"1h"}]}`, `{"steps":[{"stepId":"b","delay":"2h"}]}`, `{"steps":[{"stepId":"e","delay":"3h"}]}`},
}

// TestVersionLifeShared: decision_versions and flow_versions follow the one frame: only a draft is edited; an activation (from a draft or a
// retired version) retires the version in force and sets the pointer of the parent, so one version is active however often it is made;
// only a draft is discarded; the version in force is not deleted; a client never writes the pointer.
func TestVersionLifeShared(t *testing.T) {
	for _, c := range versionLifeCases {
		t.Run(c.name, func(t *testing.T) {
			onBothStores(t, func(t *testing.T, mk appMaker) {
				_, ts := mk(t, []Interface{Bare{}}, withOpenRules(), withOpenFlowRules(), asAnn)
				do := func(method, path, body string, h ...string) (int, string) {
					code, _, b := hdo(t, method, ts.URL+path, body, h...)
					return code, b
				}
				get := func(path string) map[string]any {
					t.Helper()
					code, b := do("GET", path, "")
					var m map[string]any
					if err := json.Unmarshal([]byte(b), &m); code != 200 || err != nil {
						t.Fatalf("GET %s: %d %s", path, code, b)
					}
					return m
				}
				match := func(path string) []string {
					_, h, _ := hdo(t, "GET", ts.URL+path, "")
					return []string{"If-Match", h.Get("ETag")}
				}
				post := func(path, body string) string {
					t.Helper()
					code, b := do("POST", path, body)
					var r struct{ ID string }
					if err := json.Unmarshal([]byte(b), &r); code != 201 || err != nil {
						t.Fatalf("POST %s %s: %d %s", path, body, code, b)
					}
					return r.ID
				}
				move := func(v, name string) int {
					code, _ := do("POST", c.version+"/"+v+"/"+name, "", match(c.version+"/"+v)...)
					return code
				}
				patch := func(path, body string) int {
					code, _ := do("PATCH", path, body, append(match(path), "Content-Type", "application/merge-patch+json")...)
					return code
				}
				draft := func(p, content string) string {
					return post(c.version, `{"`+c.key+`":"`+p+`","status":"draft","`+c.content+`":`+content+`}`)
				}
				actives := func(p string) (n int) {
					t.Helper()
					for _, v := range get(c.version + "?status=active")["items"].([]any) {
						if v.(map[string]any)[c.key] == p {
							n++
						}
					}
					return n
				}
				status := func(v string) any { return get(c.version + "/" + v)["status"] }

				p := post(c.parent, c.parentBody)
				v1, v2 := draft(p, c.a), draft(p, c.b)
				if code := move(v1, "activate"); code != 200 {
					t.Fatalf("activate v1: %d", code)
				}
				if got := get(c.parent + "/" + p)["active_version_id"]; got != v1 {
					t.Errorf("the pointer is %v after activating v1 (%s)", got, v1)
				}
				for i, v := range []string{v2, v1, v2} { // the second of each activation retires the one in force; a retired one is activated again
					if code := move(v, "activate"); code != 200 {
						t.Fatalf("activation %d of %s: %d", i, v, code)
					}
					if n := actives(p); n != 1 {
						t.Errorf("after activating %s: %d active versions, want 1", v, n)
					}
					if got := get(c.parent + "/" + p)["active_version_id"]; got != v {
						t.Errorf("the pointer is %v, want %s", got, v)
					}
				}
				if got, want := status(v1), "retired"; got != want {
					t.Errorf("v1 is %v, want %s", got, want)
				}
				if code := move(v2, "activate"); code < 400 {
					t.Errorf("activating the version in force again: %d, want a refusal (it is not in a state the move leaves)", code)
				}

				// only a draft is edited: not the version in force, not a retired one; a draft is
				for _, v := range []string{v2, v1} {
					if code := patch(c.version+"/"+v, `{"`+c.content+`":`+c.edit+`}`); code < 400 || code >= 500 {
						t.Errorf("editing %s (%v): %d, want a 4xx", v, status(v), code)
					}
				}
				v3 := draft(p, c.a)
				if code := patch(c.version+"/"+v3, `{"`+c.content+`":`+c.edit+`}`); code != 200 {
					t.Errorf("editing a draft: %d", code)
				}
				if got, _ := json.Marshal(get(c.version + "/" + v3)[c.content]); !jsonEqual(string(got), c.edit) {
					t.Errorf("the draft holds %s, want %s", got, c.edit)
				}

				// only a draft is discarded
				for _, v := range []string{v2, v1} {
					if code := move(v, "discard"); code < 400 {
						t.Errorf("discarding %s (%v): %d", v, status(v), code)
					}
				}
				if code := move(v3, "discard"); code != 200 || status(v3) != "discarded" {
					t.Errorf("discarding a draft: %d, %v", code, status(v3))
				}
				if code := patch(c.version+"/"+v3, `{"`+c.content+`":`+c.a+`}`); code < 400 {
					t.Errorf("editing a discarded version: %d", code)
				}

				// the version in force is not deleted, and no client writes the pointer
				if code, _ := do("DELETE", c.version+"/"+v2, "", match(c.version+"/"+v2)...); code < 400 {
					t.Errorf("deleting the version in force: %d", code)
				}
				if code := patch(c.parent+"/"+p, `{"active_version_id":"`+v1+`"}`); code < 400 {
					t.Errorf("a client wrote the pointer: %d", code)
				}
				if got := get(c.parent + "/" + p)["active_version_id"]; got != v2 {
					t.Errorf("the pointer is %v, want %s", got, v2)
				}
			})
		})
	}
}

func jsonEqual(a, b string) bool {
	var x, y any
	return json.Unmarshal([]byte(a), &x) == nil && json.Unmarshal([]byte(b), &y) == nil && func() bool { p, _ := json.Marshal(x); q, _ := json.Marshal(y); return string(p) == string(q) }()
}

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
	flowStopped.Store(true) // these tests write the rows of a run themselves; core's own handler z0_flow would drive them
	t.Cleanup(func() { flowStopped.Store(false) })
	for _, n := range names {
		if n == fl.HandlerName { // core's handler is registered by the app: its api is the one that runs below, last
			continue
		}
		wg.Add(1)
		var once sync.Once
		wait, done := prev, make(chan struct{})
		prev = done
		opts = append(opts, WithHandler(Handler{Name: n, Resources: []string{"wicket"}, Func: func(ctx context.Context, api http.Handler, _ Event) error {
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
	app, ts := mk(t, []Interface{Wicket{}}, append(opts, withOpenFlowRules(), asAnn)...)
	setup(ts.URL)
	if c, b := send(t, "POST", ts.URL+"/wickets", `{"title":"wake"}`, ""); c != 201 {
		t.Fatalf("%d %s", c, b)
	}
	ok := make(chan struct{})
	go func() { wg.Wait(); close(ok) }()
	select {
	case <-ok:
	case <-time.After(20 * time.Second):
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
	onBothStores(t, func(t *testing.T, mk appMaker) {
		var fid, vid string
		const target = "7c9e6679-7425-40de-944b-e07fc1f90ae7"
		var run, step, wait string
		got := map[string]int{}
		var mu sync.Mutex
		note := func(k string, c int) { mu.Lock(); got[k] = c; mu.Unlock() }
		body := func(rid string) map[string]string {
			return map[string]string{
				"flow_runs":  `{"flow_id":"` + fid + `","flow_version_id":"` + vid + `","trigger_key":"k-` + rid + `"}`,
				"flow_steps": `{"flow_run_id":"` + rid + `","node":"n","try":1}`,
				"flow_waits": `{"flow_run_id":"` + rid + `","node":"w","try":1,"resource":"wicket","target_id":"` + target + `","until":{"field":"title","eq":"x"},"deadline":"2026-12-07T00:00:00Z","deadline_kind":"duration"}`,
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
				c, _, _ = apiReq(WithoutInternal(ctx), api, "POST", "/flow_runs", body("")["flow_runs"])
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
		if code := patch(`{"status":"done"}`); code < 400 || code >= 500 {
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
// index, on the memory store (the predicate in Go) and on PostgreSQL (the partial index).
func TestOneLiveRunIndex(t *testing.T) {
	onBothStores(t, func(t *testing.T, mk appMaker) {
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
					c, _, b := apiReq(ctx, api, "POST", "/flow_runs", `{"flow_id":"`+flow+`","flow_version_id":"`+version+`","record_id":"`+rec+`","one_per_record":`+flag+`,"trigger_key":"`+key+`"}`)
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
				setStatus(first, fl.RunDone)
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
	onBothStores(t, func(t *testing.T, mk appMaker) {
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
				_, _, b = apiReq(ctx, api, "POST", "/flow_runs", `{"flow_id":"`+fid+`","flow_version_id":"`+vid+`","record_id":"7c9e6679-7425-40de-944b-e07fc1f90ae7","one_per_record":true,"trigger_key":"r1"}`)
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
				apiReq(ctx, api, "PATCH", "/flow_runs/"+r.ID, `{"status":"done"}`, "If-Match", h.Get("ETag"), "Content-Type", "application/merge-patch+json")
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

// TestTheEnginesHandlerNameIsReserved: an app's handler named z0_flow is refused for what it is, the engine's own name, with the tables wired
// (where the engine's handler exists) and without them (where it would be accepted and shadow the name a later start takes).
func TestTheEnginesHandlerNameIsReserved(t *testing.T) {
	nop := func(context.Context, http.Handler, Event) error { return nil }
	for name, opts := range map[string][]Option{"with tables": {owned}, "without tables": nil} {
		_, err := New([]Interface{Order{}}, append(allowAllSeed([]Interface{Order{}}), append([]Option{InMemory(), WithHandler(Handler{Name: fl.HandlerName, Func: nop})}, opts...)...)...)
		if err == nil || !strings.Contains(err.Error(), "flow engine's own") || exitCode(err) != 2 {
			t.Errorf("%s: %v", name, err)
		}
	}
}
