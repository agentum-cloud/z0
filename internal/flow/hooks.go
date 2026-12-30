// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package flow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/versionlife"
)

// Spec is the version life of a flow: the frame the decision tables use too. allowed is the question of core's rules (the Allowed of the
// judge), asked first of a create so a caller with no right is told nothing about the flows there are; patchable reads the tables in force
// for the warnings of a save (nil: none).
func Spec(rs []model.Resource, allowed func(context.Context, model.Request) error, patchable Patchable) versionlife.Spec {
	return specWithReader(rs, allowed, patchable, nil)
}

func specWithReader(rs []model.Resource, allowed func(context.Context, model.Request) error, patchable Patchable, read ReadAs) versionlife.Spec {
	c := newCatalogue(rs, allowed)
	c.read = read
	c.patchable = patchable
	return versionlife.Spec{
		Check:  c.check,
		Parent: model.ResFlow, Version: model.ResFlowVersion, ParentKey: "flow_id", Pointer: "active_version_id",
		Copy: []string{"trigger_type"}, Activated: FieldActivatedAt,
		MayCreate: func(ctx context.Context, req model.Request, rec map[string]any) error {
			return versionlife.MayCreate(ctx, allowed, req, rec)
		},
	}
}

// Hooks is rs with the hooks of the seven flow resources; every other resource is left as it is.
//
// read reads a record as a get of the starter or of the account of a run shows it (the input of a manual start, the wait's read of its record),
// timeout is the setting z0.flow.wait_timeout in force, send the clock of a call's send, and patchable Spec's.
// Law: FlowAuthority.step_judged_once
func Hooks(rs []model.Resource, allowed func(context.Context, model.Request) error, read ReadAs, timeout func(context.Context) time.Duration, send func() Sending, patchable Patchable) []model.Resource {
	spec := specWithReader(rs, allowed, patchable, read)
	ops := NewOps(rs)
	out := make([]model.Resource, len(rs))
	for i, r := range rs {
		switch r.Name {
		case model.ResDecision:
			r.Hook = guardTable(r.Hook, allowed)
		case model.ResFlow:
			r.Hook = func(ctx context.Context, req model.Request, rec map[string]any) error {
				if req.Op == model.OpRestore && versionlife.Str(rec, "active_version_id") != "" {
					rd := model.ReaderFrom(ctx)
					ver, found, err := rd.Get(model.ResFlowVersion, versionlife.Str(rec, "active_version_id"))
					if err != nil {
						return err
					}
					if !found {
						return errors.New("cannot restore a flow without its version")
					}
					if err := checkReaders(rd, ver, "/active_version_id"); err != nil {
						return asTheTable(ctx, allowed, req, rec, err)
					}
				}
				if req.Op == model.OpDelete || req.Op == model.OpRestore {
					return nil
				}
				if err := spec.ParentHook(ctx, req, rec); err != nil {
					return err
				}
				if req.Action == model.ActionActivate {
					hold(ctx)
				}
				if err := versionlife.NameNotID(req, rec); err != nil {
					return err
				}
				if err := scheduleStart(ctx, req, rec); err != nil {
					return err
				}
				return guardOneRun(ctx, req, rec)
			}
		case model.ResFlowVersion:
			r.Hook = spec.VersionHook
		case model.ResFlowRun:
			r.Hook = runHook(allowed, spec.MayCreate, ops, read, send)
		case model.ResFlowStep:
			r.Hook = stepHook(spec.MayCreate, send)
		case model.ResFlowWait:
			r.Hook = waitHook(spec.MayCreate, ops, read, timeout)
		case model.ResFlowScan:
			r.Hook = scanHook(spec.MayCreate)
		case model.ResFlowTask:
			r.Hook = taskHook(spec.MayCreate)
		}
		out[i] = r
	}
	return out
}

// guardOneRun refuses a change of one_run_per_record while a run of the flow is live: the option never turns on while a run that did not ask
// for it is live, and never off under one that did.
func guardOneRun(ctx context.Context, req model.Request, rec map[string]any) error {
	if rec[FieldOneRunPerRecord] == nil { // optional in the schema so a create may leave it out; never stored empty
		rec[FieldOneRunPerRecord] = true
	}
	if req.Old == nil || versionlife.SameJSON(req.Old[FieldOneRunPerRecord], rec[FieldOneRunPerRecord]) {
		return nil
	}
	live := make([]any, len(LiveRun))
	for i, s := range LiveRun {
		live[i] = s
	}
	runs, err := model.ReaderFrom(ctx).List(model.ResFlowRun, 1, model.CondEq("flow_id", versionlife.Str(req.Old, "id")), model.CondIn("status", live...))
	if err != nil {
		return err
	}
	if len(runs) > 0 {
		return model.FieldError{Field: "/" + FieldOneRunPerRecord, Code: "run_live", Detail: "a flow's option changes only while none of its runs is live"}
	}
	return nil
}

// scheduleStart keeps the start of the flow's schedule as an activation leaves it (FieldScheduleStartedAt): a version that carries a `schedule` taking force
// while the one it replaces carried none starts the schedule at the instant of the activation; a handover from a version that carries one keeps the
// start, so a window the old row missed runs after it; a version that carries none ends the schedule, and this transaction leaves its task (endTask).
// Law: Schedule.handover_runs_missed_once
func scheduleStart(ctx context.Context, req model.Request, rec map[string]any) error {
	id := versionlife.Str(rec, "active_version_id")
	if req.Action != model.ActionActivate && (req.Old != nil || id == "") { // no activation (ParentHook's rule)
		return nil
	}
	carries := func(vid string) (Schedule, bool, error) {
		if vid == "" {
			return Schedule{}, false, nil
		}
		v, found, err := model.ReaderFrom(ctx).Get(model.ResFlowVersion, vid)
		if err != nil || !found {
			return Schedule{}, false, err
		}
		s, ok := ScheduleOf(v["definition"])
		return s, ok, nil
	}
	_, now, err := carries(id)
	if err != nil {
		return err
	}
	sched, was, err := carries(versionlife.Str(req.Old, "active_version_id"))
	switch {
	case err != nil:
		return err
	case !now && was && req.Old[FieldScheduleStartedAt] != nil:
		rec[FieldScheduleStartedAt] = nil
		return endTask(ctx, versionlife.Str(req.Old, "id"), sched, instant(req.Old[FieldScheduleStartedAt]))
	case !now:
		rec[FieldScheduleStartedAt] = nil
	case !was || req.Old[FieldScheduleStartedAt] == nil:
		rec[FieldScheduleStartedAt] = rec[FieldActivatedAt]
	}
	return nil
}

// endTask is the task the end of the schedule of flow fid leaves, made by the transaction that ends it (a step of the activate): the first due
// instant of the schedule that no run fired, so no due instant is lost silently across an end and a later start. It is one for each schedule
// (unique on the flow and the start).
// Law: Schedule.end_writes_one_task
func endTask(ctx context.Context, fid string, s Schedule, start time.Time) error {
	if start.IsZero() {
		return nil
	}
	due, ok, err := firstNotFired(s, start, func(d time.Time) (bool, error) {
		runs, err := model.ReaderFrom(ctx).List(model.ResFlowRun, 1, model.CondEq("flow_id", fid), model.CondCmp(FieldDueAt, model.Gte, model.TimeText(d)))
		return len(runs) > 0, err
	})
	if err != nil || !ok { // a sequence with no instant left has nothing to name
		return err
	}
	return model.QueueCreateStep(ctx, model.ResFlowTask, map[string]any{"flow_id": fid, FieldScheduleStartedAt: model.TimeText(start), FieldDueAt: model.TimeText(due)})
}

// firstNotFired is the first due instant of s after start that no run of the schedule fired: the next one after the later of start and the latest
// due_at of its runs (each run is at a due instant, and none at or before the start: before_start). runAtOrAfter(d) says a run of the flow has a
// due_at at or after d; it is asked over the due sequence, doubling then halving the index, so an end after years of runs reads a few rows. An
// index's instant is counted on from the instant of lo, the latest index found fired, so only that one is kept: the memory is constant, never the
// sequence up to the doubled index.
// Law: Schedule.ended_task_names_first_not_fired
func firstNotFired(s Schedule, start time.Time, runAtOrAfter func(time.Time) (bool, error)) (time.Time, bool, error) {
	lo, loAt := -1, start // fired(lo) (or lo is -1, at the start), and loAt is its instant
	at := func(i int) (time.Time, bool) {
		d := loAt
		for range i - lo {
			var ok bool
			if d, ok = s.Next(d); !ok {
				return time.Time{}, false
			}
		}
		return d, true
	}
	fired := func(i int) (time.Time, bool, error) {
		d, ok := at(i)
		if !ok {
			return d, false, nil
		}
		f, err := runAtOrAfter(d)
		return d, f, err
	}
	hi := 0 // the first index found not fired
	for {
		d, f, err := fired(hi)
		if err != nil {
			return time.Time{}, false, err
		}
		if !f {
			break
		}
		lo, loAt, hi = hi, d, 2*hi+1
	}
	for hi-lo > 1 {
		mid := lo + (hi-lo)/2
		d, f, err := fired(mid)
		if err != nil {
			return time.Time{}, false, err
		}
		if f {
			lo, loAt = mid, d
		} else {
			hi = mid
		}
	}
	d, ok := at(hi)
	return d, ok, nil
}

// taskHook is the Hook of flow_tasks: a task is made by the transaction that ends a flow's schedule alone (endTask, a step of the activate of the
// flow), never by a client or a handler, and never written; a person closes it by deleting it, as the rows of the table let them.
func taskHook(mayCreate hook) hook {
	return func(ctx context.Context, req model.Request, rec map[string]any) error {
		switch {
		case req.Op == model.OpDelete || req.Op == model.OpRestore:
			return nil
		case req.Op == model.OpCreate && model.IsStep(req) && req.Outer.Resource == model.ResFlow && req.Outer.Action == model.ActionActivate:
			return nil
		}
		if err := mayCreate(ctx, req, rec); err != nil {
			return err
		}
		return fmt.Errorf("%s is made by the end of a schedule alone: a client reads and deletes it", req.Resource)
	}
}

// isEngine says req is the engine's own bookkeeping: made through the api of its handler, which only core hands out.
func isEngine(req model.Request) bool { return req.Handler == HandlerName }

// hook is a Hook of a resource only the engine writes. A create is first asked of the rules (mayCreate), as core's other create hooks do, so a
// caller with no right is told by the rule, not by this refusal, that the resource is there.
type hook = func(context.Context, model.Request, map[string]any) error

func engineOnly(mayCreate hook) hook {
	return func(ctx context.Context, req model.Request, rec map[string]any) error {
		if isEngine(req) {
			return nil
		}
		if err := mayCreate(ctx, req, rec); err != nil {
			return err
		}
		return fmt.Errorf("%s is written by the flow engine alone: a client reads it", req.Resource)
	}
}

// scanHook is engineOnly, and lets one more write through: the delete of a scan row whose version is gone (the cascade of the delete of the version: the
// version is stored deleted before its kids are deleted, and the read is raw and live only). The rows still judge that delete (`ends-with-version`); the
// Hook alone says it is the only delete there is, so a table an app opens to deletes never ends the row of a live version.
func scanHook(mayCreate hook) hook {
	only := engineOnly(mayCreate)
	return func(ctx context.Context, req model.Request, rec map[string]any) error {
		if req.Op == model.OpDelete && !isEngine(req) {
			switch _, found, err := model.ReaderFrom(ctx).Get(model.ResFlowVersion, versionlife.Str(req.Old, "flow_version_id")); {
			case err != nil:
				return err
			case !found:
				return nil
			}
		}
		return only(ctx, req, rec)
	}
}

// runServer are the fields of a run that no client writes, not even with an action: the action changes the status and nothing else (and the try, for
// the actions that say so: actionRun). The fields only a create sets are Immutable in the schema.
var runServer = []string{"node", FieldIncidentCode, "planned", FieldDueAt}

// intOf reads a stored whole number.
func intOf(v any) int64 {
	switch x := v.(type) {
	case int64:
		return x
	case int:
		return int64(x)
	case float64:
		return int64(x)
	case json.Number:
		n, _ := x.Int64()
		return n
	}
	return 0
}

// ended says a status that no write leaves: the run is over.
func ended(status string) bool {
	return status == RunCompleted || status == RunCompensated || status == RunTerminated
}

// engineAction is the engine's own change of a run: no status leaves one that ended (a stop is final whoever writes after it), and the plan is
// made once. The engine's retry (the driver goes on after a settle that landed) is the action retry, with its rules (retryRun).
func engineAction(ctx context.Context, req model.Request, rec map[string]any) error {
	from := versionlife.Str(req.Old, "status")
	if ended(from) && rec["status"] != req.Old["status"] {
		return model.FieldError{Field: "/status", Code: FaultEnded, Detail: "a run that is over does not change"}
	}
	switch {
	case req.Action == ActionRetry:
		return retryRun(ctx, req, rec)
	case rec["planned"] == true && req.Old["planned"] != true: // the plan is made once, by the Hook, in the transaction that sets it
		return planning(ctx, req, rec)
	case rec["planned"] != req.Old["planned"]:
		return model.FieldError{Field: "/planned", Code: model.CodeGenerated, Detail: "the plan is made once and does not change"}
	}
	return nil
}

// actionRun is what a client's action on a run does besides its status: pause writes the database's time of the pause, and any action that leaves
// paused clears it; retry adds one to the try (the rows the engine makes next are the next try) and is refused to a run that began to compensate;
// compensate adds one too, except to an incident met while compensating before the plan, which goes on on the same try; terminate and compensate
// cancel the waits of the run in the same transaction (a write of the Hook, judged as a step of the action), and no other action changes the try;
// compensate is refused (outcome_unknown) while a step of the run was sent and has no stored outcome, and (nothing_to_undo) when no step of the run
// can be undone, and then cancels nothing; settle writes the step it names (settleRun). A wait's deadline is never written by a pause or a resume: a
// run that waits keeps the end it had.
func actionRun(ctx context.Context, req model.Request, rec map[string]any, send func() Sending, ops Ops, read ReadAs) error {
	next := json.Number(strconv.FormatInt(intOf(req.Old["try"])+1, 10)) // a whole number in the Record form
	rec["paused_at"] = nil
	switch req.Action {
	case ActionSettle:
		return settleRun(ctx, req, rec, send().Landing(), ops, read)
	case ActionPause:
		rec["paused_at"] = model.TimeText(req.At)
	case ActionRetry:
		return retryRun(ctx, req, rec)
	case ActionCompensate:
		if err := noUnknownStep(ctx, req.Old); err != nil { // first: an undo of a step that may have landed is never made blind, nor a step of it sent twice
			return err
		}
		if err := nothingToUndo(ctx, req.Old); err != nil { // before anything is written or cancelled: the run stays whole
			return err
		}
		if req.Old[FieldCompensationStarted] != true || req.Old["planned"] == true { // an incident met while compensating, before the plan, goes on on the same try
			rec["try"] = next
		}
		rec[FieldCompensationStarted] = true
		rec["node"], rec[FieldIncidentCode] = nil, nil
		return cancelWaits(ctx, versionlife.Str(req.Old, "id"))
	case ActionTerminate:
		return cancelWaits(ctx, versionlife.Str(req.Old, "id"))
	}
	return nil
}

// retryRun is the action retry, a person's or the engine's: refused to a run that began to compensate and while a step of it was sent and has no
// stored outcome (noUnknownStep); it adds
// one to the try (the rows the engine makes next are the next try; a step that is completed is never made again, so a step settled landed is not
// sent again) and ends the incident (node and incident_code).
func retryRun(ctx context.Context, req model.Request, rec map[string]any) error {
	if req.Old[FieldCompensationStarted] == true || req.Old["planned"] == true {
		return model.FieldError{Field: "/status", Code: "compensating", Detail: "a run that began to compensate goes on by compensate, never forward"}
	}
	if err := noUnknownStep(ctx, req.Old); err != nil {
		return err
	}
	rec["try"] = json.Number(strconv.FormatInt(intOf(req.Old["try"])+1, 10)) // a whole number in the Record form
	rec["node"], rec[FieldIncidentCode] = nil, nil                           // the incident is over; terminate keeps them, the record of why the run ended
	return nil
}

// noUnknownStep refuses an action that opens a try (retry, compensate) while the latest row of a node of the run, of any try, a forward step, an
// undo or an item, was sent and has no stored outcome (openRow): a new try is sent under a new key, and no read can say whether the first one landed.
// It is the early answer; the guard itself is where the next try's row is made (noOpenTry), since the action and the making of the row are two
// transactions.
// Law: FlowSettle.move_needs_nothing_landed
func noUnknownStep(ctx context.Context, run map[string]any) error {
	rows, err := allSteps(model.ReaderFrom(ctx), versionlife.Str(run, "id"))
	if err != nil {
		return err
	}
	for _, r := range latestRows(rows) {
		if openRow(r) {
			return openTry("/status")
		}
	}
	return nil
}

// noOpenTry refuses the row of a node's try made over an earlier row of the node that is open (openRow), in the transaction that makes it: the action
// that raised the run's try committed before, and the earlier row may have been sent, or turned unknown, since. A row at the same try is another
// runner's, which the unique key refuses.
// Law: FlowSettle.move_needs_nothing_landed
func noOpenTry(ctx context.Context, rec map[string]any) error {
	try, node := intOf(rec["try"]), versionlife.Str(rec, "node")
	rows, err := allSteps(model.ReaderFrom(ctx), versionlife.Str(rec, "flow_run_id"), model.CondEq("node", node), model.CondCmp("try", model.Lt, try))
	if err != nil {
		return err
	}
	rows = slices.DeleteFunc(rows, func(r map[string]any) bool { return versionlife.Str(r, "node") != node || intOf(r["try"]) >= try })
	if openRow(latestRows(rows)[node]) {
		return openTry("/try")
	}
	return nil
}

// cancelWaits sets every wait of the run that is still waiting to cancelled, through the Writer of the Hook: they commit with the action, or not at all.
func cancelWaits(ctx context.Context, run string) error {
	waits, err := model.ReaderFrom(ctx).List(model.ResFlowWait, model.MaxLimit, model.CondEq("flow_run_id", run), model.CondEq("status", WaitWaiting))
	if err != nil {
		return err
	}
	for _, w := range waits {
		if err := model.QueueStep(ctx, model.ResFlowWait, versionlife.Str(w, "id"), map[string]any{"status": WaitCancelled}); err != nil {
			return err
		}
	}
	return nil
}

// refuseWrite is the refusal of a client's write of a run that is no declared action. The table is asked first of the write as written (the whole
// request, with the record the write makes), as engineOnly asks of a create: a caller it refuses gets model.ErrAsRule, so that core's own answer to
// the whole request (the 403, or the 404 of a run it may not read, the same for every state of the run) is the answer, and the write is refused
// whatever that answer is; it learns nothing of the run's state. This Hook never returns nil for a write it cannot let through: what it asks is
// a question about a request it copies, and a field of the request it does not carry could turn a no into a yes. A caller the table allows is
// told, for a status that no action leads to, which state the run is in and which it cannot go to; any other write is the engine's alone.
func refuseWrite(allowed func(context.Context, model.Request) error, refuse hook) hook {
	return func(ctx context.Context, req model.Request, rec map[string]any) error {
		if req.Old == nil || req.Op != model.OpUpdate && req.Op != model.OpPatch {
			return refuse(ctx, req, rec)
		}
		if err := asTheTable(ctx, allowed, req, rec, nil); err != nil {
			return err
		}
		if from, to := versionlife.Str(req.Old, "status"), versionlife.Str(rec, "status"); from != to {
			return model.FieldError{Field: "/status", Code: model.CodeActionRefused, Detail: fmt.Sprintf("a run that is %s cannot become %s: pause needs a running run, resume a paused one", from, to)}
		}
		return refuse(ctx, req, rec)
	}
}

// dueHolds refuses the run of a due date whose record changed after the scan that made the key: the record is read in the transaction of the create, and
// its field plus offset must still be the instant the key names (422 due_moved). A record that is gone has no due.
func dueHolds(ctx context.Context, key, record string, ver map[string]any) error {
	moved := model.FieldError{Field: "/trigger_key", Code: FaultDueMoved, Detail: "the date of the record is no longer the instant of this run"}
	parts := strings.SplitN(strings.TrimPrefix(key, TriggerPrefixAt), ":", 3) // <flow>:<record>:<instant>: an id has no colon, an instant has
	a, ok := AtOf(ver["definition"])
	if !ok || len(parts) != 3 || parts[1] != record {
		return moved
	}
	rec, found, err := model.ReaderFrom(ctx).Get(a.Resource, record)
	if err != nil {
		return err
	}
	if !found {
		return moved
	}
	want, err := time.Parse(time.RFC3339Nano, parts[2])
	if due, has := a.Due(rec); err != nil || !has || !due.Equal(want) {
		return moved
	}
	return nil
}

// afterActivation refuses the run of a date at or before the CURRENT activation of the flow f, whichever row of an earlier activation brings it (a
// version activated again): the dates of a version are (activated_at, ...], the activation instant itself is not one.
// Law: FlowAt.no_run_before_activation
func afterActivation(key string, f map[string]any) error {
	due, ok := DueOfKey(key)
	if at, err := time.Parse(time.RFC3339Nano, versionlife.Str(f, FieldActivatedAt)); ok && err == nil && !due.After(at) {
		return model.FieldError{Field: "/trigger_key", Code: "before_activation", Detail: "the due instant is not after the activation of the version in force"}
	}
	return nil
}

// afterStart refuses the run of a schedule's due instant at or before the start of the flow's schedule (FieldScheduleStartedAt), or of a flow whose
// schedule has ended: a later activation starts a new schedule from its own instant and never fires what fell due before it. A handover keeps the
// start, so the bound is never the activation of the version in force.
// Law: Schedule.ended_task_names_first_not_fired
func afterStart(key string, f map[string]any) error {
	due, ok := DueOfKey(key)
	start, err := time.Parse(time.RFC3339Nano, versionlife.Str(f, FieldScheduleStartedAt))
	if !ok || err != nil || !due.After(start) {
		return model.FieldError{Field: "/trigger_key", Code: "before_start", Detail: "the due instant is not after the start of the flow's schedule"}
	}
	return nil
}

// scheduleHolds makes the run of a schedule the record of the instant it fired: the due is the key's, kept in due_at, and a run of the same flow whose due
// is this one or later refuses this one (422 due_passed). The read is an existence read ("a run with due_at >= D exists", no order) of this SERIALIZABLE
// transaction, as the insert is its write: no cursor is written. A create that reads after B (D2) committed reads D2 and is refused (A's D1 is before it).
// Two creates that overlap may both commit: if A (whose clock was before D2) read before B's commit, B's insert breaks A's read, so PostgreSQL orders A
// first, and D2 was not yet due at A's now: the two runs are the two that two deliveries in a row make. One run for one due is also the unique key's.
func scheduleHolds(ctx context.Context, key string, rec map[string]any) error {
	due, ok := ScheduleDue(key)
	if !ok {
		return model.FieldError{Field: "/trigger_key", Code: "bad_key", Detail: "a schedule key is schedule:<flow>:<instant>"}
	}
	later, err := model.ReaderFrom(ctx).List(model.ResFlowRun, 1, model.CondEq("flow_id", versionlife.Str(rec, "flow_id")), model.CondCmp(FieldDueAt, model.Gte, model.TimeText(due)))
	switch {
	case err != nil:
		return err
	case len(later) > 0:
		return model.FieldError{Field: "/trigger_key", Code: FaultDuePassed, Detail: "a run of this due instant or a later one of the flow exists"}
	}
	rec[FieldDueAt] = model.TimeText(due)
	return nil
}

// runHook lets the engine write a run, and a client only an action on one that already exists (retry, pause, resume, compensate, terminate, settle:
// who may is a row of the permission table of flow_runs), which changes its status (settle: its claim) and nothing else.
func runHook(allowed func(context.Context, model.Request) error, mayCreate hook, ops Ops, read ReadAs, send func() Sending) hook {
	refuse := refuseWrite(allowed, engineOnly(mayCreate))
	return func(ctx context.Context, req model.Request, rec map[string]any) error {
		if isEngine(req) {
			if req.Op != model.OpCreate {
				return engineAction(ctx, req, rec)
			}
			// the option is the flow's as this transaction reads it, never what the engine's body says: the owner may turn it on between the
			// engine's read of the flow and this insert, and a run that did not ask for it must not go live while the option is on
			if _, ok := rec["flow_id"]; !ok {
				rec["flow_id"] = nil // so that the pointer of a fault names a member
			}
			f, found, err := model.ReaderFrom(ctx).Get(model.ResFlow, versionlife.Str(rec, "flow_id"))
			switch {
			case err != nil:
				return err
			case !found:
				return model.FieldError{Field: "/flow_id", Code: model.CodeUnknownReference, Detail: "no such flow"}
			}
			rd := model.ReaderFrom(ctx)
			if vid := versionlife.Str(rec, "flow_version_id"); vid != "" {
				ver, ok, err := rd.Get(model.ResFlowVersion, vid)
				if err != nil {
					return err
				}
				if ok {
					if err := checkReaders(rd, ver, "/flow_version_id"); err != nil {
						return err
					}
				}
			}
			rec[FieldOneRunPerRecord] = f[FieldOneRunPerRecord] != false
			key := versionlife.Str(rec, "trigger_key")
			if strings.HasPrefix(key, TriggerPrefixSchedule) || strings.HasPrefix(key, TriggerPrefixAt) { // a due instant makes a run only for the version in force, as this transaction reads it (the pointer of the flow f)
				ver, found, err := model.ReaderFrom(ctx).Get(model.ResFlowVersion, versionlife.Str(rec, "flow_version_id"))
				switch {
				case err != nil:
					return err
				case !found || versionlife.Str(f, "active_version_id") != versionlife.Str(rec, "flow_version_id"):
					return model.FieldError{Field: "/flow_version_id", Code: FaultNotActive, Detail: "a due instant makes a run only of the version in force"}
				}
				if strings.HasPrefix(key, TriggerPrefixAt) {
					if err := afterActivation(key, f); err != nil {
						return err
					}
					return dueHolds(ctx, key, versionlife.Str(rec, "record_id"), ver)
				}
				if err := afterStart(key, f); err != nil {
					return err
				}
				return scheduleHolds(ctx, key, rec)
			}
			return nil
		}
		if req.Op == model.OpCreate { // a person starts a run by hand
			return startByHand(ctx, req, rec, mayCreate, ops, read)
		}
		if req.Old == nil || req.Action == "" || req.Op != model.OpUpdate && req.Op != model.OpPatch {
			return refuse(ctx, req, rec)
		}
		err := clientAction(ctx, req, rec, send, ops, read)
		if err == nil {
			return nil // the table is asked of the action after this Hook, as of every write
		}
		// What refuses the action says what state the run is in (compensating, an outcome that is unknown): only to a caller the table lets act on it
		return asTheTable(ctx, allowed, req, rec, err)
	}
}

// clientAction is the action on a run a client asks: it changes the status and nothing else (runServer), and actionRun does the rest.
func clientAction(ctx context.Context, req model.Request, rec map[string]any, send func() Sending, ops Ops, read ReadAs) error {
	for _, k := range runServer {
		if !versionlife.SameJSON(req.Old[k], rec[k]) {
			return errors.New(k + ": an action changes the status of a run and nothing else")
		}
	}
	return actionRun(ctx, req, rec, send, ops, read)
}

// asTheTable is the Hook's refusal fault of the write req makes of the record rec, told to a caller the table allows only: the table is asked
// of the write as written (the whole request, with the record the write makes), and a caller it refuses gets model.ErrAsRule, so that core's own
// answer to the whole request is the answer. An error of the question is returned as it is.
func asTheTable(ctx context.Context, allowed func(context.Context, model.Request) error, req model.Request, rec map[string]any, fault error) error {
	asked := req
	asked.New = rec
	switch err := allowed(ctx, asked); {
	case errors.Is(err, model.ErrForbidden):
		return model.ErrAsRule
	case err != nil:
		return err
	}
	return fault
}
