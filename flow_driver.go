// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	fl "github.com/agentum-cloud/z0/internal/flow"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/outbox"
)

// The driver of the flow runs (docs/flow.md, "A run"): the handler z0_flow reads a run, does its next step as the account of its flow,
// and writes what it did into the rows, one write at a time through its api. It keeps nothing in memory between deliveries: the rows say
// where the run is, so a runner that dies or two that meet do no step twice (a send is made again under the same Idempotency-Key).

// tunable is a duration a test may change while the runners of its app go on: atomic, and the default its reader gives when it is zero
// (Set(0) restores it).
type tunable struct{ n atomic.Int64 }

func (t *tunable) Set(d time.Duration) { t.n.Store(int64(d)) }

func (t *tunable) get(def time.Duration) time.Duration {
	if n := t.n.Load(); n != 0 {
		return time.Duration(n)
	}
	return def
}

// tuning is the test seams of one app, the config's: a test gives its apps its own, so it changes no other test's app. Each is atomic (a
// test sets it while the runners of its app read it), and the zero value of each, as a nil tuning, is the default.
type tuning struct {
	// flowPoll is how long until what could not be answered now is asked again: 10 seconds.
	flowPoll tunable
	// flowWaitPollTest, when above zero, is P of a wait (the setting's lowest is ten seconds).
	flowWaitPollTest tunable
	// flowKeyWindow is W, how long the receiving app remembers an Idempotency-Key (24 hours) less a margin, 23 hours: a step is sent again only
	// while now + L < its first send + W, on the database's clock (fl.Sending).
	flowKeyWindow tunable
	// flowSendDeadline is how long one send of a call may take, from the committed instant of that send: 30 seconds. L is twice it.
	flowSendDeadline tunable
	// handlerGrace is how long a stopping App waits for the handler in flight, and for the file sweep: 30 seconds. After it the message stays
	// claimed, and its lease ends.
	handlerGrace tunable
	// purgeEvery is how often the Idempotency-Keys older than rest.KeyTTL are forgotten, retention runs and the files are swept: an hour.
	purgeEvery tunable
	// settingsPoll is how often a live setting is reread from the resource: a second.
	settingsPoll tunable
	// instanceBeat is P, how often the instance writes its heartbeat: model.InstanceBeat.
	instanceBeat tunable
	// flowTap wraps the api the driver writes through; nil is no wrapper.
	flowTap atomic.Pointer[func(http.Handler) http.Handler]
	// flowStopped says the handler of the runs drives nothing: the test writes the rows of a run itself.
	flowStopped atomic.Bool
	// tuneOutbox adjusts each runner (its lease and poll) before it starts.
	tuneOutbox atomic.Pointer[func(*outbox.Runner)]
	// purgeStore forgets the keys in place of rest.PurgeKeys.
	purgeStore atomic.Pointer[func(context.Context, model.Store, time.Time) (int, error)]
	// noKEKCheck lets the app start with no key encryption key where it needs one (kekNeed): a test of what a write does then.
	noKEKCheck atomic.Bool
}

// of is t, or the defaults when t is nil (a config or an App built by hand).
func (t *tuning) of() *tuning {
	if t == nil {
		return new(tuning)
	}
	return t
}

func (t *tuning) poll() time.Duration      { return t.of().flowPoll.get(10 * time.Second) }
func (t *tuning) waitPoll() time.Duration  { return t.of().flowWaitPollTest.get(0) }
func (t *tuning) keyWindow() time.Duration { return t.of().flowKeyWindow.get(23 * time.Hour) }
func (t *tuning) grace() time.Duration     { return t.of().handlerGrace.get(30 * time.Second) }
func (t *tuning) purge() time.Duration     { return t.of().purgeEvery.get(time.Hour) }
func (t *tuning) settings() time.Duration  { return t.of().settingsPoll.get(time.Second) }
func (t *tuning) beat() time.Duration      { return t.of().instanceBeat.get(model.InstanceBeat) }

// sending is the clock of a call's send that the Hook of a step reads: W and the deadline of one send.
func (t *tuning) sending() fl.Sending {
	return fl.Sending{Window: t.keyWindow(), Deadline: t.of().flowSendDeadline.get(30 * time.Second)}
}

// tapped is api as the driver writes through it, wrapped by the test's tap when there is one.
func (e *flowEngine) tapped(api http.Handler) http.Handler {
	if f := e.tune.of().flowTap.Load(); f != nil {
		return (*f)(api)
	}
	return api
}

// flowEngine is the driver as the app holds it: the catalogue of its operations, set at assembly.
type flowEngine struct {
	ops fl.Ops
	// clock, when a test sets it on its app's engine, is the clock the schedules are due by (atomic: the runner of the app reads it).
	clock atomic.Pointer[func() time.Time]
	tune  *tuning // the test seams of the app
}

// now is the instant a schedule is due by: the real clock, or the test's. The waits and the steps of a run read the real clock, and the
// database's clock still ends a delay (the Hook of a step).
func (e *flowEngine) now() time.Time {
	if f := e.clock.Load(); f != nil {
		return (*f)()
	}
	return time.Now()
}

// handler is the one outbox handler of the engine: a run is driven from the event of its creation.
func (e *flowEngine) handler() Handler {
	return Handler{
		Name: fl.HandlerName,
		Match: func(ctx context.Context, r Request) []string {
			switch {
			case r.Resource == fl.ResRun && (r.Op == OpCreate || fl.Drives(r.Action, r.New)): // a run is driven when it is made, and again when an operator retries, resumes or compensates it, or settles a step as landed
				return []string{"run"}
			case r.Resource == fl.ResFlow && r.Action == "activate": // the row of a schedule: the version put in force, as this transaction reads it
				vid, _ := r.New["active_version_id"].(string)
				v, found, err := ReaderFrom(ctx).Get(fl.ResVersion, vid)
				if err != nil {
					slog.Error("flow: the version of an activation could not be read", "version", vid, "error", err.Error())
					panic(err) // the database's error: the write is run again
				}
				if found && fl.Scheduled(v["definition"]) {
					return []string{flowScheduleTag + ":" + vid}
				}
				return nil
			case fl.OwnResource(r.Resource):
				return nil // the engine's own resources start nothing and wake nothing
			}
			tags := e.matchTriggers(ctx, r)
			if len(tags) > 0 && r.Via != "" { // the run it starts acts through whoever the writer acted through: the event carries the chain in a tag
				tags = append(tags, flowViaTag+r.Via)
			}
			if e.waitedFor(ctx, r) {
				tags = append(tags, flowWakeTag)
			}
			return tags
		},
		Func: func(ctx context.Context, api http.Handler, ev Event) error {
			if e.tune.of().flowStopped.Load() {
				return nil
			}
			run := &flowRunner{e: e, ctx: ctx, api: e.tapped(api), id: ev.RecordID}
			if ev.Resource == fl.ResRun {
				switch {
				case ev.Action == fl.ActionSettle: // a settle has a row only when its step landed (Match)
					return run.settled(ev)
				case ev.Op != OpCreate && !fl.Drives(ev.Action, nil):
					return nil
				}
				return run.driveSafe()
			}
			var first error
			via := ""
			for _, tag := range ev.Tags {
				if v, ok := strings.CutPrefix(tag, flowViaTag); ok {
					via = v
				}
			}
			for _, tag := range ev.Tags {
				var err error
				if vid, ok := strings.CutPrefix(tag, flowStartTag); ok {
					err = run.trigger(ev, vid, via)
				} else if vid, ok := strings.CutPrefix(tag, flowDueTag); ok {
					err = run.due(ev, vid)
				} else if tag == flowWakeTag {
					err = run.wake(ev)
				} else if vid, ok := strings.CutPrefix(tag, flowScheduleTag+":"); ok && ev.Resource == fl.ResFlow {
					err = run.fire(ev, vid)
				}
				if first == nil {
					first = err
				}
			}
			return first
		},
	}
}

// flowStartTag marks the tag of a write that starts a version: flowStartTag + the id of the version.
const flowStartTag = "start:"

// flowDueTag marks the tag of a write of a record that an `at` version in force watches: flowDueTag + the id of the version.
const flowDueTag = "due:"

// flowViaTag marks the tag that holds the Via of the write, the accounts its actor acted through: flowViaTag + the chain.
const flowViaTag = "via:"

// flowWakeTag marks a write of a record that a run waits for.
const flowWakeTag = "wake"

// waitedFor says a run waits for the record the write touched: one indexed read of flow_waits through the write's own transaction, so a
// registration that commits alongside the write makes the database abort one of them and the retry sees the other (the wake cannot be lost, and
// the write that lands before the registration is seen by the registration).
func (e *flowEngine) waitedFor(ctx context.Context, r Request) bool {
	if r.Op == OpGet || r.Op == OpList {
		return false
	}
	rec := r.New
	if rec == nil {
		rec = r.Old
	}
	id, _ := rec["id"].(string)
	if id == "" {
		return false
	}
	ws, err := ReaderFrom(ctx).List(fl.ResWait, 1, Eq("resource", r.Resource), Eq("target_id", id), Eq("status", fl.WaitWaiting))
	if err != nil {
		slog.Error("flow: the waits for a write could not be read", "resource", r.Resource, "error", err.Error())
		panic(err) // the database's error: the write is run again
	}
	return len(ws) > 0
}

// matchTriggers tags a write with each version in force whose trigger it is: the type is <resource>.<move, else op>, the criteria hold on the
// record the write left and, with fields, one of them changed. It reads the versions through the write's own transaction, so a version
// activated before the write is seen and one activated after it never is. A version with `at` on the write's resource (trigger_type
// at:<resource>) tags it flowDueTag + its id when the record the write left has a due after the flow's activation, with no judgement of the
// criteria: they are judged at the due, by the delivery of the row (due, which names FlowAt.due_attempted), which commits with the write or not at all.
// Law: FlowTrigger.judged_at_write
func (e *flowEngine) matchTriggers(ctx context.Context, r Request) []string {
	if r.Op == OpGet || r.Op == OpList || r.New == nil && r.Op != OpDelete {
		return nil
	}
	typ := r.Resource + "." + string(r.Op)
	if r.Action != "" {
		typ = r.Resource + "." + r.Action
	}
	var tags []string
	failed := func(err error) {
		slog.Error("flow: the triggers of a write could not be read", "resource", r.Resource, "error", err.Error())
		panic(err) // the database's error: the write is run again
	}
	// every flow of the type or with a date on the resource (the flows whose version in force has it, copied to the flow by its activation), a page
	// at a time, oldest first
	err := model.EachPage(ReaderFrom(ctx), fl.ResFlow, []Filter{model.CondIn("trigger_type", typ, fl.KeyAt+r.Resource)}, func(fs []map[string]any) (bool, error) {
		pointers := make([]any, 0, len(fs))
		activated := map[string]string{} // the activation of the flow of each version in force
		for _, f := range fs {
			if v := flowStr(f, "active_version_id"); v != "" {
				pointers = append(pointers, v)
				activated[v] = flowStr(f, fl.ActivatedKey)
			}
		}
		if len(pointers) == 0 {
			return false, nil
		}
		vs, err := ReaderFrom(ctx).List(fl.ResVersion, model.MaxLimit, model.CondIn("id", pointers...))
		if err != nil {
			failed(err)
		}
		for _, v := range vs {
			id := flowStr(v, "id")
			if a, isAt := fl.AtOf(v["definition"]); isAt {
				if dueAfter(a, r, activated[id]) {
					tags = append(tags, flowDueTag+id)
				}
				continue
			}
			switch fires, err := e.ops.Fires(r.Resource, v["definition"], r.At, r.Old, r.New); {
			case err != nil: // a version in force that cannot be judged: this write is a logged 500 until it is replaced
				slog.Error("flow: a trigger in force cannot be judged", "version", id, "error", err.Error())
				panic(err)
			case fires:
				tags = append(tags, flowStartTag+id)
			}
		}
		return false, nil
	})
	if err != nil {
		failed(err)
	}
	return tags
}

// dueAfter says the write r leaves a record of the `at` trigger a whose due is after act, the activation of its flow: no delete, no empty due, and no
// due at or before the activation, which no path runs.
// Law: FlowAt.no_run_before_activation
func dueAfter(a fl.At, r Request, act string) bool {
	if r.Op == OpDelete || r.New == nil || a.Resource != r.Resource {
		return false
	}
	at, err := time.Parse(time.RFC3339Nano, act)
	d, has := a.Due(r.New)
	return err == nil && has && d.After(at)
}

// trigger makes the run of version vid for the event: as the account of its flow reads the record, and through the engine's api makes the run
// with trigger_key event:version. A second delivery meets the unique key and is done. A run of the flow that is live for the record is no run:
// one line in the log, and the delivery is done. via is the chain the writer acted through (the tag of the event): the run's starter is the writer,
// and the accounts behind the writer stay in the run's chain.
func (r *flowRunner) trigger(ev Event, vid, via string) error {
	ver, _, ok := r.get("/flow_versions/" + vid)
	if !ok {
		return r.later()
	}
	fid := flowStr(ver, "flow_id")
	flow, _, ok := r.get("/flows/" + fid)
	if !ok {
		return r.later()
	}
	res, found := r.e.ops.Resource(ev.Resource)
	if !found {
		return nil
	}
	// The read is the flow's account as a run reads (runPrincipal): the flow's id, a service, the chain the run will have as its Via. The run has no
	// id yet, so it has no run_id and no token_kind=run (a run's token is one of a run that exists, and the fence of S13 asks for that run): it names
	// the trigger_key the run will have instead.
	key := ev.ID + ":" + vid
	as := WithAuthority(context.WithoutCancel(r.ctx), As(Principal{Actor: fid, Via: model.Chain(via, ev.Actor), Kind: KindService,
		Claims: map[string]any{"trigger_key": key}}))
	// A delete trigger's record is a deleted one: the get a client makes of it is the z0 Hypermedia one (the table asked as for a live record, then
	// with IncludeDeleted; policy-reference.md), whose document is the record and its _links, _controls and _fields, which the input does not take.
	var hdr []string
	if ev.Op == OpDelete {
		hdr = []string{"Accept", "application/vnd.z0+json"}
	}
	code, rec, _ := r.do(as, "GET", "/"+res.Plural+"/"+url.PathEscape(ev.RecordID), nil, hdr...)
	for k := range rec {
		if hdr != nil && strings.HasPrefix(k, "_") {
			delete(rec, k)
		}
	}
	switch {
	case code == 200:
	case code >= 400 && code < 500 && code != 408 && code != 429: // the flow may not read it, or it is gone: no run
		slog.Warn("flow: a trigger made no run", "event", ev.ID, "version", vid, "status", code)
		return nil
	default:
		return r.later()
	}
	body := map[string]any{"flow_id": fid, "flow_version_id": vid, "started_by": ev.Actor, "record_id": ev.RecordID, "trigger_key": key,
		"one_per_record": flow[fl.OneRunKey] != false, "input": r.e.ops.Input(ev.Resource, rec)}
	if via != "" {
		body["started_via"] = fl.ViaList(via)
	}
	switch code, m, _ := r.do(r.ctx, "POST", "/flow_runs", body); {
	case code == 201:
		return nil
	case contended(code, m):
		return r.later()
	case code == 409:
		if !strings.Contains(fmt.Sprint(m["errors"]), "trigger_key") {
			slog.Info("flow: a trigger made no run, a run of the flow is live for the record", "flow", fid, "version", vid, "record", ev.RecordID, "event", ev.ID)
		}
		return nil
	case code >= 400 && code < 500 && code != 408 && code != 429:
		return fmt.Errorf("flow: the run of version %s was refused: %d", vid, code)
	}
	return r.later()
}

// runPrincipal is the account of a flow as one of its runs acts: the actor is the flow's id (a rename keeps its grants, a flow made again under
// the name has none), a service and never a person, the run's token kind in its claims, no scopes. Its Via is the chain of the run (principalOf):
// the accounts its starter acted through, then the starter, so a row that reads $actor.via sees every one of them, an agent behind a person
// and the flow behind a flow included; the publisher plays no part.
func runPrincipal(flowID, runID, chain string) Principal {
	return Principal{Actor: flowID, Via: chain, Kind: KindService, Claims: map[string]any{"token_kind": "run", "run_id": runID}}
}

// runCall is the account of run as it makes one call under a key of kind key for the step node (principalOf, whose claims also say the kind of
// key and the step), and the authority of that call: the account, and the guard that makes the write that takes effect ask its run and the step
// row (row, "" before the row is made: no write then) in its own transaction (fl.TokenGuard), put on the context the api of the handler applies.
// [As] keeps no token_kind, and the run's is real (the engine's own), so the authority is built without the strip.
func runCall(run map[string]any, key, node, row string) (Principal, Authority) {
	p := principalOf(run)
	claims := maps.Clone(p.Claims)
	claims["key"], claims["node"] = key, node
	p.Claims = claims
	guard := fl.TokenGuard(flowStr(run, "id"), key, node, row)
	return p, Authority{func(ctx context.Context) (context.Context, bool) {
		ctx, ok := asPrincipal(model.Unmarked(ctx), p)
		if !ok {
			return nil, false
		}
		return fl.WithTxGuard(ctx, guard), true
	}}
}

type flowRunner struct {
	e   *flowEngine
	ctx context.Context
	api http.Handler
	id  string
	// wrote is the row the last makeRow made or answer wrote, as the api answered it; nil when that write was not ours (another runner was first)
	// or none was made. The item loop of an each reads it instead of every row of the run again.
	wrote map[string]any
}

func flowStr(m map[string]any, k string) string { s, _ := m[k].(string); return s }

// wall is the real clock of a run's waits and steps: a schedule test moves the engine's now, never this.
func wall() time.Time { return time.Now() }

// stepInstant is the instant a step is decided at, as its row keeps it (fl.DecidedAtKey, to the microsecond of the column): the drive that decides it
// reads the very instant every later drive reads back.
func stepInstant() time.Time { return wall().Truncate(time.Microsecond) }

// later is the retry of what could not be answered now: one poll of the app away.
func (r *flowRunner) later() error { return RetryAt(time.Now().Add(r.e.tune.poll())) }

// contended says the answer of a create of a run is the contention of its write budget (a 409 coded contention: the create could not be serialized and
// made nothing), which is made again, where every other 409 says the run is there (its trigger_key, or a live run of the flow for the record).
func contended(code int, m map[string]any) bool {
	return code == http.StatusConflict && m["code"] == "contention"
}

// do is one call through api: the status, the answer and its ETag.
func (r *flowRunner) do(ctx context.Context, method, path string, body any, hdr ...string) (int, map[string]any, string) {
	var rd *bytes.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return 0, nil, ""
		}
		rd = bytes.NewReader(b)
	} else {
		rd = bytes.NewReader(nil)
	}
	req := httptest.NewRequestWithContext(ctx, method, path, rd)
	req.Header.Set("Content-Type", "application/json")
	if method == http.MethodPatch {
		req.Header.Set("Content-Type", "application/merge-patch+json")
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	w := httptest.NewRecorder()
	r.api.ServeHTTP(w, req)
	var m map[string]any
	dec := json.NewDecoder(w.Body)
	dec.UseNumber()
	_ = dec.Decode(&m)
	return w.Code, m, w.Header().Get("ETag")
}

func (r *flowRunner) get(path string) (map[string]any, string, bool) {
	code, m, tag := r.do(r.ctx, "GET", path, nil)
	return m, tag, code == 200
}

// rows are the steps of the run by node: the latest try of each.
func (r *flowRunner) rows() (map[string]map[string]any, bool) {
	out := map[string]map[string]any{}
	for cursor := ""; ; { // every page: the rows grow with each retry and each undo, and a list cut short is never acted on
		page, _, ok := r.get("/flow_steps?limit=200&flow_run_id=" + url.QueryEscape(r.id) + "&cursor=" + url.QueryEscape(cursor))
		if !ok {
			return nil, false
		}
		items, _ := page["items"].([]any)
		for _, x := range items {
			m, _ := x.(map[string]any)
			if n := flowStr(m, "node"); m != nil && (out[n] == nil || tryOf(m) > tryOf(out[n])) {
				out[n] = m
			}
		}
		if cursor = flowStr(page, "next"); cursor == "" {
			return out, true
		}
	}
}

func tryOf(m map[string]any) int {
	n, _ := m["try"].(json.Number)
	i, _ := n.Int64()
	return int(i)
}

// driveSafe is drive as one delivery of one run: a panic, or an error that no waiting mends (a refusal of the api that will be the same again), is
// this run's alone. The run is made an incident in a write of its own and the delivery is done, so the runs of the other deliveries go on, and
// this one is not delivered again and again to the same end.
func (r *flowRunner) driveSafe() (err error) {
	defer func() {
		if p := recover(); p != nil {
			slog.Error("flow: the driver panicked for a run", "run", r.id, "panic_type", fmt.Sprintf("%T", p)) // the type, never the value: it may hold the app's data
			err = r.stuck(fl.WhyDriver, "")
		}
	}()
	if err = r.drive(); err != nil {
		var wait *outbox.WaitError
		if !errors.As(err, &wait) {
			slog.Warn("flow: the driver failed for a run", "run", r.id, "error", err.Error())
			err = r.stuck(fl.WhyDriver, "")
		}
	}
	return err
}

// settled is the delivery of a settle whose step landed: the run goes on by itself, as a person's retry would make it. The driver moves it from
// incident to running by the move retry, its own write through its api (the path of its other moves of the run), and drives it from the step after
// the settled one, which is completed and never sent again. A run moved since the settle (its version is not the event's: a person retried,
// compensated or terminated it) is that move's; a retry refused (another step of the run is still unknown) or not let through by the rows leaves the
// run an incident, for a person's retry. A driver that stops before its move leaves the same: the step completed, the run an incident.
// Law: FlowSettle.settle_landed_continues
func (r *flowRunner) settled(ev Event) error {
	run, tag, ok := r.get("/flow_runs/" + r.id)
	if !ok {
		return r.later()
	}
	n, _ := run["version"].(json.Number)
	if v, _ := n.Int64(); flowStr(run, "status") != fl.RunIncident || v != ev.Version {
		return nil
	}
	switch code, m, _ := r.do(r.ctx, "PATCH", "/flow_runs/"+r.id, map[string]any{"status": fl.RunRunning}, "If-Match", tag); {
	case code == http.StatusOK:
		return r.driveSafe()
	case code >= 500 || code == http.StatusRequestTimeout || code == http.StatusTooManyRequests || contended(code, m):
		return r.later()
	default:
		slog.Info("flow: a run settled as landed stays an incident", "run", r.id, "status", code, "faults", faultCodes(m))
		return nil
	}
}

// stuck makes the run an incident for why at the step node when it still runs, with the version it reads now; a run that is not running any longer
// is left as it is.
func (r *flowRunner) stuck(why, node string) error {
	run, tag, ok := r.get("/flow_runs/" + r.id)
	if !ok {
		return r.later()
	}
	if status := flowStr(run, "status"); status != fl.RunRunning && status != fl.RunCompensating {
		return nil
	}
	return r.incident(tag, why, node)
}

// drive does the steps of the run, one after another, until it ends, must wait (RetryAt) or is no longer running.
func (r *flowRunner) drive() error {
	for range 1000 {
		if r.ctx.Err() != nil {
			return RetryAt(wall())
		}
		run, tag, ok := r.get("/flow_runs/" + r.id)
		if !ok {
			return r.later()
		}
		status := flowStr(run, "status")
		if status != fl.RunRunning && status != fl.RunCompensating {
			return nil // ended, paused or an incident: a move of a person wakes it again
		}
		if len(model.ViaIDs(principalOf(run).Via)) > fl.MaxChain { // flows that start one another with no end stop here
			return r.incident(tag, fl.WhyChain, "")
		}
		ver, _, ok := r.get("/flow_versions/" + flowStr(run, "flow_version_id"))
		if !ok {
			return r.later()
		}
		steps, err := fl.StepsOf(ver["definition"])
		if err != nil {
			slog.Warn("flow: the run is an incident", "run", r.id, "why", err.Error())
			return r.settle(tag, fl.RunIncident, "", fl.WhyDriver)
		}
		rows, ok := r.rows()
		if !ok {
			return r.later()
		}
		next := r.advance
		if status == fl.RunCompensating {
			next = r.undo
		}
		if again, err := next(run, tag, ver["definition"], steps, rows); err != nil || !again {
			return err
		}
	}
	return RetryAt(wall())
}

// whyText is why as the run keeps it: the first 40 bytes, cut at a rune and never in the middle of one.
func whyText(why string) string { return strings.ToValidUTF8(why[:min(len(why), 40)], "") }

// settle moves the run to status, with the version of the run it read: a run a person moved meanwhile is read again. An incident also writes why
// (the code, at most 40 characters) and the step it stopped at (none, for a fault of the driver).
func (r *flowRunner) settle(tag, status, node, why string) error {
	body := map[string]any{"status": status}
	if why != "" {
		body["why"] = whyText(why)
		if node != "" {
			body["node"] = node
		}
	}
	switch code, m, _ := r.do(r.ctx, "PATCH", "/flow_runs/"+r.id, body, "If-Match", tag); {
	case code == 200:
		return nil
	case code == http.StatusUnprocessableEntity && slices.Contains(faultCodes(m), "ended"): // a run that is over does not change: another runner or a stop was first
		return nil
	case code == 412:
		return RetryAt(wall())
	case code >= 400 && code < 500 && code != 429 && code != 408:
		return fmt.Errorf("flow: the run %s cannot be moved to %s: %d", r.id, status, code)
	}
	return r.later()
}

// incident moves the run to incident for a reason (a code: fl.Why*, or the code of the step's refused call), writes it on the run with the step, and
// says it in the log.
func (r *flowRunner) incident(tag, why, step string) error {
	slog.Warn("flow: the run is an incident", "run", r.id, "why", why, "step", step)
	return r.settle(tag, fl.RunIncident, step, why)
}

// outcomeOf is the member of the outcome of a step row, "ok" or "no".
func outcomeOf(row map[string]any, k string) map[string]any {
	o, _ := row["outcome"].(map[string]any)
	m, _ := o[k].(map[string]any)
	return m
}

// remade says a failed row of a step is made again as the run's try: a failure of a lower try, one an operator retried; never one of this try (the
// run's incident), and never one whose outcome is unknown, whatever its try: its call may have landed, and the next try is sent under the next key.
// Law: FlowSettle.move_needs_nothing_landed
func remade(row map[string]any, try int) bool {
	return tryOf(row) < try && flowStr(outcomeOf(row, "no"), "code") != fl.OutcomeUnknown
}

// advance does the next step of the run; it answers whether the rows changed so that they are read again. The steps go in order, each decided
// once, at one instant its row keeps (fl.DecidedAtKey): a step that is over is read back and its `end` judged at that instant, so it gives the
// answer it gave whatever the clock of this drive; a step with no row is judged on `when` at a new instant (a row that exists is never judged
// again), then called or delayed; a wait judges its `when` when it registers, and never while its row stands (wait).
// Law: FlowSteps.redrive_extends
func (r *flowRunner) advance(run map[string]any, tag string, def any, steps []fl.Step, rows map[string]map[string]any) (bool, error) {
	in, _ := run["input"].(map[string]any)
	rd := fl.Reading{Input: in, Done: map[string]map[string]any{}}
	try := tryOf(run) // the try of every row made now: an operator's retry makes it higher than the try of a row that failed before it
	for _, s := range steps {
		row := rows[s.ID]
		if flowStr(row, "status") == fl.StepSkipped {
			continue
		}
		if out, ok := fl.Kept(s, row); ok {
			rd.Done[s.ID] = out
			if s.End == nil {
				continue
			}
			switch t, err := fl.Judge(s.End, fl.DecidedAt(row), r.e.ops.FoldOf(def), r.e.ops.Slots(def, steps, rd)); {
			case err != nil || t == model.TriUnknown:
				return false, r.incident(tag, fl.WhyEnd, s.ID)
			case t == model.TriTrue:
				return false, r.settle(tag, fl.RunDone, "", "")
			}
			continue
		}
		if s.Each != nil { // its snapshot row is the row that is there: the step has its own `when`, its failure and its retry
			return r.each(run, tag, def, steps, s, rows, rd)
		}
		retried := false
		if flowStr(row, "status") == fl.StepFailed { // a refusal the step kept and did not list, or the end of a wait: the run stops, the steps stay
			if !remade(row, try) {
				return false, r.incident(tag, cmp.Or(flowStr(outcomeOf(row, "no"), "code"), fl.WhyCall), s.ID)
			}
			row, retried = nil, true
		}
		if s.Wait != nil {
			return r.wait(tag, def, steps, s, rd, try, retried)
		}
		at := stepInstant()
		if s.When != nil && row == nil && !retried { // a row that is there decides: it was made when `when` was TRUE, and is never judged again
			switch t, err := fl.Judge(s.When, at, r.e.ops.FoldOf(def), r.e.ops.Slots(def, steps, rd)); {
			case err != nil || t == model.TriUnknown:
				return false, r.incident(tag, fl.WhyWhen, s.ID)
			case t == model.TriFalse:
				return r.skip(s, try, at)
			}
		}
		if s.Operation == "" {
			return r.delay(s, row, try, at)
		}
		return r.call(run, tag, def, steps, s, row, rd, at)
	}
	return false, r.settle(tag, fl.RunDone, "", "")
}

// skip makes the row of a step whose `when` is FALSE at at, already skipped: one write, so that no crash leaves an active row for a step that was
// skipped (the replay would find the row and send).
func (r *flowRunner) skip(s fl.Step, try int, at time.Time) (bool, error) {
	b := stepBody(r.id, s, try, "", at)
	b["status"], b["outcome"] = fl.StepSkipped, map[string]any{"skipped": map[string]any{}}
	return r.makeRow(b)
}

// makeRow writes the row of a step. A run that no longer runs makes none (the Hook says not_running): the delivery is done, and a move that runs the
// run again goes on from the rows there are. A row refused because an earlier try of the node was sent and has no stored outcome (the Hook says
// outcome_unknown: that call may have landed) makes the run an incident outcome_unknown at the node, for a person to settle; the row is not made. A
// row refused because another drive registered a wait of the try (decided) is no fault: the rows changed, and the next read follows the wait.
// Law: FlowSettle.move_needs_nothing_landed
func (r *flowRunner) makeRow(b map[string]any) (bool, error) {
	code, m, tag := r.do(r.ctx, "POST", "/flow_steps", b)
	switch {
	case code == http.StatusCreated:
		r.wrote = m
	case code == http.StatusUnprocessableEntity && slices.Contains(faultCodes(m), fl.OutcomeUnknown):
		return false, r.stuck(fl.OutcomeUnknown, flowStr(b, "node"))
	case overtaken(code, m): // a wait of the try decides it: read the rows again
		return true, nil
	}
	return r.makeRowWrite(code, m, tag)
}

// overtaken says a write of a row was refused because another drive wrote first: a wait or a row of the try decided it (decided), or a send was
// recorded since this drive read the row (bad_send). The Hook refuses before the version check would answer 412; the rows changed, which is no
// fault: the driver reads them again.
func overtaken(code int, m map[string]any) bool {
	return code == http.StatusUnprocessableEntity && slices.ContainsFunc(faultCodes(m), func(c string) bool { return c == fl.Decided || c == fl.BadSend })
}

// bookkeeping says what an answer of the api to a write of a row means for the delivery: the rows changed (201, or 409 and 412 where another
// runner was first), or it fails (a refusal that no waiting mends) or waits.
func (r *flowRunner) bookkeeping(code int) (again bool, err error) {
	switch {
	case code == 200 || code == 201 || code == 409 || code == 412:
		return true, nil
	case code >= 400 && code < 500 && code != 408 && code != 429:
		return false, fmt.Errorf("flow: a row of the run was refused: %d", code)
	}
	return false, r.later()
}

// stepBody is the row of a step decided at the instant at, which the row keeps (fl.DecidedAtKey).
func stepBody(run string, s fl.Step, try int, ifMatch string, at time.Time) map[string]any {
	b := map[string]any{"flow_run_id": run, "node": s.ID, "try": try, "status": fl.StepActive, fl.DecidedAtKey: model.TimeText(at)}
	if ifMatch != "" {
		b["if_match"] = ifMatch
	}
	return b
}

// delay makes the row of a delay step the first time the step is reached, and ends it when the instant of the row plus the delay has come: the
// row is the timer, so a runner that starts later counts from the first one's instant.
func (r *flowRunner) delay(s fl.Step, row map[string]any, try int, at time.Time) (bool, error) {
	if row == nil {
		return r.makeRow(stepBody(r.id, s, try, "", at))
	}
	made, _ := time.Parse(time.RFC3339Nano, flowStr(row, "created_at"))
	if due := made.Add(s.Delay); wall().Before(due) {
		return false, RetryAt(due)
	}
	return r.answer(row, "completed", map[string]any{"ok": map[string]any{}}, made.Add(s.Delay))
}

// answer writes the answer of a step once, with the version of the row it reads now.
func (r *flowRunner) answer(row map[string]any, status string, outcome map[string]any, due time.Time) (bool, error) {
	cur, tag, ok := r.get("/flow_steps/" + flowStr(row, "id"))
	if !ok {
		return false, r.later()
	}
	if cur["outcome"] != nil {
		return true, nil // another runner wrote it
	}
	code, m, _ := r.do(r.ctx, "PATCH", "/flow_steps/"+flowStr(row, "id"), map[string]any{"status": status, "outcome": outcome}, "If-Match", tag)
	if code == http.StatusOK {
		r.wrote = m
	}
	if code == 422 { // another runner answered after the read above: the rule of the step (answered) speaks before the version does
		if now, _, ok := r.get("/flow_steps/" + flowStr(row, "id")); ok && now["outcome"] != nil {
			return true, nil
		}
	}
	if code == 422 && !due.IsZero() { // the database's clock says the delay is not over yet
		return false, RetryAt(due.Add(time.Second))
	}
	return r.bookkeeping(code)
}

// call sends the call of a step as the account of the run's flow. The first time, the record it acts on is read as that account, the rules are
// asked once whether it may send, and only then the row of the step is made, with the version of the record. A call refused before it is sent (the
// rules say no, the record cannot be read, the operation is gone) is made as a failed row with its code (refused): the run then ends in an incident
// like any refused call, and nothing was sent. The values are bound at the instant the step is decided at: at for a step with no row, which the
// row keeps, and the row's own for a step that has one, so every send carries the body the rules judged.
// Law: FlowSteps.redrive_same_body
func (r *flowRunner) call(run map[string]any, tag string, def any, steps []fl.Step, s fl.Step, row map[string]any, rd fl.Reading, at time.Time) (bool, error) {
	if row != nil {
		at = fl.DecidedAt(row)
	}
	op, res, found := r.e.ops.Find(s.Operation)
	if !found {
		if row != nil { // made before: it may have been sent, so its row stays as it is
			return false, r.incident(tag, fl.CallOperationGone, s.ID)
		}
		return r.refused(s, tryOf(run), http.StatusNotFound, fl.CallOperationGone, at)
	}
	env := r.e.ops.Env(def, steps, rd, at)
	for _, v := range []*map[string]any{&s.Parameters, &s.Body} { // a value that cannot be computed (it reads a step that did not complete) is never sent
		bound, ok := r.e.ops.Values(s.Operation, *v, env)
		if !ok {
			return false, r.incident(tag, fl.WhyValue, s.ID)
		}
		*v = bound
	}
	kind, node := keyOf(s)
	pr, auth := runCall(run, kind, node, flowStr(row, "id"))
	as := WithAuthority(context.WithoutCancel(r.ctx), auth)
	id, _ := s.Parameters["id"].(string)
	record := "/" + res.Plural + "/" + url.PathEscape(id)
	ifMatch, try := flowStr(row, "if_match"), tryOf(run)
	if row == nil {
		var old map[string]any
		if id != "" {
			code, m, etag := r.do(as, "GET", record, nil)
			switch {
			case code == 200:
				old = m
				if op.Version {
					ifMatch = etag
				}
			case code >= 400 && code < 500 && code != 408 && code != 429: // the account may not read it, or it is gone: no row, no send
				return r.refused(s, try, code, fl.CallReadRefused, at)
			default:
				return false, r.later()
			}
		}
		switch err := Allowed(r.ctx, callRequest(op, res, id, s.Body, old), pr); {
		case err == nil:
		case errors.Is(err, ErrForbidden):
			return r.refused(s, try, http.StatusForbidden, fl.CallNotAllowed, at)
		default:
			return false, r.later()
		}
		return r.makeRow(stepBody(r.id, s, try, ifMatch, at))
	}
	try = tryOf(row)
	row, again, err := r.sent(row)
	if row == nil {
		return again, err
	}
	return r.send(as, op, res, s, row, id, ifMatch, try)
}

// sent records the send the driver is about to make, in a write it commits before the request leaves (fl.Sending): the Hook of the step stamps it by
// the database's clock, or, past the window of the key, answers the step outcome_unknown in that same write. It answers the row as recorded, or nil
// when nothing is sent now (again says the rows changed).
// Law: FlowSettle.unsent_has_no_effect
func (r *flowRunner) sent(row map[string]any) (map[string]any, bool, error) {
	cur, tag, ok := r.get("/flow_steps/" + flowStr(row, "id"))
	switch {
	case !ok:
		return nil, false, r.later()
	case cur["outcome"] != nil:
		return nil, true, nil // another runner answered it
	}
	n, _ := cur[fl.SendsKey].(json.Number)
	sends, _ := n.Int64()
	code, m, _ := r.do(r.ctx, "PATCH", "/flow_steps/"+flowStr(row, "id"), map[string]any{fl.SendsKey: sends + 1}, "If-Match", tag)
	switch {
	case code == http.StatusOK && m["outcome"] != nil: // past the window: unknown, a person settles it
		r.wrote = m
		return nil, true, nil
	case code == http.StatusOK:
		r.wrote = m
		return m, false, nil
	case overtaken(code, m): // another drive recorded a send after the read above: read the rows again, and send from the fresh row
		return nil, true, nil
	case code == http.StatusUnprocessableEntity: // another runner answered after the read above: the rule of the step (answered) speaks before the version does
		if now, _, ok := r.get("/flow_steps/" + flowStr(row, "id")); ok && now["outcome"] != nil {
			return nil, true, nil
		}
	}
	again, err := r.bookkeeping(code)
	return nil, again, err
}

// refused makes the row of a step decided at at whose call was refused before it was sent: failed, with the status and the code, in one write.
func (r *flowRunner) refused(s fl.Step, try, status int, code string, at time.Time) (bool, error) {
	slog.Warn("flow: a call was refused before it was sent", "run", r.id, "step", s.ID, "code", code)
	b := stepBody(r.id, s, try, "", at)
	b["status"], b["outcome"] = fl.StepFailed, map[string]any{"no": map[string]any{"status": status, "code": code}}
	return r.makeRow(b)
}

// send makes the effect: the request of the call under the key run:step:try, the same one however often it is sent. Its deadline is the earlier
// of the deadline of a send counted from now, after the write that recorded the send committed, and the same counted from that write's instant on
// the database's clock (last_sent_at): an instance's clock ahead of the database's cuts the request short, one behind it never lengthens it. So no
// request of the step outlasts last_sent_at + L, the instant a settle waits for, whatever the clocks. An instance whose clock is ahead of the
// database's by more than the deadline cancels every send before it leaves (safe, never live: docs/flow.md, "The sends of a step"). What the step
// keeps of the answer is its outputs and nothing else.
// Law: FlowSettle.settle_before_landing_pays_twice
func (r *flowRunner) send(as context.Context, op model.Operation, res model.Resource, s fl.Step, row map[string]any, id, ifMatch string, try int) (bool, error) {
	last, _ := time.Parse(time.RFC3339Nano, flowStr(row, fl.LastSentAtKey))
	deadline := r.e.tune.sending().Deadline
	ctx, cancel := context.WithTimeout(as, deadline)
	defer cancel()
	ctx, stop := context.WithDeadline(ctx, last.Add(deadline)) // a row with no instant has the zero one: a deadline already past
	defer stop()
	path := "/" + res.Plural + strings.ReplaceAll(op.Path, "{id}", url.PathEscape(id))
	var hdr []string
	if op.Version {
		hdr = append(hdr, "If-Match", ifMatch)
	}
	if op.Idempotent {
		hdr = append(hdr, "Idempotency-Key", callKey(r.id, s, try))
	}
	var body any
	if op.Body != model.BodyNone {
		body = s.Body
		if len(s.Body) == 0 {
			body = map[string]any{}
		}
	}
	code, m, _ := r.do(ctx, op.Method, path, body, hdr...)
	switch {
	case code == http.StatusUnprocessableEntity && slices.Contains(faultCodes(m), "run_not_running"):
		return false, nil // the run does not run: the send took no effect and nothing was kept; the step stays unknown and is sent again, under the same key, if a move runs the run
	case code >= 200 && code < 300:
		out := map[string]any{} // the rows of a step are read by people who may not read what the call made
		for name, field := range s.Outputs {
			out[name] = answerAt(m, field)
		}
		if s.Operation == fl.EvaluateID { // which row of which version answered, as ids: a reader of the steps may not read the tables
			for _, k := range []string{"row", "version_id"} {
				if id, ok := m[k].(string); ok {
					out[k] = id
				}
			}
		}
		return r.answer(row, fl.StepCompleted, map[string]any{"ok": out}, time.Time{})
	case code >= 400 && code < 500 && code != 408 && code != 425 && code != 429 && (code != 409 || m["code"] != "contention"):
		no := refusal(code, m)
		if c := expected(s.Expect, code, m); c != "" { // a refusal the step lists is its outcome, under the code it listed
			no["code"] = c
		}
		return r.answer(row, fl.StepFailed, map[string]any{"no": no}, time.Time{}) // the next read sees it: a listed code goes on, any other ends the run
	}
	return false, r.later() // unknown: the key is still ours, the same request goes again
}

// answerAt is a field of the answer of a call, or "outputs/<name>", one of the outputs a table computed.
func answerAt(m map[string]any, path string) any {
	head, rest, nested := strings.Cut(path, "/")
	if !nested {
		return m[path]
	}
	sub, _ := m[head].(map[string]any)
	return sub[rest]
}

// expected is the code of a refusal that the step lists in its `expect`, or "" when it lists none of its codes: the code of the problem, or the
// codes of its faults when every one of them is listed (a refused move is a 400 invalid_record whose fault is action_refused). A 401, a 403 and a
// 404 are never expected, whatever is listed.
func expected(listed []string, status int, m map[string]any) string {
	if status == http.StatusUnauthorized || status == http.StatusForbidden || status == http.StatusNotFound {
		return ""
	}
	if c := flowStr(m, "code"); slices.Contains(listed, c) {
		return c
	}
	faults, _ := m["errors"].([]any)
	first := ""
	for _, x := range faults {
		e, _ := x.(map[string]any)
		c := flowStr(e, "code")
		if !slices.Contains(listed, c) {
			return ""
		}
		first = cmp.Or(first, c)
	}
	return first
}

// refusal is what the rows keep of a refused call: the status, the code, and the field and code of each fault. The sentences of a problem are
// written for the caller and may quote what the readers of the rows may not read.
func refusal(status int, m map[string]any) map[string]any {
	no := map[string]any{"status": status, "code": m["code"]}
	var faults []any
	list, _ := m["errors"].([]any)
	for _, x := range list {
		if e, ok := x.(map[string]any); ok {
			faults = append(faults, map[string]any{"field": e["field"], "code": e["code"]})
		}
	}
	if len(faults) > 0 {
		no["errors"] = faults
	}
	return no
}

// callRequest is the call as the rules judge it: the shape a real request of that operation has.
func callRequest(op model.Operation, res model.Resource, id string, body, old map[string]any) Request {
	r := Request{Resource: res.Name, Op: op.Op, ID: id}
	merged := func() map[string]any {
		m := map[string]any{}
		for k, v := range old {
			m[k] = v
		}
		for k, v := range body {
			m[k] = v
		}
		return m
	}
	switch {
	case op.ID == fl.EvaluateID: // asked as the move evaluate on the decision, which changes nothing
		r.Op, r.Action, r.Old, r.New = OpPatch, "evaluate", old, old
	case op.Action != nil:
		r.Action, r.Old, r.New = op.Action.Name, old, merged()
		if op.To != "" {
			r.New[op.Action.Field] = op.To
		}
	case op.Op == OpCreate:
		r.New = body
	case op.Op == OpUpdate || op.Op == OpPatch:
		r.Old, r.New = old, merged()
	default:
		r.Old = old
	}
	return r
}
