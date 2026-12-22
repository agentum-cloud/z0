// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	fl "github.com/agentum-cloud/z0/internal/flow"
	"github.com/agentum-cloud/z0/internal/model"
)

// The moves of a run an operator makes and the run's token (docs/flow.md, "Retry and terminate"): retry, terminate, and the refusal of a send that meets a
// run that no longer runs.

// recA and recB are two records a flow of one run per record starts from.
const (
	recA = "7c9e6679-7425-40de-944b-e07fc1f90ae7"
	recB = "9f1c2d3e-4a5b-4c6d-8e7f-0a1b2c3d4e5f"
)

// move asks the move of the run as ann and answers its status.
func (w *flowWorld) move(run, name string) int {
	w.t.Helper()
	code, m := w.call("POST", "/flow_runs/"+run+"/"+name, "", "If-Match", w.etag("/flow_runs/"+run))
	if code != 200 {
		w.t.Logf("the move %s: %d %v", name, code, m)
	}
	return code
}

// stepRows are the rows of one node of the run, by try.
func (w *flowWorld) stepRows(run, node string) []map[string]any {
	w.t.Helper()
	_, page := w.call("GET", "/flow_steps?limit=100&flow_run_id="+run, "")
	items, _ := page["items"].([]any)
	var out []map[string]any
	for _, x := range items {
		if m, _ := x.(map[string]any); m["node"] == node {
			out = append(out, m)
		}
	}
	slices.SortFunc(out, func(a, b map[string]any) int { return int(a["try"].(float64)) - int(b["try"].(float64)) })
	return out
}

// effects are the refunds a step made (amount 40), which the refund waited for (amount 100) is not.
func (w *flowWorld) effects() (n int) {
	for _, r := range w.refunds() {
		if r["amount"] == float64(40) {
			n++
		}
	}
	return n
}

// refuseSends answers every POST /refunds with a refusal of the api (422, a code of its own) until the returned function is called, and notes the keys.
func refuseSends(t *testing.T, keys *[]string) (allow func()) {
	var mu sync.Mutex
	refuse := true
	tap(t, func(next http.Handler, w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || !strings.HasPrefix(r.URL.Path, "/refunds") {
			next.ServeHTTP(w, r)
			return
		}
		mu.Lock()
		*keys = append(*keys, r.Header.Get("Idempotency-Key"))
		no := refuse
		mu.Unlock()
		if no {
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = w.Write([]byte(`{"code":"nope"}`))
			return
		}
		next.ServeHTTP(w, r)
	})
	return func() { mu.Lock(); refuse = false; mu.Unlock() }
}

// TestRetryTryPlusOne: the step of an incident is sent again as try 2 under the key run:step:2 (a new row, the refused one stays), and the run goes on to
// its end; the first try had no effect.
func TestRetryTryPlusOne(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		var keys []string
		allow := refuseSends(t, &keys)
		w := newFlowWorld(t, mk)
		fid, vid := w.flow("refund", defOf(mkStep))
		w.rows(fid)
		run := w.start(fid, vid, "bob", "", "k1")
		if got := w.ends(run); got != fl.RunIncident {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
		allow()
		if code := w.move(run, "retry"); code != 200 {
			t.Fatalf("retry: %d", code)
		}
		eventually(t, "the run is done", func() bool { return w.run(run)["status"] == fl.RunCompleted })
		rows := w.stepRows(run, "mk")
		if len(rows) != 2 || rows[0]["try"] != float64(1) || rows[0]["status"] != fl.StepFailed || rows[1]["try"] != float64(2) || rows[1]["status"] != fl.StepCompleted {
			t.Fatalf("the rows of the step: %v", rows)
		}
		if want := []string{run + ":mk:1", run + ":mk:2"}; !slices.Equal(keys, want) {
			t.Errorf("keys %v, want %v", keys, want)
		}
		if n := w.effects(); n != 1 {
			t.Errorf("%d effects", n)
		}
		if w.run(run)["try"] != float64(2) {
			t.Errorf("the run is at try %v", w.run(run)["try"])
		}
		if w.run(run)["compensation_started"] != false { // a retry of an incident that never compensated goes forward and leaves the mark alone
			t.Errorf("the mark is %v", w.run(run)["compensation_started"])
		}
	})
}

// TestRetryOfAnUnknownStepRefused: a step whose send landed and whose answer never came, past its key window, is `outcome_unknown`. A retry would make a
// new try under a new key with no read that can find the effect, and pay twice: it is refused, and the effect is made once.
func TestRetryOfAnUnknownStepRefused(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		tuneOf(t).FlowPoll.Set(40 * time.Millisecond)
		tuneOf(t).FlowKeyWindow.Set(300 * time.Millisecond)
		t.Cleanup(func() { tuneOf(t).FlowPoll.Set(0); tuneOf(t).FlowKeyWindow.Set(0) })
		var mu sync.Mutex
		first := true
		tap(t, func(next http.Handler, w http.ResponseWriter, r *http.Request) {
			if r.Method != "POST" || r.URL.Path != "/refunds" {
				next.ServeHTTP(w, r)
				return
			}
			mu.Lock()
			lands := first
			first = false
			mu.Unlock()
			if lands {
				next.ServeHTTP(httptest.NewRecorder(), r) // the first send lands and its answer is lost; the later ones never arrive
			}
			w.WriteHeader(http.StatusServiceUnavailable)
		})
		w := newFlowWorld(t, mk)
		fid, vid := w.flow("refund", defOf(mkStep))
		w.rows(fid)
		run := w.start(fid, vid, "bob", "", "k1")
		w.until(run, fl.RunIncident)
		if rows := w.stepRows(run, "mk"); len(rows) != 1 || rows[0]["status"] != fl.StepFailed || !strings.Contains(mustJSON(rows[0]["outcome"]), fl.IncidentOutcomeUnknown) {
			t.Fatalf("the step is not unknown: %v", rows)
		}
		code, m := w.call("POST", "/flow_runs/"+run+"/retry", "", "If-Match", w.etag("/flow_runs/"+run))
		if code != 422 || !strings.Contains(mustJSON(m), fl.IncidentOutcomeUnknown) {
			t.Errorf("retry: %d %v", code, m)
		}
		time.Sleep(300 * time.Millisecond)
		if r := w.run(run); r["status"] != fl.RunIncident || r["try"] != float64(1) || len(w.stepRows(run, "mk")) != 1 || w.effects() != 1 {
			t.Errorf("the run is %v at try %v, %d rows of the step, %d effects", r["status"], r["try"], len(w.stepRows(run, "mk")), w.effects())
		}
	})
}

// TestRetryReadsBeforeTheNewTry: a retry reads the record the step acts on again before it makes the new try: the version the new row keeps is the
// one the record has now, so a call that needs If-Match is not sent with the version of the first try.
func TestRetryReadsBeforeTheNewTry(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		var keys []string
		allow := refuseSends(t, &keys)
		w := newFlowWorld(t, mk)
		target := w.make("/refunds", `{"amount":40}`)
		fid, vid := w.flow("refund", defOf(payStep(target)))
		w.rows(fid)
		run := w.start(fid, vid, "bob", "", "k1")
		if got := w.ends(run); got != fl.RunIncident {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
		_, h, _ := hdo(t, "GET", w.base+"/refunds/"+target, "")
		if code, _, b := hdo(t, "PATCH", w.base+"/refunds/"+target, `{"note":"seen"}`, "If-Match", h.Get("ETag"), "Content-Type", "application/merge-patch+json"); code != 200 {
			t.Fatalf("PATCH: %d %s", code, b)
		}
		allow()
		if code := w.move(run, "retry"); code != 200 {
			t.Fatalf("retry: %d", code)
		}
		eventually(t, "the run is done", func() bool { return w.run(run)["status"] == fl.RunCompleted })
		rows := w.stepRows(run, "pay")
		if len(rows) != 2 || rows[0]["if_match"] == rows[1]["if_match"] {
			t.Fatalf("the rows keep the version of the record they read: %v", rows)
		}
		if _, m := w.call("GET", "/refunds/"+target, ""); m["status"] != "paid" {
			t.Errorf("the refund is %v", m["status"])
		}
	})
}

// TestRetryTimedOutWait: the retry of a wait that timed out registers a new wait, try 2, with a fresh deadline; the run then goes on when the record
// is paid. The first wait stays as it ended.
func TestRetryTimedOutWait(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		w := newFlowWorld(t, mk)
		rec := w.refund(`{"amount":100}`)
		_, run := w.waitOn(waitDef(paidUntil, "1s"), rec)
		if got := w.ends(run); got != fl.RunIncident {
			t.Fatalf("%s: %v %v", got, w.steps(run), w.waits(run))
		}
		first := w.waits(run)[0]
		if code := w.move(run, "retry"); code != 200 {
			t.Fatalf("retry: %d", code)
		}
		eventually(t, "a second wait", func() bool { return len(w.waits(run)) == 2 })
		w.pay(rec)
		eventually(t, "the run is done", func() bool { return w.run(run)["status"] == fl.RunCompleted })
		ws := w.waits(run)
		slices.SortFunc(ws, func(a, b map[string]any) int { return int(a["try"].(float64)) - int(b["try"].(float64)) })
		if len(ws) != 2 || ws[0]["status"] != fl.WaitTimedOut || ws[1]["status"] != fl.WaitMatched || ws[1]["try"] != float64(2) {
			t.Fatalf("the waits: %v", ws)
		}
		d1, _ := time.Parse(time.RFC3339Nano, first["deadline"].(string))
		d2, _ := time.Parse(time.RFC3339Nano, ws[1]["deadline"].(string))
		if !d2.After(d1) {
			t.Errorf("the new deadline %v is not after the old %v", d2, d1)
		}
		if rows := w.stepRows(run, "approval"); len(rows) != 2 || rows[0]["status"] != fl.StepFailed || rows[1]["status"] != fl.StepCompleted {
			t.Errorf("the rows of the wait step: %v", rows)
		}
		if n := w.effects(); n != 1 {
			t.Errorf("%d effects", n)
		}
	})
}

// TestTerminateWhileWaiting: terminate of a run that waits ends it and cancels its wait in the same write; a later approval wakes nothing and
// no step is made.
func TestTerminateWhileWaiting(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		w := newFlowWorld(t, mk)
		rec := w.refund(`{"amount":100}`)
		_, run := w.waitOn(waitDef(paidUntil, "1h"), rec)
		eventually(t, "the run waits", func() bool { return w.waitStatus(run) == fl.WaitWaiting })
		if code := w.move(run, "terminate"); code != 200 {
			t.Fatalf("terminate: %d", code)
		}
		if got, ws := w.run(run)["status"], w.waitStatus(run); got != fl.RunTerminated || ws != fl.WaitCancelled {
			t.Fatalf("the run is %v, its wait %v", got, ws)
		}
		w.pay(rec)
		time.Sleep(600 * time.Millisecond) // several polls
		if got, ws := w.run(run)["status"], w.waitStatus(run); got != fl.RunTerminated || ws != fl.WaitCancelled || len(w.steps(run)) != 0 || w.effects() != 0 {
			t.Errorf("a later approval changed the run %v, its wait %v, steps %v, effects %d", got, ws, w.steps(run), w.effects())
		}
	})
}

// TestTerminateWindows: a terminate that commits between the settle of a wait and the send makes no effect, wherever it falls: before the settle,
// between the settle and the row of the step, between the row and the send; after the send the effect is there, once. The effects are counted by
// what the step made; the send that meets the stopped run is refused and its step stays unknown.
func TestTerminateWindows(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		at    string
		want  int
		check func(t *testing.T, w *flowWorld, run string)
	}{
		{"before the settle", 0, nil},
		{"between the settle and the step row", 0, func(t *testing.T, w *flowWorld, run string) {
			if rows := w.stepRows(run, "mk"); len(rows) != 0 {
				t.Errorf("a step row was made for a stopped run: %v", rows)
			}
		}},
		{"between the step row and the send", 0, func(t *testing.T, w *flowWorld, run string) {
			if rows := w.stepRows(run, "mk"); len(rows) != 1 || rows[0]["status"] != fl.StepActive || rows[0]["outcome"] != nil {
				t.Errorf("the step stays unknown: %v", rows)
			}
		}},
		{"after the send", 1, nil},
	} {
		t.Run(c.at, func(t *testing.T) {
			onPostgres(t, func(t *testing.T, mk appMaker) {
				quickPoll(t)
				var mu sync.Mutex
				var run string
				var world *flowWorld
				var fired bool
				once := func() bool { mu.Lock(); defer mu.Unlock(); f := fired; fired = true; return !f }
				stop := func() {
					mu.Lock()
					id, w := run, world
					mu.Unlock()
					if code := w.move(id, "terminate"); code != 200 {
						t.Errorf("terminate: %d", code)
					}
				}
				tap(t, func(next http.Handler, wr http.ResponseWriter, r *http.Request) {
					body, _ := io.ReadAll(r.Body)
					r.Body = io.NopCloser(bytes.NewReader(body))
					switch {
					case c.at == "between the settle and the step row" && r.Method == "POST" && r.URL.Path == "/flow_steps" && bytes.Contains(body, []byte(`"mk"`)) && once():
						stop()
					case c.at == "between the step row and the send" && r.Method == "POST" && r.URL.Path == "/refunds" && once():
						stop()
					case c.at == "after the send" && r.Method == "POST" && r.URL.Path == "/refunds" && once():
						next.ServeHTTP(wr, r)
						stop()
						return
					}
					next.ServeHTTP(wr, r)
				})
				w := newFlowWorld(t, mk)
				rec := w.refund(`{"amount":100}`)
				_, id := w.waitOn(waitDef(paidUntil, "1h"), rec)
				mu.Lock()
				run, world = id, w
				mu.Unlock()
				eventually(t, "the run waits", func() bool { return w.waitStatus(id) == fl.WaitWaiting })
				if c.at == "before the settle" {
					stop()
				}
				w.pay(rec)
				eventually(t, "the run is stopped", func() bool { return w.run(id)["status"] == fl.RunTerminated })
				time.Sleep(600 * time.Millisecond)
				if got := w.run(id)["status"]; got != fl.RunTerminated {
					t.Errorf("the run is %v", got)
				}
				if n := w.effects(); n != c.want {
					t.Errorf("%d effects, want %d", n, c.want)
				}
				if c.check != nil {
					c.check(t, w, id)
				}
			})
		})
	}
}

// runCtx is the context of a call of the run: its flow's account, the claims of its token, the guard of its run and of the step row the call is of:
// the row of the node there is, or one made here active at try 1, as the driver makes it before it sends (none when the run is not there).
func runCtx(w *flowWorld, flow, run, key, node string) context.Context {
	rowNode := node
	if key == fl.KeyKindUndo {
		rowNode = fl.UndoPrefix + node
	}
	var row string
	ctx := w.t.Context()
	if err := w.pool.QueryRow(ctx, `SELECT id::text FROM flow_steps WHERE flow_run_id = $1 AND node = $2 ORDER BY try DESC LIMIT 1`, run, rowNode).Scan(&row); err != nil {
		_ = w.pool.QueryRow(ctx, `INSERT INTO flow_steps (id, version, created_at, updated_at, node, try, status, flow_run_id, decided_at)
			SELECT gen_random_uuid(), 1, now(), now(), $2, 1, 'active', id, now() FROM flow_runs WHERE id = $1 RETURNING id::text`, run, rowNode).Scan(&row)
	}
	_, auth := runCall(map[string]any{"id": run, "flow_id": flow, "started_by": "bob"}, key, node, row)
	return WithAuthority(w.app.carry(ctx), auth)
}

// TestRunTokenMissingRunRefused: the token of a run that is not there takes no effect: the write is refused (422 hook_refused, the fault run_not_running) and nothing is made.
func TestRunTokenMissingRunRefused(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		w.rows("flowx")
		code, _, b := apiReq(runCtx(w, "flowx", model.NewID(), "forward", "mk"), w.app.engineAPI, "POST", "/refunds", `{"amount":41}`, "Idempotency-Key", "k")
		if code != 422 || !strings.Contains(b, `"code":"run_not_running"`) || len(w.refunds()) != 0 {
			t.Fatalf("%d %s, refunds %v", code, b, w.refunds())
		}
	})
}

// RunProbe is the resource of TestVerifierRunClaimsDropped: it has no rows of its own (rowsOf), so each case seeds its table.
type RunProbe struct{ Schema }

func (RunProbe) Fields() []Field { return []Field{Int("amount").Optional()} }

// TestVerifierRunClaimsDropped: a token a verifier accepts that says it is a run's (token_kind run, the run_id of no run, a key and a node) is no run:
// admission drops those claims and keeps the others, and leaves the verifier's map alone. A row on $request.token eq run does not match it (403),
// and the write is judged as any token's, with no run asked (201 under an allow-all table, never 422 run_not_running).
func TestVerifierRunClaimsDropped(t *testing.T) {
	t.Parallel()
	given := map[string]any{"token_kind": "run", "run_id": model.NewID(), "key": "forward", "node": "mk", "trigger_key": "e:v", "sub": "s"}
	v := func(context.Context, string) (Principal, error) {
		return Principal{Actor: "flowx", Kind: KindService, Audience: restAud, Claims: given}, nil
	}
	p, status := authConfig{verify: v}.admit(t.Context(), "tok", authRes)
	if status != 0 || len(p.Claims) != 1 || p.Claims["sub"] != "s" || len(given) != 6 {
		t.Errorf("admitted %d with the claims %v; the verifier's map is now %v", status, p.Claims, given)
	}
	access := func(context.Context, string) (Principal, error) {
		return Principal{Actor: "ann", Audience: restAud, Claims: map[string]any{"token_kind": "access"}}, nil
	}
	if p, _ := (authConfig{verify: access}).admit(t.Context(), "tok", authRes); p.Claims["token_kind"] != "access" {
		t.Errorf("another token kind is dropped: %v", p.Claims)
	}
	for _, c := range []struct {
		rows string
		want int
	}{
		{`[{"key":"run","when":{"field":"$request.token","eq":"run"},"then":{"effect":"allow"}}]`, 403},
		{"[" + allowRow + "]", 201},
	} {
		f := newAuth(t, v, []Interface{RunProbe{}}, seedTables(table{RunProbe{}, c.rows})...)
		req := httptest.NewRequest("POST", "/run_probes", strings.NewReader(`{"amount":1}`))
		req.Host = "localhost"
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", "k")
		req.Header.Set("Authorization", "Bearer tok")
		w := httptest.NewRecorder()
		f.app.ServeHTTP(w, req)
		if w.Code != c.want {
			t.Errorf("rows %s: %d %s, want %d", c.rows, w.Code, w.Body, c.want)
		}
	}
}

// TestRefusalNotStored: the refusal of a send that meets a stopped run is not kept as the answer of its Idempotency-Key: the same key sent under the
// token of a run that runs is applied, not answered with the refusal again.
func TestRefusalNotStored(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		fid, vid := w.flow("hold", defOf(`{"stepId":"hold","delay":"1h"}`))
		w.rows(fid)
		stopped, live := w.start(fid, vid, "bob", recA, "k1"), w.start(fid, vid, "bob", recB, "k2")
		if code := w.move(stopped, "terminate"); code != 200 {
			t.Fatalf("terminate: %d", code)
		}
		send := func(run string) (int, string) {
			code, _, b := apiReq(runCtx(w, fid, run, "forward", "mk"), w.app.engineAPI, "POST", "/refunds", `{"amount":40}`, "Idempotency-Key", "same-key")
			return code, b
		}
		if code, b := send(stopped); code != 422 || !strings.Contains(b, "run_not_running") {
			t.Fatalf("the stopped run: %d %s", code, b)
		}
		if code, b := send(live); code != 201 || w.effects() != 1 {
			t.Fatalf("the same key under a run that runs: %d %s, %d effects", code, b, w.effects())
		}
	})
}

// TestStoredAnswerIsReplayedForAStoppedRun: an answer kept under an Idempotency-Key is replayed before the token is checked: the run that sent it was
// terminated, and the same key under its token answers 201 again, with the same body, and makes no second effect.
func TestStoredAnswerIsReplayedForAStoppedRun(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		fid, vid := w.flow("hold", defOf(`{"stepId":"hold","delay":"1h"}`))
		w.rows(fid)
		run := w.start(fid, vid, "bob", recA, "k1")
		send := func() (int, string) {
			code, _, b := apiReq(runCtx(w, fid, run, "forward", "mk"), w.app.engineAPI, "POST", "/refunds", `{"amount":40}`, "Idempotency-Key", "K")
			return code, b
		}
		first, body := send()
		if first != 201 || w.effects() != 1 {
			t.Fatalf("the send of a run that runs: %d %s, %d effects", first, body, w.effects())
		}
		if code := w.move(run, "terminate"); code != 200 {
			t.Fatalf("terminate: %d", code)
		}
		if code, again := send(); code != 201 || again != body || w.effects() != 1 {
			t.Errorf("the key of a stopped run: %d %s, %d effects, want 201 with the same body and one effect", code, again, w.effects())
		}
	})
}

// TestPanicOneRunNotOthers: the driver that panics for one run makes that run an incident and goes on with the others.
func TestPanicOneRunNotOthers(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		var mu sync.Mutex
		first := true
		tap(t, func(next http.Handler, w http.ResponseWriter, r *http.Request) {
			if r.Method == "POST" && r.URL.Path == "/refunds" {
				mu.Lock()
				boom := first
				first = false
				mu.Unlock()
				if boom {
					panic("boom")
				}
			}
			next.ServeHTTP(w, r)
		})
		w := newFlowWorld(t, mk)
		fid, vid := w.flow("refund", defOf(mkStep))
		w.rows(fid)
		a, b := w.start(fid, vid, "bob", recA, "k1"), w.start(fid, vid, "bob", recB, "k2")
		got := []string{w.ends(a), w.ends(b)}
		slices.Sort(got)
		if !slices.Equal(got, []string{fl.RunCompleted, fl.RunIncident}) || w.effects() != 1 {
			t.Fatalf("the runs ended %v, %d effects", got, w.effects())
		}
	})
}

// TestAStepsCallCarriesTheRunsTokenKind: the call of a step is made under token_kind run (As would drop it): the api sees it in the Principal
// of the call, and the run's key and node with it, which is what lets the write that takes effect ask its run (TestTerminateWindows).
func TestAStepsCallCarriesTheRunsTokenKind(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		var mu sync.Mutex
		var got map[string]any
		tap(t, func(next http.Handler, wr http.ResponseWriter, r *http.Request) {
			if auth, ok := r.Context().Value(authorityKey{}).(Authority); ok && r.Method == "POST" && r.URL.Path == "/refunds" {
				if actx, ok := auth.ctx(r.Context()); ok { // the authority the api applies, applied here to see the Principal it gives
					p, _ := PrincipalFrom(actx)
					mu.Lock()
					got = p.Claims
					mu.Unlock()
				}
			}
			next.ServeHTTP(wr, r)
		})
		w := newFlowWorld(t, mk)
		fid, vid := w.flow("refund", defOf(mkStep))
		w.rows(fid)
		run := w.start(fid, vid, "bob", "", "k1")
		w.until(run, fl.RunCompleted)
		mu.Lock()
		defer mu.Unlock()
		if got["token_kind"] != "run" || got["run_id"] != run || got["node"] != "mk" {
			t.Errorf("the claims of the call: %v", got)
		}
	})
}

// TestARunCallOfAChainThatIsNoTextHasNoAuthority: the authority of a run's call is the run's account as As would build it, so a chain that is no
// text (a starter that is not UTF-8) makes no context, and a run of a valid chain does.
func TestARunCallOfAChainThatIsNoTextHasNoAuthority(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		by string
		ok bool
	}{{"bob", true}, {"\xff", false}} {
		_, auth := runCall(map[string]any{"id": "r", "flow_id": "f", "started_by": c.by}, fl.KeyKindForward, "mk", "")
		if _, ok := auth.ctx(t.Context()); ok != c.ok {
			t.Errorf("started by %q: the authority answers %v, want %v", c.by, ok, c.ok)
		}
	}
}
