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
)

// The settle of a step whose outcome is unknown (docs/flow.md, "Settle", FlowSettle) and the record of its sends: a send is stamped on the row, by
// the database's clock, before it leaves; past the window of its key the step is unknown, and a person who looked at the target says it landed (with
// its outputs) or did not.

// settleLanding is L in these tests: the deadline of a send is half of it.
const settleLanding = 2 * time.Second

// sendsLost answers every POST /refunds with 503 and notes its key; the first lands first when first is set (its answer is lost), the others never
// arrive, until the returned function lets them through.
func sendsLost(t *testing.T, first bool) (keys func() []string, allow func()) {
	var mu sync.Mutex
	var got []string
	pass := false
	tap(t, func(next http.Handler, w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/refunds" {
			next.ServeHTTP(w, r)
			return
		}
		mu.Lock()
		got = append(got, r.Header.Get("Idempotency-Key"))
		lands, through := first && len(got) == 1, pass
		mu.Unlock()
		if through {
			next.ServeHTTP(w, r)
			return
		}
		if lands {
			next.ServeHTTP(httptest.NewRecorder(), r)
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	})
	return func() []string { mu.Lock(); defer mu.Unlock(); return slices.Clone(got) }, func() { mu.Lock(); pass = true; mu.Unlock() }
}

// unknownRun starts a run of the definition under a window of its key shorter than L, so the first send that gets no answer makes the step unknown
// at the next try to send it, and waits for the run to be an incident with the step unknown.
func (w *flowWorld) unknownRun(name, def, node string) (run string, row map[string]any) {
	w.t.Helper()
	fid, vid := w.flow(name, def)
	w.rows(fid)
	run = w.start(fid, vid, "bob", "", "k1")
	w.until(run, fl.RunIncident)
	rows := w.stepRows(run, node)
	if len(rows) != 1 || codeOf(rows[0]) != fl.OutcomeUnknown || rows[0][fl.SendsKey] != float64(1) || rows[0][fl.SentAtKey] == nil || rows[0][fl.SentAtKey] != rows[0][fl.LastSentAtKey] {
		w.t.Fatalf("the step is not unknown after one send: %v", rows)
	}
	return run, rows[0]
}

// settleWindows makes the window of a key shorter than L (one try to send again is past it) and L settleLanding.
func settleWindows(t *testing.T) {
	tuneOf(t).flowPoll.Set(40 * time.Millisecond)
	tuneOf(t).flowKeyWindow.Set(300 * time.Millisecond)
	tuneOf(t).flowSendDeadline.Set(settleLanding / 2)
	t.Cleanup(func() { tuneOf(t).flowPoll.Set(0); tuneOf(t).flowKeyWindow.Set(0); tuneOf(t).flowSendDeadline.Set(0) })
}

// settle asks the settle of the run as ann with the claim.
func (w *flowWorld) settle(run, claim string) (int, map[string]any) {
	w.t.Helper()
	return w.call("POST", "/flow_runs/"+run+"/settle", `{"settled":`+claim+`}`, "If-Match", w.etag("/flow_runs/"+run))
}

// landedAfter waits until no request of the row can land: its last send + L, on the database's clock, which is this host's.
func landedAfter(t *testing.T, row map[string]any) {
	t.Helper()
	last, err := time.Parse(time.RFC3339Nano, flowStr(row, fl.LastSentAtKey))
	if err != nil {
		t.Fatalf("the row has no last send: %v", row)
	}
	waitUntil(t, last.Add(settleLanding+100*time.Millisecond))
}

// TestSettleNotLandedRetriesUnderTheNextKey (FlowSettle settle_not_landed_retries_once, settle_before_landing_pays_twice, two_settles_one_wins;
// Go-musts 2, 4, 5): a settle before the last send + L is refused (a request may still land); after it "not landed" makes the step a definite no that
// records who said it, the run stays an incident, a second settle is refused, and retry sends the step under the next try's key: one effect.
func TestSettleNotLandedRetriesUnderTheNextKey(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		settleWindows(t)
		keys, allow := sendsLost(t, false)
		w := newFlowWorld(t, mk)
		run, row := w.unknownRun("lost", defOf(mkStep), "mk")
		if code, m := w.settle(run, `{"node":"mk","landed":false}`); code != 422 || !strings.Contains(mustJSON(m), "in_flight") {
			t.Fatalf("a settle before the last send + L: %d %v", code, m)
		}
		if code, m := w.retry(run); code != 422 || !strings.Contains(mustJSON(m), fl.OutcomeUnknown) {
			t.Fatalf("retry of an unknown step: %d %v", code, m)
		}
		landedAfter(t, row)
		if code, m := w.settle(run, `{"node":"mk","landed":false}`); code != 200 {
			t.Fatalf("settle: %d %v", code, m)
		}
		st := w.stepRows(run, "mk")[0]
		if codeOf(st) != fl.NotLanded || st["status"] != fl.StepFailed || st[fl.SettledByKey] != "ann" || st[fl.SettledKindKey] != "person" || st[fl.SettledAtKey] == nil || w.run(run)["status"] != fl.RunIncident {
			t.Fatalf("the step %v, the run %v", st, w.run(run)["status"])
		}
		if code, m := w.settle(run, `{"node":"mk","landed":true,"outputs":{}}`); code != 422 || !strings.Contains(mustJSON(m), "not_unknown") || codeOf(w.stepRows(run, "mk")[0]) != fl.NotLanded {
			t.Fatalf("a second settle: %d %v", code, m)
		}
		allow()
		if code, m := w.retry(run); code != 200 {
			t.Fatalf("retry: %d %v", code, m)
		}
		w.until(run, fl.RunDone)
		if got, want := keys(), []string{run + ":mk:1", run + ":mk:2"}; !slices.Equal(got, want) || w.effects() != 1 {
			t.Errorf("keys %v, want %v; %d effects", got, want, w.effects())
		}
	})
}

// retry asks the retry of the run as ann.
func (w *flowWorld) retry(run string) (int, map[string]any) {
	return w.call("POST", "/flow_runs/"+run+"/retry", "", "If-Match", w.etag("/flow_runs/"+run))
}

// TestSettleLandedGoesOnFromTheStep (FlowSettle settle_landed_continues; Go-must 5): the first send landed and its answer was lost; "landed" carries
// each output the step declares and no other, the step is completed with them, and the run goes on by itself: the driver moves it from incident to
// running by retry, its own write, and drives it from the next step. The step is not sent again.
func TestSettleLandedGoesOnFromTheStep(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		settleWindows(t)
		keys, allow := sendsLost(t, true)
		w := newFlowWorld(t, mk)
		run, row := w.unknownRun("landed", defOf(reserve("a", 40), `{"stepId":"b","operationId":"create_refund","requestBody":{"amount":41}}`), "a")
		landedAfter(t, row)
		rid := flowStr(w.refunds()[0], "id")
		for _, bad := range []string{`{"node":"a","landed":true}`, `{"node":"a","landed":true,"outputs":{"rid":"x","more":1}}`, `{"node":"b","landed":true,"outputs":{}}`} {
			if code, m := w.settle(run, bad); code != 422 {
				t.Errorf("%s: %d %v", bad, code, m)
			}
		}
		allow()
		if code, m := w.settle(run, `{"node":"a","landed":true,"outputs":{"rid":"`+rid+`"}}`); code != 200 {
			t.Fatalf("settle: %d %v", code, m)
		}
		if st := w.stepRows(run, "a")[0]; st["status"] != fl.StepCompleted || w.outputOf(run, "a") != rid {
			t.Fatalf("the step %v", st)
		}
		w.until(run, fl.RunDone)
		if got := keys(); len(got) != 2 || got[0] != run+":a:1" || got[1] != run+":b:2" || len(w.refunds()) != 2 || w.run(run)["try"] != float64(2) {
			t.Errorf("keys %v, refunds %v, the run %v", got, w.refunds(), w.run(run))
		}
	})
}

// TestARetryNeverReopensASettledStep (FlowSettle settle_landed_continues; Go-must 5): a driver that stops between the settle and its move leaves the
// run an incident and the step completed; a person's retry then goes on from the next step and never sends the settled one again (it would pay
// twice).
func TestARetryNeverReopensASettledStep(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		settleWindows(t)
		keys, allow := sendsLost(t, true)
		w := newFlowWorld(t, mk)
		run, row := w.unknownRun("crash", defOf(reserve("a", 40), `{"stepId":"b","operationId":"create_refund","requestBody":{"amount":41}}`), "a")
		landedAfter(t, row)
		rid := flowStr(w.refunds()[0], "id")
		allow()
		tuneOf(t).flowStopped.Store(true) // the driver stops before its move: the delivery of the settle moves nothing
		t.Cleanup(func() { tuneOf(t).flowStopped.Store(false) })
		if code, m := w.settle(run, `{"node":"a","landed":true,"outputs":{"rid":"`+rid+`"}}`); code != 200 {
			t.Fatalf("settle: %d %v", code, m)
		}
		w.quiet()
		if r, st := w.run(run), w.stepRows(run, "a"); r["status"] != fl.RunIncident || len(st) != 1 || st[0]["status"] != fl.StepCompleted {
			t.Fatalf("after the settle and no move: the run %v, the step %v", r["status"], st)
		}
		tuneOf(t).flowStopped.Store(false)
		if code, m := w.retry(run); code != 200 {
			t.Fatalf("retry: %d %v", code, m)
		}
		w.until(run, fl.RunDone)
		if got := keys(); len(got) != 2 || got[0] != run+":a:1" || got[1] != run+":b:2" || w.liveRefunds(40) != 1 || len(w.stepRows(run, "a")) != 1 {
			t.Errorf("keys %v, refunds %v, rows of a %v", got, w.refunds(), w.stepRows(run, "a"))
		}
	})
}

// TestSettleLandedIsUndone (FlowSettle settle_committed_iff_effect; Go-musts 5 and 6): a step settled landed is in the plan of a compensation, whose
// undo reads the outputs the claim carried: the effect is undone.
func TestSettleLandedIsUndone(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		settleWindows(t)
		_, allow := sendsLost(t, true)
		w := newFlowWorld(t, mk)
		run, row := w.unknownRun("undone", defOf(reserve("a", 40), `{"stepId":"hold","delay":"1h"}`), "a")
		landedAfter(t, row)
		rid := flowStr(w.refunds()[0], "id")
		allow()
		if code, m := w.settle(run, `{"node":"a","landed":true,"outputs":{"rid":"`+rid+`"}}`); code != 200 {
			t.Fatalf("settle: %d %v", code, m)
		}
		w.until(run, fl.RunRunning) // the driver went on, to the hold
		eventually(t, "the run holds", func() bool { return len(w.stepRows(run, "hold")) == 1 })
		w.mustMove(run, "compensate")
		w.until(run, fl.RunCompensated)
		if n := w.liveRefunds(40); n != 0 {
			t.Errorf("%d refunds left", n)
		}
	})
}

// TestATryFencesItsCall (FlowSettle Go-must 4b): a call takes effect only while its step row is of its run and node and active. A request of a try that
// was answered, of a try settled "not landed" while the next try runs, with the row of another node or of another run, is refused (422
// run_not_running) by z0's own api and makes nothing; the call of an active row is applied.
func TestATryFencesItsCall(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		settleWindows(t)
		keys, allow := sendsLost(t, false)
		w := newFlowWorld(t, mk)
		run, row := w.unknownRun("fence", defOf(mkStep, `{"stepId":"hold","delay":"1h"}`), "mk")
		landedAfter(t, row)
		if code, m := w.settle(run, `{"node":"mk","landed":false}`); code != 200 {
			t.Fatalf("settle: %d %v", code, m)
		}
		allow()
		if code, m := w.retry(run); code != 200 {
			t.Fatalf("retry: %d %v", code, m)
		}
		eventually(t, "the run holds", func() bool { return len(w.stepRows(run, "hold")) == 1 })
		fid := flowStr(w.run(run), "flow_id")
		other := w.start(fid, flowStr(w.run(run), "flow_version_id"), "bob", recB, "k2")
		eventually(t, "the other run holds", func() bool { return len(w.stepRows(other, "hold")) == 1 })
		rows := w.stepRows(run, "mk")
		if len(rows) != 2 || codeOf(rows[0]) != fl.NotLanded || rows[1]["status"] != fl.StepCompleted {
			t.Fatalf("the rows of mk: %v", rows)
		}
		live := runCtx(w, fid, run, fl.KeyForward, "zz") // an active row made for the node zz of the run
		var zz string
		_ = w.pool.QueryRow(t.Context(), `SELECT id::text FROM flow_steps WHERE flow_run_id = $1 AND node = 'zz'`, run).Scan(&zz)
		send := func(ctx context.Context, key string) int {
			code, _, _ := apiReq(ctx, w.app.engineAPI, "POST", "/refunds", `{"amount":40}`, "Idempotency-Key", key)
			return code
		}
		before := w.effects()
		for name, c := range map[string]struct {
			run, node, row string
		}{
			"the try settled not landed": {run, "mk", flowStr(rows[0], "id")},
			"the try answered":           {run, "mk", flowStr(rows[1], "id")},
			"another node's row":         {run, "yy", zz},
			"another run's row":          {other, "zz", zz},
		} {
			_, auth := runCall(map[string]any{"id": c.run, "flow_id": fid, "started_by": "bob"}, fl.KeyForward, c.node, c.row)
			if code := send(WithAuthority(w.app.carry(t.Context()), auth), "stray-"+name); code != 422 {
				t.Errorf("%s: %d, want 422 run_not_running", name, code)
			}
		}
		if w.effects() != before {
			t.Errorf("a stray call made a refund: %d, was %d", w.effects(), before)
		}
		if code := send(live, "live"); code != 201 || w.effects() != before+1 {
			t.Errorf("the call of an active row: %d", code)
		}
		var mine []string
		for _, k := range keys() {
			if strings.HasPrefix(k, run) {
				mine = append(mine, k)
			}
		}
		if !slices.Equal(mine, []string{run + ":mk:1", run + ":mk:2"}) {
			t.Errorf("the driver's keys %v", keys())
		}
	})
}

// TestSettleIsARowOfTheTable (Go-must 1): settle is judged by the table of flow_runs, $request.action settle: no row names it, 403; a row that asks
// for the kind of an agent refuses a person; one that asks for a person lets her. No kind is z0's own.
func TestSettleIsARowOfTheTable(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		settleWindows(t)
		sendsLost(t, false)
		w := newFlowWorld(t, mk)
		run, row := w.unknownRun("rows", defOf(mkStep), "mk")
		landedAfter(t, row)
		rows := func(kind string) string {
			r := `[{"key":"reads","when":{"field":"$request.action","in":["get","list"]},"then":{"effect":"allow"}},` +
				`{"key":"engine","when":{"field":"$request.handler","eq":"z0_flow"},"then":{"effect":"allow"}}`
			if kind != "" {
				r += `,{"key":"settle","when":{"all":[{"field":"$request.action","eq":"settle"},{"field":"$request.kind","eq":"` + kind + `"}]},"then":{"effect":"allow"}}`
			}
			return r + "]"
		}
		for _, c := range []struct {
			kind string
			want int
		}{{"", 403}, {"agent", 403}, {"person", 200}} {
			activate(t, w.app, "", flowRun{}, rows(c.kind))
			if code, m := w.settle(run, `{"node":"mk","landed":false}`); code != c.want {
				t.Errorf("rows for %q: %d %v, want %d", c.kind, code, m, c.want)
			}
		}
	})
}

// TestARowNeverSentIsSentAtResume (FlowSettle unsent_has_no_effect, settle_landed_on_unsent; Go-must 3): a row made just before a pause is never sent,
// and a pause longer than the window of its key does not make it unknown: at resume it is sent as a first send, its send stamped before it leaves.
func TestARowNeverSentIsSentAtResume(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		tuneOf(t).flowPoll.Set(40 * time.Millisecond)
		tuneOf(t).flowKeyWindow.Set(300 * time.Millisecond)
		t.Cleanup(func() { tuneOf(t).flowPoll.Set(0); tuneOf(t).flowKeyWindow.Set(0) })
		var mu sync.Mutex
		var w *flowWorld
		var run string
		var stamped []bool // at each send that reaches the api: the row says it was sent
		paused := false
		tap(t, func(next http.Handler, wr http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			r.Body = io.NopCloser(bytes.NewReader(body))
			mu.Lock()
			world, id, first := w, run, !paused && r.Method == "POST" && r.URL.Path == "/flow_steps" && bytes.Contains(body, []byte(`"mk"`))
			paused = paused || first
			mu.Unlock()
			if r.Method == "POST" && r.URL.Path == "/refunds" {
				var n int
				err := world.pool.QueryRow(r.Context(), `SELECT count(*) FROM flow_steps WHERE flow_run_id = $1 AND node = 'mk' AND sends = 1 AND sent_at IS NOT NULL AND last_sent_at = sent_at`, id).Scan(&n)
				mu.Lock()
				stamped = append(stamped, err == nil && n == 1)
				mu.Unlock()
			}
			next.ServeHTTP(wr, r)
			if first { // the row is made: the run is paused before its send
				if code := world.move(id, "pause"); code != 200 {
					t.Errorf("pause: %d", code)
				}
			}
		})
		world := newFlowWorld(t, mk)
		fid, vid := world.flow("paused", defOf(delayed, mkStep))
		world.rows(fid)
		id := world.start(fid, vid, "bob", "", "k1")
		mu.Lock()
		w, run = world, id
		mu.Unlock()
		world.until(id, fl.RunPaused)
		st := world.stepRows(id, "mk")
		if len(st) != 1 || st[0]["status"] != fl.StepActive || st[0][fl.SendsKey] != nil || st[0][fl.SentAtKey] != nil {
			t.Fatalf("the row of the paused step: %v", st)
		}
		waitUntil(t, time.Now().Add(500*time.Millisecond)) // longer than the window of the key
		world.mustMove(id, "resume")
		world.until(id, fl.RunDone)
		mu.Lock()
		defer mu.Unlock()
		if st := world.stepRows(id, "mk"); len(st) != 1 || st[0]["status"] != fl.StepCompleted || world.effects() != 1 || !slices.Equal(stamped, []bool{true}) {
			t.Errorf("the step %v, %d effects, stamped before each send %v", st, world.effects(), stamped)
		}
	})
}
