// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package driver is the driver of the flow runs (docs/flow.md, "A run"): the handler z0_flow of the app. Every principal and authority it
// acts with is the app's to build (Host).
package driver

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

	"github.com/agentum-cloud/z0/internal/condition"
	fl "github.com/agentum-cloud/z0/internal/flow"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/outbox"
	"github.com/agentum-cloud/z0/internal/versionlife"
)

// The driver of the flow runs (docs/flow.md, "A run"): the handler z0_flow reads a run, does its next step as the account of its flow,
// and writes what it did into the rows, one write at a time through its api. It keeps nothing in memory between deliveries: the rows say
// where the run is, so a runner that dies or two that meet do no step twice (a send is made again under the same Idempotency-Key).

// Tunable is a duration a test may change while the runners of its app go on: atomic, and the default its reader gives when it is zero
// (Set(0) restores it).
type Tunable struct{ n atomic.Int64 }

func (t *Tunable) Set(d time.Duration) { t.n.Store(int64(d)) }

func (t *Tunable) Get(def time.Duration) time.Duration {
	if n := t.n.Load(); n != 0 {
		return time.Duration(n)
	}
	return def
}

// Tuning is the test seams of the driver, part of the app's (the root's tuning). Each is atomic (a test sets it while the runners of its app read it),
// and the zero value of each is the default.
type Tuning struct {
	// FlowPoll is how long until what could not be answered now is asked again: 10 seconds.
	FlowPoll Tunable
	// FlowWaitPoll, when above zero, is P of a wait (the setting's lowest is ten seconds).
	FlowWaitPoll Tunable
	// FlowKeyWindow is W, how long the receiving app remembers an Idempotency-Key (24 hours) less a margin, 23 hours: a step is sent again only
	// while now + L < its first send + W, on the database's clock (fl.Sending).
	FlowKeyWindow Tunable
	// FlowSendDeadline is how long one send of a call may take, from the committed instant of that send: 30 seconds. L is twice it.
	FlowSendDeadline Tunable
	// FlowTap wraps the api the driver writes through; nil is no wrapper.
	FlowTap atomic.Pointer[func(http.Handler) http.Handler]
	// FlowStopped says the handler of the runs drives nothing: the test writes the rows of a run itself.
	FlowStopped atomic.Bool
}

func (t *Tuning) Poll() time.Duration     { return t.FlowPoll.Get(10 * time.Second) }
func (t *Tuning) WaitPoll() time.Duration { return t.FlowWaitPoll.Get(0) }

// Sending is the clock of a call's send that the Hook of a step reads: W and the deadline of one send.
func (t *Tuning) Sending() fl.Sending {
	return fl.Sending{Window: t.FlowKeyWindow.Get(23 * time.Hour), Deadline: t.FlowSendDeadline.Get(30 * time.Second)}
}

// Tapped is api as the driver writes through it, wrapped by the test's tap when there is one.
func (e *Engine) Tapped(api http.Handler) http.Handler {
	if f := e.Tune.FlowTap.Load(); f != nil {
		return (*f)(api)
	}
	return api
}

// Engine is the driver as the app holds it: the catalogue of its operations, set at assembly.
type Engine struct {
	Ops fl.Ops
	// Clock, when a test sets it on its app's engine, is the Clock the schedules are due by (atomic: the runner of the app reads it).
	Clock atomic.Pointer[func() time.Time]
	Tune  *Tuning // the test seams of the app
	Host  Host    // what the app does for the driver (the root's flow_host.go)
}

// Host is what the driver asks of the app: every principal and authority it acts with is the app's to build, and so are the reads of the
// app's settings and of the store's isolation. The driver builds none.
type Host struct {
	// AnswerSource returns the declaration of an immutable, live version
	// for replay checks only. A missing version gives no evidence.
	AnswerSource func(context.Context, string) (versionlife.Evaluation, error)
	// AsFlow is ctx with the authority of the flow's account as a trigger's or a date's read is made: no run exists yet, so no run token; via is
	// the chain the run will have, triggerKey the key it will have.
	AsFlow func(ctx context.Context, flowID, via, triggerKey string) context.Context
	// AsCall is ctx with the authority of run as it makes one call under a key of kind key for the step node, fenced by the step row row ("" before
	// the row is made).
	AsCall func(ctx context.Context, run map[string]any, key, node, row string) context.Context
	// MayCall asks the rules whether run, as it makes a call under a key of kind key for the step node, may make req, in one judgement asked with ctx:
	// its refusal as the engine made it goes to the model.Judged of ctx (model.WithAsked).
	MayCall func(ctx context.Context, req model.Request, run map[string]any, key, node string) error
	// SerialRead is ctx whose reads run at SERIALIZABLE READ ONLY.
	SerialRead func(context.Context) context.Context
	// Snapshot is ctx whose reads run in one read-only transaction, until end: every page of a list read under it is one snapshot's.
	Snapshot func(context.Context) (ctx context.Context, end func())
	// EachMax is the most items of an each (z0.flow.each_max).
	EachMax func(context.Context) int
	// WaitPoll is P of a wait (z0.flow.wait_poll).
	WaitPoll func(context.Context) time.Duration
}

// now is the instant a schedule is due by: the real clock, or the test's. The waits and the steps of a run read the real clock, and the
// database's clock still ends a delay (the Hook of a step).
func (e *Engine) now() time.Time {
	if f := e.Clock.Load(); f != nil {
		return (*f)()
	}
	return time.Now()
}

// Match is the Match of the engine's handler (flowHandler): the tags of the write r.
func (e *Engine) Match(ctx context.Context, r model.Request) []string {
	switch {
	case r.Resource == model.ResFlowRun && (r.Op == model.OpCreate || fl.Drives(r.Action, r.New)): // a run is driven when it is made, and again when an operator retries, resumes or compensates it, or settles a step as landed
		return []string{"run"}
	case r.Resource == model.ResFlow && r.Action == model.ActionActivate:
		vid, _ := r.New["active_version_id"].(string)
		v, found, err := model.ReaderFrom(ctx).Get(model.ResFlowVersion, vid)
		if err != nil {
			readFailed("flow: the version of an activation could not be read", err, "version", vid)
		}
		if found && fl.Scheduled(v["definition"]) {
			return []string{ScheduleTag + ":" + vid}
		}
		return nil
	case r.Resource == model.ResFlowWait:
		return waitTags(r)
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
}

// Deliver is the Func of the engine's handler (flowHandler): the delivery of the event ev through api.
func (e *Engine) Deliver(ctx context.Context, api http.Handler, ev model.Event) error {
	if e.Tune.FlowStopped.Load() {
		return nil
	}
	run := &Runner{Engine: e, Ctx: ctx, API: e.Tapped(api), ID: ev.RecordID}
	if ev.Resource == model.ResFlowRun {
		switch {
		case ev.Action == fl.ActionSettle: // a settle has a row only when its step landed (Match)
			return run.settled(ev)
		case ev.Op != model.OpCreate && !fl.Drives(ev.Action, nil):
			return nil
		}
		return run.DriveSafe()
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
			err = run.Trigger(ev, vid, via)
		} else if vid, ok := strings.CutPrefix(tag, flowDueTag); ok {
			err = run.due(ev, vid)
		} else if tag == flowWakeTag {
			err = run.Wake(ev)
		} else if tag == flowPollTag && ev.Resource == model.ResFlowWait {
			err = run.Poll(ev)
		} else if id, ok := strings.CutPrefix(tag, flowDriveTag); ok && ev.Resource == model.ResFlowWait {
			err = (&Runner{Engine: e, Ctx: ctx, API: run.API, ID: id}).DriveSafe()
		} else if vid, ok := strings.CutPrefix(tag, ScheduleTag+":"); ok && ev.Resource == model.ResFlow {
			err = run.Fire(ev, vid)
		}
		if first == nil {
			first = err
		}
	}
	return first
}

// flowStartTag marks the tag of a write that starts a version: flowStartTag + the id of the version.
const flowStartTag = "start:"

// flowDueTag marks the tag of a write of a record that an `at` version in force watches: flowDueTag + the id of the version.
const flowDueTag = "due:"

// flowViaTag marks the tag that holds the Via of the write, the accounts its actor acted through: flowViaTag + the chain.
const flowViaTag = "via:"

// flowWakeTag marks a write of a record that a run waits for.
const flowWakeTag = "wake"

// flowPollTag marks the create of a wait that ended waiting: the wait's own row, keyed by the wait (run, node, try), which looks at it (Poll).
const flowPollTag = "poll"

// flowDriveTag marks a write that moved a wait out of waiting to an end (matched, timed_out, gone): flowDriveTag + the run, whose drive goes on
// from the row that write left in its own transaction, whichever delivery made it.
const flowDriveTag = "drive:"

// waitTags are the rows a write of a wait leaves: one poll row for a create that ends waiting (a create that ends at once leaves none), one drive
// row for a write that ends it (the Hook of a wait takes a write from waiting only: an end or a stop's cancel, which leaves none, as the action
// drives the run). The drive row is a drive of the run at any time, which FlowWait.polled_by_own_registration allows (the drive inside a
// delivery is arbitrary, its h₂ any); each step still has one outcome by FlowDecide's keys (FlowDecide.one_decision_per_try) and its
// conditional end (FlowDecide.two_drives_one_commits); and the end and its drive row commit in one transaction:
// Law: Outbox.outbox_atomic_all
func waitTags(r model.Request) []string {
	_, _, ended := fl.WaitEnd(r.New)
	switch {
	case r.Op == model.OpCreate && Str(r.New, "status") == fl.WaitWaiting:
		return []string{flowPollTag}
	case r.Op != model.OpCreate && ended:
		return []string{flowDriveTag + Str(r.New, "flow_run_id")}
	}
	return nil
}

// waitedFor says a run waits for the record the write touched: one indexed read of flow_waits through the write's own transaction, so a
// registration that commits alongside the write makes the database abort one of them and the retry sees the other (the wake cannot be lost, and
// the write that lands before the registration is seen by the registration).
func (e *Engine) waitedFor(ctx context.Context, r model.Request) bool {
	if r.Op == model.OpGet || r.Op == model.OpList {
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
	ws, err := model.ReaderFrom(ctx).List(model.ResFlowWait, 1, model.CondEq("resource", r.Resource), model.CondEq("record_id", id), model.CondEq("status", fl.WaitWaiting)) //mutant:equivalent const-swap only whether there is one is read: a second row changes no answer
	if err != nil {
		readFailed("flow: the waits for a write could not be read", err, "resource", r.Resource)
	}
	return len(ws) > 0
}

// readFailed logs a read of a write's own transaction that failed, and panics with the database's error, so the write is run again (match hands
// it to the store, whose retry decides). A serialization failure or a deadlock is the expected outcome of contention and is logged at Debug, the
// store's own retry line beside it; any other error at Error.
func readFailed(msg string, err error, args ...any) {
	slog.Log(context.Background(), model.FailLevel(err), msg, append(args, "error", err.Error())...)
	panic(err)
}

// matchTriggers tags a write with each version in force whose trigger it is: the type is <resource>.<action, else op>, the criteria hold on the
// record the write left and, with fields, one of them changed. It reads the versions through the write's own transaction, so a version
// activated before the write is seen and one activated after it never is. A version with `at` on the write's resource (trigger_type
// at:<resource>) tags it flowDueTag + its id when the record the write left has a due after the flow's activation, with no judgement of the
// criteria: they are judged at the due, by the delivery of the row (due, which names FlowAt.due_attempted), which commits with the write or not at all.
// Law: FlowTrigger.judged_at_write
func (e *Engine) matchTriggers(ctx context.Context, r model.Request) []string {
	if r.Op == model.OpGet || r.Op == model.OpList || r.New == nil && r.Op != model.OpDelete {
		return nil
	}
	typ := r.Resource + "." + string(r.Op)
	if r.Action != "" {
		typ = r.Resource + "." + r.Action
	}
	var tags []string
	failed := func(err error) {
		readFailed("flow: the triggers of a write could not be read", err, "resource", r.Resource)
	}
	// every flow of the type or with a date on the resource (the flows whose version in force has it, copied to the flow by its activation), a page
	// at a time, oldest first
	err := model.EachPage(model.ReaderFrom(ctx), model.ResFlow, []model.Cond{model.CondIn("trigger_type", typ, fl.TriggerPrefixAt+r.Resource)}, func(fs []map[string]any) (bool, error) {
		pointers := make([]any, 0, len(fs))
		activated := map[string]string{} // the activation of the flow of each version in force
		for _, f := range fs {
			if v := Str(f, "active_version_id"); v != "" {
				pointers = append(pointers, v)
				activated[v] = Str(f, fl.FieldActivatedAt)
			}
		}
		if len(pointers) == 0 {
			return false, nil
		}
		vs, err := model.ReaderFrom(ctx).List(model.ResFlowVersion, model.MaxLimit, model.CondIn("id", pointers...))
		if err != nil {
			failed(err)
		}
		for _, v := range vs {
			id := Str(v, "id")
			if a, isAt := fl.AtOf(v["definition"]); isAt {
				if dueAfter(a, r, activated[id]) {
					tags = append(tags, flowDueTag+id)
				}
				continue
			}
			switch fires, err := e.Ops.Fires(r.Resource, v["definition"], r.At, r.Old, r.New); {
			case err != nil: // a version in force that cannot be judged: this write is a logged 500 until it is replaced (a read it failed: run again)
				readFailed("flow: a trigger in force cannot be judged", err, "version", id)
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
func dueAfter(a fl.At, r model.Request, act string) bool {
	if r.Op == model.OpDelete || r.New == nil || a.Resource != r.Resource {
		return false
	}
	at, err := time.Parse(time.RFC3339Nano, act)
	d, has := a.Due(r.New)
	return err == nil && has && d.After(at)
}

// Trigger makes the run of version vid for the event: as the account of its flow reads the record, and through the engine's api makes the run
// with trigger_key event:version. A second delivery meets the unique key and is done. A run of the flow that is live for the record is no run:
// one line in the log, and the delivery is done. via is the chain the writer acted through (the tag of the event): the run's starter is the writer,
// and the accounts behind the writer stay in the run's chain.
func (r *Runner) Trigger(ev model.Event, vid, via string) error {
	ver, _, ok := r.Get("/flow_versions/" + vid)
	if !ok {
		return r.later()
	}
	fid := Str(ver, "flow_id")
	flow, _, ok := r.Get("/flows/" + fid)
	if !ok {
		return r.later()
	}
	res, found := r.Engine.Ops.Resource(ev.Resource)
	if !found {
		return nil
	}
	// The read is the flow's account as a run reads (runPrincipal): the flow's id, a service, the chain the run will have as its Via. The run has no
	// id yet, so it has no run_id and no token_kind=run (a run's token is one of a run that exists): it names
	// the trigger_key the run will have instead.
	key := ev.ID + ":" + vid
	as := r.Engine.Host.AsFlow(context.WithoutCancel(r.Ctx), fid, model.Chain(via, ev.Actor), key)
	// A delete trigger's record is a deleted one: the get a client makes of it is the z0 Hypermedia one (the table asked as for a live record, then
	// with IncludeDeleted; policy-reference.md), whose document is the record and its _links, _controls and _fields, which the input does not take.
	var hdr []string
	if ev.Op == model.OpDelete {
		hdr = []string{"Accept", "application/vnd.z0+json"}
	}
	code, rec, _ := r.Do(as, "GET", "/"+res.Plural+"/"+url.PathEscape(ev.RecordID), nil, hdr...)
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
		fl.FieldOneRunPerRecord: flow[fl.FieldOneRunPerRecord] != false, "input": r.Engine.Ops.Input(ev.Resource, rec)}
	if via != "" {
		body["started_via"] = fl.ViaList(via)
	}
	switch code, m, _ := r.Do(r.Ctx, "POST", "/flow_runs", body); {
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

type Runner struct {
	versions map[string]versionlife.Evaluation // immutable declarations read during this drive
	Engine   *Engine
	Ctx      context.Context
	API      http.Handler
	ID       string
	// wrote is the row the last makeRow made or answer wrote, as the api answered it; nil when that write was not ours (another runner was first)
	// or none was made. The item loop of an each reads it instead of every row of the run again.
	wrote map[string]any
	// wrote2xx are the rows of the run's steps the driver wrote since Drive last read them, as the api answered each 2xx; stale says a write since
	// then may have changed a row another way (an engine write other than a step's, or one refused: overtaken, 409, 412, 422). Drive reads every
	// row again when stale, or when nothing was written (Do keeps both).
	wrote2xx []map[string]any
	stale    bool
}

func Str(m map[string]any, k string) string { s, _ := m[k].(string); return s }

// wall is the real clock of a run's waits and steps: a schedule test moves the engine's now, never this.
func wall() time.Time { return time.Now() }

// StepInstant is the instant a step is decided at, as its row keeps it (fl.FieldDecidedAt, to the microsecond of the column): the drive that decides it
// reads the very instant every later drive reads back.
func StepInstant() time.Time { return wall().Truncate(time.Microsecond) }

// later is the retry of what could not be answered now: one poll of the app away.
func (r *Runner) later() error {
	return &outbox.WaitError{At: time.Now().Add(r.Engine.Tune.Poll())}
}

// contended says the answer of a create of a run is the contention of its write budget (a 409 coded contention: the create could not be serialized and
// made nothing), which is made again, where every other 409 says the run is there (its trigger_key, or a live run of the flow for the record).
func contended(code int, m map[string]any) bool {
	return code == http.StatusConflict && m["code"] == model.CodeContention
}

// Do is one call through api: the status, the answer and its ETag.
func (r *Runner) Do(ctx context.Context, method, path string, body any, hdr ...string) (int, map[string]any, string) {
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
	r.API.ServeHTTP(w, req)
	var m map[string]any
	dec := json.NewDecoder(w.Body)
	dec.UseNumber()
	_ = dec.Decode(&m)
	r.track(method, path, w.Code, m)
	return w.Code, m, w.Header().Get("ETag")
}

// track keeps what a call of the driver tells of the rows of the run's steps (wrote2xx, stale): a read changes nothing, a write of a step answered
// 2xx is that row as it is now, and any other write of the engine's own resources (a refused step, a wait, the run) may change a row another way.
// A call of a step to the app's resources writes no row of the engine.
func (r *Runner) track(method, path string, code int, m map[string]any) {
	switch {
	case method == http.MethodGet || !strings.HasPrefix(path, "/flow_"):
	case strings.HasPrefix(path, "/flow_steps") && code >= 200 && code < 300 && Str(m, "node") != "":
		r.wrote2xx = append(r.wrote2xx, m)
	default:
		r.stale = true //mutant:equivalent negate-bool the next decision on a row left behind is refused by the Hook or the version, or finds it answered and writes nothing, and both read every row again: the same steps, a loop later
	}
}

func (r *Runner) Get(path string) (map[string]any, string, bool) {
	code, m, tag := r.Do(r.Ctx, "GET", path, nil)
	return m, tag, code == 200
}

// rows are the steps of the run by node: the latest try of each.
func (r *Runner) rows() (map[string]map[string]any, bool) {
	out := map[string]map[string]any{}
	for cursor := ""; ; { // every page: the rows grow with each retry and each undo, and a list cut short is never acted on
		page, _, ok := r.Get("/flow_steps?limit=200&flow_run_id=" + url.QueryEscape(r.ID) + "&cursor=" + url.QueryEscape(cursor))
		if !ok {
			return nil, false
		}
		items, _ := page["items"].([]any)
		for _, x := range items {
			m, _ := x.(map[string]any)
			if n := Str(m, "node"); m != nil && (out[n] == nil || tryOf(m) > tryOf(out[n])) {
				out[n] = m
			}
		}
		if cursor = Str(page, "next"); cursor == "" {
			return out, true
		}
	}
}

func tryOf(m map[string]any) int {
	n, _ := m["try"].(json.Number)
	i, _ := n.Int64()
	return int(i)
}

// DriveSafe is drive as one delivery of one run: a panic, or an error that no waiting mends (a refusal of the api that will be the same again), is
// this run's alone. The run is made an incident in a write of its own and the delivery is done, so the runs of the other deliveries go on, and
// this one is not delivered again and again to the same end.
func (r *Runner) DriveSafe() (err error) {
	defer func() {
		if p := recover(); p != nil {
			slog.Error("flow: the driver panicked for a run", "run", r.ID, "panic_type", fmt.Sprintf("%T", p)) // the type, never the value: it may hold the app's data
			err = r.stuck(fl.IncidentDriver, "")
		}
	}()
	if err = r.Drive(); err != nil {
		var wait *outbox.WaitError
		if !errors.As(err, &wait) {
			slog.Warn("flow: the driver failed for a run", "run", r.ID, "error", err.Error())
			err = r.stuck(fl.IncidentDriver, "")
		}
	}
	return err
}

// settled is the delivery of a settle whose step landed: the run goes on by itself, as a person's retry would make it. The driver moves it from
// incident to running by the action retry, its own write through its api (the path of its other writes of the run), and drives it from the step after
// the settled one, which is completed and never sent again. A run acted on since the settle (its version is not the event's: a person retried,
// compensated or terminated it) is that action's; a retry refused (another step of the run is still unknown) or not let through by the rows leaves the
// run an incident, for a person's retry. A driver that stops before its action leaves the same: the step completed, the run an incident.
// Law: FlowSettle.settle_landed_continues
func (r *Runner) settled(ev model.Event) error {
	run, tag, ok := r.Get("/flow_runs/" + r.ID)
	if !ok {
		return r.later()
	}
	n, _ := run["version"].(json.Number)
	if v, _ := n.Int64(); Str(run, "status") != fl.RunIncident || v != ev.Version {
		return nil
	}
	switch code, m, _ := r.Do(r.Ctx, "PATCH", "/flow_runs/"+r.ID, map[string]any{"status": fl.RunRunning}, "If-Match", tag); {
	case code == http.StatusOK:
		return r.DriveSafe()
	case code >= 500 || code == http.StatusRequestTimeout || code == http.StatusTooManyRequests || contended(code, m):
		return r.later()
	default:
		slog.Info("flow: a run settled as landed stays an incident", "run", r.ID, "status", code, "faults", faultCodes(m))
		return nil
	}
}

// stuck makes the run an incident for why at the step node when it still runs, with the version it reads now; a run that is not running any longer
// is left as it is.
func (r *Runner) stuck(why, node string) error {
	run, tag, ok := r.Get("/flow_runs/" + r.ID)
	if !ok {
		return r.later()
	}
	if status := Str(run, "status"); status != fl.RunRunning && status != fl.RunCompensating {
		return nil
	}
	return r.incident(tag, why, node)
}

// Drive does the steps of the run, one after another, until it ends, must wait (RetryAt) or is no longer running. It reads the run each time,
// and the rows of its steps once: then it keeps them, with the rows its own writes answered, and reads every row again only after a write that
// may have changed one another way (track). A row another drive wrote meanwhile is met by the write it decides: the Hook or the version refuses
// it (overtaken, 409, 412, 422), and the rows are read again (FlowDecide.one_decision_per_try holds per try whatever the drive read).
// Law: FlowDecide.two_drives_one_commits
func (r *Runner) Drive() error {
	r.versions = nil
	var rows map[string]map[string]any
	for range 1000 {
		if r.Ctx.Err() != nil {
			return &outbox.WaitError{At: wall()}
		}
		run, tag, ok := r.Get("/flow_runs/" + r.ID)
		if !ok {
			return r.later()
		}
		status := Str(run, "status")
		if status != fl.RunRunning && status != fl.RunCompensating {
			return nil // ended, paused or an incident: an action of a person wakes it again
		}
		if len(model.ViaIDs(ChainOf(run))) > fl.MaxChain { // flows that start one another with no end stop here
			return r.incident(tag, fl.IncidentChain, "")
		}
		ver, _, ok := r.Get("/flow_versions/" + Str(run, "flow_version_id"))
		if !ok {
			return r.later()
		}
		steps, err := fl.StepsOf(ver["definition"])
		if err != nil {
			slog.Warn("flow: the run is an incident", "run", r.ID, "error", err.Error())
			return r.SetStatus(tag, fl.RunIncident, "", fl.IncidentDriver)
		}
		if i := slices.IndexFunc(steps, fl.Step.MissingSignature); i >= 0 {
			return r.incident(tag, fl.IncidentValue, steps[i].ID)
		}
		if rows == nil || r.stale || len(r.wrote2xx) == 0 { // none written: the step went on from a row another drive wrote, read it
			if rows, ok = r.rows(); !ok {
				return r.later()
			}
		} else {
			for _, m := range r.wrote2xx {
				if n := Str(m, "node"); rows[n] == nil || tryOf(m) >= tryOf(rows[n]) {
					rows[n] = m
				}
			}
		}
		r.wrote2xx, r.stale = nil, false
		next := r.advance
		if status == fl.RunCompensating {
			next = r.undo
		}
		if again, err := next(run, tag, ver["definition"], steps, rows); err != nil || !again {
			return err
		}
	}
	return &outbox.WaitError{At: wall()}
}

// IncidentCodeText is why as the run keeps it: the first 40 bytes, cut at a rune and never in the middle of one.
func IncidentCodeText(why string) string { return strings.ToValidUTF8(why[:min(len(why), 40)], "") }

// SetStatus moves the run to status, with the version of the run it read: a run a person moved meanwhile is read again. An incident also writes why
// as its incident_code (at most 40 characters) and the step it stopped at (none, for a fault of the driver).
func (r *Runner) SetStatus(tag, status, node, why string) error {
	body := map[string]any{"status": status}
	if why != "" {
		body[fl.FieldIncidentCode] = IncidentCodeText(why)
		if node != "" {
			body["node"] = node
		}
	}
	switch code, m, _ := r.Do(r.Ctx, "PATCH", "/flow_runs/"+r.ID, body, "If-Match", tag); {
	case code == 200:
		return nil
	case code == http.StatusUnprocessableEntity && slices.Contains(faultCodes(m), fl.FaultEnded): // a run that is over does not change: another runner or a stop was first
		return nil
	case code == 412:
		return &outbox.WaitError{At: wall()}
	case code >= 400 && code < 500 && code != 429 && code != 408:
		return fmt.Errorf("flow: the run %s cannot be moved to %s: %d", r.ID, status, code)
	}
	return r.later()
}

// incident moves the run to incident for a reason (a code: fl.Incident*, or the code of the step's refused call), writes it on the run with the step, and
// says it in the log.
func (r *Runner) incident(tag, why, step string) error {
	slog.Warn("flow: the run is an incident", "run", r.ID, fl.FieldIncidentCode, why, "step", step)
	return r.SetStatus(tag, fl.RunIncident, step, why)
}

// source reads the version that answered, not the current active pointer.
// Transient read failures postpone the delivery. Missing evidence stops it.
func (r *Runner) source(id string) (versionlife.Evaluation, error) {
	if e, ok := r.versions[id]; ok {
		return e, nil
	}
	e, err := r.Engine.Host.AnswerSource(r.Ctx, id)
	if err != nil {
		return versionlife.Evaluation{}, r.later()
	}
	if r.versions == nil {
		r.versions = make(map[string]versionlife.Evaluation)
	}
	r.versions[id] = e
	return e, nil
}

func (r *Runner) restored(tag string, def any, s fl.Step, row map[string]any) (bool, error) {
	valid, err := s.Restored(def, row, r.source)
	if err != nil {
		return false, err
	}
	if !valid {
		return false, r.incident(tag, fl.IncidentValue, s.ID)
	}
	return true, nil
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
	return tryOf(row) < try && Str(outcomeOf(row, "no"), "code") != fl.IncidentOutcomeUnknown
}

// advance does the next step of the run; it answers whether the rows changed so that they are read again. The steps go in order, each decided
// once, at one instant its row keeps (fl.FieldDecidedAt): a step that is over is read back and its `end` judged at that instant, so it gives the
// answer it gave whatever the clock of this drive; a step with no row is judged on `when` at a new instant (a row that exists is never judged
// again), then called or delayed; a wait judges its `when` when it registers, and never while its row stands (wait).
// Law: FlowSteps.redrive_extends
func (r *Runner) advance(run map[string]any, tag string, def any, steps []fl.Step, rows map[string]map[string]any) (bool, error) {
	in, _ := run["input"].(map[string]any)
	rd := fl.Reading{Input: in, Done: map[string]map[string]any{}}
	try := tryOf(run) // the try of every row made now: an operator's retry makes it higher than the try of a row that failed before it
	for _, s := range steps {
		row := rows[s.ID]
		if Str(row, "status") == fl.StepSkipped {
			continue
		}
		if valid, err := r.restored(tag, def, s, row); !valid {
			return false, err
		}
		if out, ok := fl.Kept(s, row); ok {
			rd.Done[s.ID] = out
			if s.End == nil {
				continue
			}
			switch t, err := fl.Judge(s.End, fl.DecidedAt(row), r.Engine.Ops.FoldOf(def), r.Engine.Ops.Slots(def, steps, rd)); {
			case err != nil || t == model.TriUnknown:
				return false, r.incident(tag, fl.IncidentEnd, s.ID)
			case t == model.TriTrue:
				return false, r.SetStatus(tag, fl.RunCompleted, "", "")
			}
			continue
		}
		if s.Each != nil { // its snapshot row is the row that is there: the step has its own `when`, its failure and its retry
			return r.each(run, tag, def, steps, s, rows, rd)
		}
		retried := false
		if Str(row, "status") == fl.StepFailed { // a refusal the step kept and did not list, or the end of a wait: the run stops, the steps stay
			if !remade(row, try) {
				return false, r.incident(tag, cmp.Or(Str(outcomeOf(row, "no"), "code"), fl.IncidentCall), s.ID)
			}
			row, retried = nil, true
		}
		if s.Wait != nil {
			return r.wait(tag, def, steps, s, rd, try, retried)
		}
		at := StepInstant()
		if s.When != nil && row == nil && !retried { // a row that is there decides: it was made when `when` was TRUE, and is never judged again
			switch t, err := fl.Judge(s.When, at, r.Engine.Ops.FoldOf(def), r.Engine.Ops.Slots(def, steps, rd)); {
			case err != nil || t == model.TriUnknown:
				return false, r.incident(tag, fl.IncidentWhen, s.ID)
			case t == model.TriFalse:
				return r.Skip(s, try, at)
			}
		}
		// Law: FlowCompute.projects
		if s.Compute != nil {
			return r.compute(s, try, r.Engine.Ops.Env(def, steps, rd, at))
		}
		if s.Operation == "" {
			return r.delay(s, row, try, at)
		}
		return r.call(run, tag, def, steps, s, row, rd, at)
	}
	return false, r.SetStatus(tag, fl.RunCompleted, "", "")
}

// Skip makes the row of a step whose `when` is FALSE at at, already skipped: one write, so that no crash leaves an active row for a step that was
// skipped (the replay would find the row and send).
func (r *Runner) Skip(s fl.Step, try int, at time.Time) (bool, error) {
	b := stepBody(r.ID, s, try, "", at)
	b["status"], b["outcome"] = fl.StepSkipped, map[string]any{"skipped": map[string]any{}}
	return r.MakeRow(b)
}

// MakeRow writes the row of a step. A run that no longer runs makes none (the Hook says run_not_running, or run_not_compensating or not_undone of an
// undo): the delivery is done, and an action that runs the run again goes on from the rows there are. A row refused because an earlier try of the node was sent and has no stored outcome (the Hook says
// outcome_unknown: that call may have landed) makes the run an incident outcome_unknown at the node, for a person to settle; the row is not made. A
// row refused because another drive registered a wait of the try (decided) is no fault: the rows changed, and the next read follows the wait.
// Law: FlowSettle.move_needs_nothing_landed
func (r *Runner) MakeRow(b map[string]any) (bool, error) {
	code, m, tag := r.Do(r.Ctx, "POST", "/flow_steps", b)
	switch {
	case code == http.StatusCreated:
		r.wrote = m
	case code == http.StatusUnprocessableEntity && slices.Contains(faultCodes(m), fl.IncidentOutcomeUnknown):
		return false, r.stuck(fl.IncidentOutcomeUnknown, Str(b, "node"))
	case overtaken(code, m): // a wait of the try decides it: read the rows again
		return true, nil
	case code == http.StatusUnprocessableEntity && slices.Contains(faultCodes(m), fl.FaultNotUndone): // an undo no plan of the run holds: none is made
		return false, nil
	}
	return r.makeRowWrite(code, m, tag)
}

// overtaken says a write of a row was refused because another drive wrote first: a wait or a row of the try decided it (decided), or a send was
// recorded since this drive read the row (bad_send). The Hook refuses before the version check would answer 412; the rows changed, which is no
// fault: the driver reads them again.
func overtaken(code int, m map[string]any) bool {
	return code == http.StatusUnprocessableEntity && slices.ContainsFunc(faultCodes(m), func(c string) bool { return c == fl.FaultDecided || c == fl.FaultBadSend })
}

// bookkeeping says what an answer of the api to a write of a row means for the delivery: the rows changed (201, or 409 and 412 where another
// runner was first), or it fails (a refusal that no waiting mends) or waits.
func (r *Runner) bookkeeping(code int) (again bool, err error) {
	switch {
	case code == 200 || code == 201 || code == 409 || code == 412:
		return true, nil
	case code >= 400 && code < 500 && code != 408 && code != 429:
		return false, fmt.Errorf("flow: a row of the run was refused: %d", code)
	}
	return false, r.later()
}

// stepBody is the row of a step decided at the instant at, which the row keeps (fl.FieldDecidedAt).
func stepBody(run string, s fl.Step, try int, ifMatch string, at time.Time) map[string]any {
	b := map[string]any{"flow_run_id": run, "node": s.ID, "try": try, "status": fl.StepActive, fl.FieldDecidedAt: model.TimeText(at)}
	if ifMatch != "" {
		b["if_match"] = ifMatch
	}
	return b
}

// delay makes the row of a delay step the first time the step is reached, and ends it when the instant of the row plus the delay has come: the
// row is the timer, so a runner that starts later counts from the first one's instant.
func (r *Runner) delay(s fl.Step, row map[string]any, try int, at time.Time) (bool, error) {
	if row == nil {
		return r.MakeRow(stepBody(r.ID, s, try, "", at))
	}
	made, _ := time.Parse(time.RFC3339Nano, Str(row, "created_at"))
	if due := made.Add(s.Delay); wall().Before(due) {
		return false, &outbox.WaitError{At: due}
	}
	return r.answer(row, fl.StepCompleted, map[string]any{"ok": map[string]any{}}, made.Add(s.Delay))
}

// answer writes the answer of a step once, with the version of the row it reads now.
func (r *Runner) answer(row map[string]any, status string, outcome map[string]any, due time.Time) (bool, error) {
	cur, tag, ok := r.Get("/flow_steps/" + Str(row, "id"))
	if !ok {
		return false, r.later()
	}
	if cur["outcome"] != nil {
		return true, nil // another runner wrote it
	}
	body := map[string]any{"status": status, "outcome": outcome}
	method := http.MethodPatch
	if projected, _ := outcome["ok"].(map[string]any); len(projected) != 0 {
		method, body = http.MethodPut, fl.AnswerSnapshot(cur, outcome)
	}
	code, m, _ := r.Do(r.Ctx, method, "/flow_steps/"+Str(row, "id"), body, "If-Match", tag)
	if code == http.StatusOK {
		r.wrote = m
	}
	if code == 422 { // another runner answered after the read above: the rule of the step (answered) speaks before the version does
		if now, _, ok := r.Get("/flow_steps/" + Str(row, "id")); ok && now["outcome"] != nil {
			return true, nil
		}
	}
	if code == 422 && !due.IsZero() { // the database's clock says the delay is not over yet
		return false, &outbox.WaitError{At: due.Add(time.Second)}
	}
	return r.bookkeeping(code)
}

// call sends the call of a step as the account of the run's flow. The first time, the record it acts on is read as that account, the rules are
// asked once whether it may send, and only then the row of the step is made, with the version of the record. A call refused before it is sent (the
// rules say no, the record cannot be read, the operation is gone) is made as a failed row with its code (refused): the run then ends in an incident
// like any refused call, and nothing was sent. The values are bound at the instant the step is decided at: at for a step with no row, which the
// row keeps, and the row's own for a step that has one, so every send carries the body the rules judged.
// Law: FlowSteps.redrive_same_body
func (r *Runner) call(run map[string]any, tag string, def any, steps []fl.Step, s fl.Step, row map[string]any, rd fl.Reading, at time.Time) (bool, error) {
	if row != nil {
		at = fl.DecidedAt(row)
	}
	op, res, found := r.Engine.Ops.Find(s.Operation)
	if !found || op.Writes && !op.Idempotent { // a write that takes no key now (a route serves the action since the row was made) could be done twice: it is not the operation of the flow any more
		if row != nil { // made before: it may have been sent, so its row stays as it is
			return false, r.incident(tag, fl.IncidentOperationGone, s.ID)
		}
		return r.refused(s, tryOf(run), http.StatusNotFound, fl.IncidentOperationGone, at, nil)
	}
	if r.Engine.Ops.ListOp(s.Operation) { // a list step: its row is made over, in one write, so a row that is there was read back (Kept)
		return r.list(run, tag, def, steps, s, rd, at)
	}
	env := r.Engine.Ops.Env(def, steps, rd, at)
	for _, v := range []*map[string]any{&s.Parameters, &s.Body} { // a value that cannot be computed (it reads a step that did not complete) is never sent
		bound, ok := r.Engine.Ops.Values(s.Operation, *v, env)
		if !ok {
			return false, r.incident(tag, fl.IncidentValue, s.ID)
		}
		*v = bound
	}
	if !s.ArgumentsFit() {
		return false, r.incident(tag, fl.IncidentValue, s.ID)
	}
	kind, node := keyOf(s)
	as := r.Engine.Host.AsCall(context.WithoutCancel(r.Ctx), run, kind, node, Str(row, "id"))
	id, _ := s.Parameters["id"].(string)
	record := "/" + res.Plural + "/" + url.PathEscape(id)
	ifMatch, try := Str(row, "if_match"), tryOf(run)
	if row == nil {
		var old map[string]any
		if id != "" {
			code, m, etag := r.Do(as, "GET", record, nil)
			switch {
			case code == 200:
				old = m
				if op.Version {
					ifMatch = etag
				}
			case code >= 400 && code < 500 && code != 408 && code != 429: // the account may not read it, or it is gone: no row, no send
				return r.refused(s, try, code, fl.IncidentReadRefused, at, nil)
			default:
				return false, r.later()
			}
		}
		judged := new(model.Judged) // the refusal of this one judgement as the engine made it, never read off the answer
		switch err := r.Engine.Host.MayCall(model.WithAsked(r.Ctx, judged), callRequest(op, res, id, s.Body, old), run, kind, node); {
		case err == nil:
		case errors.Is(err, model.ErrForbidden):
			return r.refused(s, try, http.StatusForbidden, fl.IncidentNotAllowed, at, rowOf(s, res.Name, judged.Refusal))
		default:
			return false, r.later()
		}
		return r.MakeRow(stepBody(r.ID, s, try, ifMatch, at))
	}
	try = tryOf(row)
	row, again, err := r.Sent(row)
	if row == nil {
		return again, err
	}
	return r.send(as, op, res, s, row, id, ifMatch, try, steps)
}

// Sent records the send the driver is about to make, in a write it commits before the request leaves (fl.Sending): the Hook of the step stamps it by
// the database's clock, or, past the window of the key, answers the step outcome_unknown in that same write. It answers the row as recorded, or nil
// when nothing is Sent now (again says the rows changed).
// Law: FlowSettle.unsent_has_no_effect
func (r *Runner) Sent(row map[string]any) (map[string]any, bool, error) {
	cur, tag, ok := r.Get("/flow_steps/" + Str(row, "id"))
	switch {
	case !ok:
		return nil, false, r.later()
	case cur["outcome"] != nil:
		return nil, true, nil // another runner answered it
	}
	n, _ := cur[fl.FieldSends].(json.Number)
	sends, _ := n.Int64()
	code, m, _ := r.Do(r.Ctx, "PATCH", "/flow_steps/"+Str(row, "id"), map[string]any{fl.FieldSends: sends + 1}, "If-Match", tag)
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
		if now, _, ok := r.Get("/flow_steps/" + Str(row, "id")); ok && now["outcome"] != nil {
			return nil, true, nil
		}
	}
	again, err := r.bookkeeping(code)
	return nil, again, err
}

// refused makes the row of a step decided at at whose call was refused before it was sent: failed, with the status, the code and what rowOf
// kept of a refusal by the target's rows (nil for none), in one write.
func (r *Runner) refused(s fl.Step, try, status int, code string, at time.Time, row map[string]any) (bool, error) {
	slog.Warn("flow: a call was refused before it was sent", "run", r.ID, "step", s.ID, "code", code)
	no := map[string]any{"status": status, "code": code}
	maps.Copy(no, row)
	b := stepBody(r.ID, s, try, "", at)
	b["status"], b["outcome"] = fl.StepFailed, map[string]any{"no": no}
	return r.MakeRow(b)
}

// rowOf is what the step s keeps of ref, the refusal of its own call as the engine made it (model.Judged: the judgement before the send, or the
// send's), the call's target being the resource target: the row of the target's table that refused, with its title as it was then, and ExpectedKey when the step lists that row
// in `expect`, the verdict a later drive reads (fl.Kept) and never makes again. It is nil for every other refusal: a nested one (a Hook's queued
// write, a question inside the judgement: no Top, whatever its resource and row), another table's, the default (a lost grant), undetermined, a
// step-up, a scope, a rule's error, and none handed over (a row on the wire is never read).
// Law: FlowExpect.expect_row_iff
func rowOf(s fl.Step, target string, ref *model.Refusal) map[string]any {
	if ref == nil || !ref.Top || ref.Resource != target || ref.Why == nil || len(ref.Scopes) > 0 || ref.Cause != nil {
		return nil
	}
	w := ref.Why
	if w.Code != model.CodeForbidden || w.Undecided || w.StepUp || w.Row == "" || w.Row == model.RowDefault {
		return nil
	}
	out := map[string]any{"row": w.Row}
	if w.RowTitle != "" {
		out[fl.RowTitleKey] = w.RowTitle
	}
	if slices.Contains(s.ExpectRows, w.Row) {
		out[fl.ExpectedKey] = true
	}
	return out
}

// send makes the effect: the request of the call under the key run:step:try, the same one however often it is sent. Its deadline is the earlier
// of the deadline of a send counted from now, after the write that recorded the send committed, and the same counted from that write's instant on
// the database's clock (last_sent_at): an instance's clock ahead of the database's cuts the request short, one behind it never lengthens it. So no
// request of the step outlasts last_sent_at + L, the instant a settle waits for, whatever the clocks. An instance whose clock is ahead of the
// database's by more than the deadline cancels every send before it leaves (safe, never live: docs/flow.md, "The sends of a step"). What the step
// keeps of the answer is its outputs and nothing else.
// Law: FlowSettle.settle_before_landing_pays_twice
func (r *Runner) send(as context.Context, op model.Operation, res model.Resource, s fl.Step, row map[string]any, id, ifMatch string, try int, steps []fl.Step) (bool, error) {
	last, _ := time.Parse(time.RFC3339Nano, Str(row, fl.FieldLastSentAt))
	deadline := r.Engine.Tune.Sending().Deadline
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
		hdr = append(hdr, "Idempotency-Key", callKey(r.ID, s, try))
	}
	var body any
	if op.Body != model.BodyNone {
		body = s.Body
		if len(s.Body) == 0 {
			body = map[string]any{}
		}
	}
	judged := new(model.Judged) // the refusal the api answers with as the engine made it, never read off the answer
	var witness versionlife.Evaluation
	if s.Signature != nil {
		ctx = versionlife.WithEvaluation(ctx, &witness)
	}
	code, m, _ := r.Do(model.WithAnswered(ctx, judged), op.Method, path, body, hdr...)
	switch {
	case code == http.StatusUnprocessableEntity && slices.Contains(faultCodes(m), fl.FaultRunNotRunning):
		return false, nil // the run does not run: the send took no effect and nothing was kept; the step stays unknown and is sent again, under the same key, if an action runs the run
	case code >= 200 && code < 300:
		out := map[string]any{} // the rows of a step are read by people who may not read what the call made
		if s.Operation == fl.EvaluateID {
			if !s.CheckedAnswer(witness, m) || !decisionAnswer(out, m, s.Outputs) || len(model.JSONFaults(map[string]any{"ok": out})) != 0 {
				return r.answer(row, fl.StepFailed, map[string]any{"no": s.ValueFailure(steps, m)}, time.Time{})
			}
		} else {
			for name, field := range s.Outputs {
				if value, present := m[field]; present {
					out[name] = value
				}
			}
		}
		return r.answer(row, fl.StepCompleted, map[string]any{"ok": out}, time.Time{})
	case code >= 400 && code < 500 && code != 408 && code != 425 && code != 429 && (code != 409 || m["code"] != model.CodeContention):
		no := refusal(code, m)
		if c := expected(s.Expect, code, m); c != "" { // a refusal the step lists is its outcome, under the code it listed
			no["code"] = c
		}
		if by := rowOf(s, res.Name, judged.Refusal); code == http.StatusForbidden && by != nil { // a refusal by a row of the target: kept as not_allowed when listed
			maps.Copy(no, by)
			if by[fl.ExpectedKey] == true {
				no["code"] = fl.IncidentNotAllowed
			}
		}
		return r.answer(row, fl.StepFailed, map[string]any{"no": no}, time.Time{}) // the next read sees it: a listed code goes on, any other ends the run
	}
	return false, r.later() // unknown: the key is still ours, the same request goes again
}

// decisionAnswer keeps only declared outputs and the two trace fields. Unlike an optional field
// of a record, every declared output of a value table is required and cannot be null.
// Law: ValueOut.null_output_refuses
func decisionAnswer(out, body map[string]any, outputs map[string]string) bool {
	for _, k := range []string{"row", "version_id"} {
		if _, collision := outputs[k]; collision || Str(body, k) == "" {
			return false
		}
		out[k] = body[k]
	}
	for name, field := range outputs {
		value := answerAt(body, field)
		if value == nil {
			return false
		}
		out[name] = value
	}
	return true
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
// codes of its faults when every one of them is listed (a refused action is a 400 invalid_record whose fault is action_refused). A 401, a 403 and a
// 404 are never expected by a code, whatever is listed: a 403 is kept only by its row (rowOf).
func expected(listed []string, status int, m map[string]any) string {
	if status == http.StatusUnauthorized || status == http.StatusForbidden || status == http.StatusNotFound {
		return ""
	}
	if c := Str(m, "code"); slices.Contains(listed, c) {
		return c
	}
	faults, _ := m["errors"].([]any)
	first := ""
	for _, x := range faults {
		e, _ := x.(map[string]any)
		c := Str(e, "code")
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
func callRequest(op model.Operation, res model.Resource, id string, body, old map[string]any) model.Request {
	r := model.Request{Resource: res.Name, Op: op.Op, ID: id}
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
	case op.ID == fl.EvaluateID: // asked as the action evaluate on the decision, which changes nothing
		r.Op, r.Action, r.Old, r.New = model.OpPatch, "evaluate", old, old
	case op.Action != nil:
		r.Action, r.Old, r.New = op.Action.Name, old, merged()
		if op.To != "" {
			r.New[op.Action.Field] = op.To
		}
	case op.Op == model.OpCreate:
		r.New = body
	case op.Op == model.OpUpdate || op.Op == model.OpPatch:
		r.Old, r.New = old, merged()
	default:
		r.Old = old
	}
	return r
}

// A computation never starts a send. A competing insert causes a reread.
// Law: FlowCompute.no_effect
func (r *Runner) compute(s fl.Step, try int, env condition.Env) (bool, error) {
	out, cell := fl.Compute(s, env)
	if cell != "" {
		return r.EndStep(s, try, fl.StepFailed, map[string]any{"no": map[string]any{"code": fl.IncidentValue, "cell": cell}}, env.At)
	}
	// Law: FlowCompute.redrive
	return r.EndStep(s, try, fl.StepCompleted, map[string]any{"ok": out}, env.At)
}
