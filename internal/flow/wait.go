// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package flow

import (
	"cmp"
	"context"
	"errors"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/versionlife"
)

// waitHook is the Hook of flow_waits, written by the engine alone. A create registers the wait and judges `until` in the same transaction,
// so a record approved before the run got there is seen at once, and one written meanwhile makes the database abort one side. A write that
// follows asks for its end (endWait): the Hook reads the record and the database's clock and ends the wait, or refuses (not_due) and nothing is
// written.
func waitHook(mayCreate hook, ops Ops, read ReadAs, timeout func(context.Context) time.Duration) hook {
	refuse := engineOnly(mayCreate)
	return func(ctx context.Context, req model.Request, rec map[string]any) error {
		if model.IsStep(req) { // the stop of the run that waits: its wait is cancelled in the same transaction, and nothing else changes
			return cancelOf(req, rec)
		}
		if !isEngine(req) {
			return refuse(ctx, req, rec)
		}
		switch req.Op {
		case model.OpCreate:
			return register(ctx, req, rec, ops, read, timeout)
		case model.OpUpdate, model.OpPatch:
			return endWait(ctx, req, rec, ops, read)
		case model.OpDelete:
			return errNoDelete
		}
		return nil
	}
}

// errNoDelete refuses the engine's delete of a row of flow_steps or flow_waits: a decision of a try is never taken back, so no delete frees the
// unique key of its (run, node, try) or hides it from the read of the other table (FlowDecide, "no row of either table is deleted").
var errNoDelete = errors.New("a row of a step or a wait is a decision of its try: it is never deleted")

// FaultDecided is the code of a create of a step row or a wait refused because its (run, node, try) is decided already: a wait of that try that the row
// is not the end of, or a step row under a wait. The driver reads the rows again.
const FaultDecided = "decided"

// decidedKey is the (run, node, try) of the row rec.
func decidedKey(rec map[string]any) []model.Cond {
	return []model.Cond{model.CondEq("flow_run_id", versionlife.Str(rec, "flow_run_id")), model.CondEq("node", versionlife.Str(rec, "node")), model.CondEq("try", intOf(rec["try"]))}
}

// WaitEnd is the row of a step that the wait w, ended, ends in: matched is completed {"ok":{"outcome":"matched"}}, timed_out is failed
// wait_timeout, gone is failed with its ended_code (wait_record_gone when it has none); a wait that waits or was cancelled ends in none (ok is false). The driver
// makes that row, and the Hook of a step takes no other over a wait (overWait).
func WaitEnd(w map[string]any) (status string, outcome map[string]any, ok bool) {
	no := func(code string) map[string]any { return map[string]any{"no": map[string]any{"code": code}} }
	switch versionlife.Str(w, "status") {
	case WaitMatched:
		return StepCompleted, map[string]any{"ok": map[string]any{"outcome": WaitMatched}}, true
	case WaitTimedOut:
		return StepFailed, no(IncidentWaitTimeout), true
	case WaitGone:
		return StepFailed, no(cmp.Or(versionlife.Str(w, "ended_code"), IncidentWaitRecordGone)), true
	}
	return "", nil, false
}

// noStep refuses the wait of a (run, node, try) that has a row of a step: the try is decided (a skip, an end, a refusal). It reads first, in this
// write's SERIALIZABLE transaction, so a step row that commits beside the wait makes the database abort one of them and the retry reads the other.
// Law: FlowDecide.one_decision_per_try
func noStep(ctx context.Context, rec map[string]any) error {
	rows, err := model.ReaderFrom(ctx).List(model.ResFlowStep, 1, decidedKey(rec)...)
	hold(ctx)
	switch {
	case err != nil:
		return err
	case len(rows) > 0:
		return model.FieldError{Field: "/try", Code: FaultDecided, Detail: "a row of the step of this try is there: the try is decided"}
	}
	return nil
}

// overWait refuses the row of a step of a (run, node, try) that has a wait, unless it is that wait's end (WaitEnd): a skip, an active row, a
// refusal or another end over a wait is a second decision of the try. The wait is read in this write's SERIALIZABLE transaction, so a wait that
// commits beside the row makes the database abort one of them and the retry reads the other.
// Law: FlowDecide.one_decision_per_try
func overWait(ctx context.Context, rec map[string]any) error {
	ws, err := model.ReaderFrom(ctx).List(model.ResFlowWait, 1, decidedKey(rec)...)
	hold(ctx)
	if err != nil || len(ws) == 0 {
		return err
	}
	if status, outcome, ok := WaitEnd(ws[0]); ok && rec["status"] == status && versionlife.SameJSON(rec["outcome"], outcome) {
		return nil
	}
	return model.FieldError{Field: "/status", Code: FaultDecided, Detail: "a wait of this try decides it: the row of its step is the end the wait came to"}
}

type holdKey struct{}

// WithHold is ctx with a test's seam f: the Hook of a create of a step or a wait calls it after its read of the other table and before the
// write, in the write's own transaction, on each try, so a test holds a drive there while another commits. No code of z0 sets it.
func WithHold(ctx context.Context, f func()) context.Context {
	return context.WithValue(ctx, holdKey{}, f)
}

func hold(ctx context.Context) {
	if f, _ := ctx.Value(holdKey{}).(func()); f != nil {
		f()
	}
}

// cancelOf accepts the write a stop of a run makes of a wait that is waiting: waiting to cancelled, of the wait of that run, and no other member.
func cancelOf(req model.Request, rec map[string]any) error {
	run := versionlife.Str(req.Outer.Old, "id")
	switch {
	case req.Op != model.OpPatch && req.Op != model.OpUpdate, req.Old["status"] != WaitWaiting, rec["status"] != WaitCancelled, versionlife.Str(req.Old, "flow_run_id") != run:
		return model.FieldError{Field: "/status", Code: "not_cancel", Detail: "a stop of a run cancels the waits of that run that are waiting, and changes nothing else"}
	}
	for _, k := range append([]string{FieldWakeEventID, "ended_code"}, waitFixed...) {
		if !versionlife.SameJSON(req.Old[k], rec[k]) {
			return errors.New(k + ": a stop cancels a wait and changes nothing else")
		}
	}
	return nil
}

// runOf is the run of a wait, which must be running: a wait is made and ended only for a run that goes on (a paused run ends no wait).
func runOf(ctx context.Context, id string) (map[string]any, error) {
	run, found, err := model.ReaderFrom(ctx).Get(model.ResFlowRun, id)
	switch {
	case err != nil:
		return nil, err
	case !found:
		return nil, model.FieldError{Field: "/flow_run_id", Code: model.CodeUnknownReference, Detail: "no such run"}
	case versionlife.Str(run, "status") != RunRunning:
		return nil, model.FieldError{Field: "/flow_run_id", Code: FaultRunNotRunning, Detail: "a wait is made and ended for a run that is running"}
	}
	return run, nil
}

// waitStep is the wait member of the step node of the version the run is of.
func waitStep(ctx context.Context, run map[string]any, node string) (*WaitFor, error) {
	rd := model.ReaderFrom(ctx)
	ver, found, err := rd.Get(model.ResFlowVersion, versionlife.Str(run, "flow_version_id"))
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, model.FieldError{Field: "/flow_run_id", Code: model.CodeUnknownReference, Detail: "the version of the run is not there"}
	}
	steps, err := StepsOf(ver["definition"])
	if err != nil {
		return nil, err
	}
	for _, s := range steps {
		if s.ID == node && s.Wait != nil {
			return s.Wait, nil
		}
	}
	return nil, model.FieldError{Field: "/node", Code: "not_a_wait", Detail: "the node is no wait step of the version of the run"}
}

// readTarget reads the record waited for as the run's account reads it, as that account's get shows it: a field its rows hide is not in the record,
// so a condition on it is undetermined. gone is true when the record is not there or the run may not read it (a record that cannot be read is not
// found, FlowWait), and refused when it is there and the rules said no: the two have their own incident code.
func readTarget(ctx context.Context, run map[string]any, resource, id string, read ReadAs) (rec map[string]any, gone, refused bool, err error) {
	if _, found, err := model.ReaderFrom(ctx).Get(resource, id); err != nil || !found {
		return nil, !found, false, err
	}
	rec, found, err := read(ctx, resource, id, run)
	switch {
	case err != nil:
		return nil, false, false, err
	case !found:
		return nil, true, true, nil
	}
	return rec, false, false, nil
}

// register is the create of a wait: it takes the resource, the condition and the kind of deadline from the definition, reads the record as the
// run's account, and ends in matched when `until` is TRUE now, else in timed_out when its deadline is past already, else waiting with the deadline
// the database's clock and the timeout or the instant give. A record
// that is gone, or that the run may not read, is a refused create: the wait has no row and the driver ends the step in an incident.
func register(ctx context.Context, req model.Request, rec map[string]any, ops Ops, read ReadAs, timeout func(context.Context) time.Duration) error {
	if s := rec["status"]; s != nil && s != WaitWaiting || rec[FieldWakeEventID] != nil || rec["ended_code"] != nil {
		return model.FieldError{Field: "/status", Code: model.CodeGenerated, Detail: "a wait starts waiting"}
	}
	if err := noStep(ctx, rec); err != nil { // first: a decided try reads no record
		return err
	}
	run, err := runOf(ctx, versionlife.Str(rec, "flow_run_id"))
	if err != nil {
		return err
	}
	w, err := waitStep(ctx, run, versionlife.Str(rec, "node"))
	if err != nil {
		return err
	}
	rec["resource"], rec["until"], rec["status"] = w.Resource, w.UntilRaw, WaitWaiting
	end, kind, err := endOf(ctx, req.At, run, w, timeout)
	if err != nil {
		return err
	}
	rec["deadline"], rec["deadline_kind"] = model.TimeText(end), kind
	id := versionlife.Str(rec, "record_id")
	target, gone, refused, err := readTarget(ctx, run, w.Resource, id, read)
	switch {
	case err != nil:
		return err
	case refused:
		return model.FieldError{Field: "/record_id", Code: IncidentWaitReadRefused, Detail: "the run may not read the record it waits for"}
	case gone:
		return model.FieldError{Field: "/record_id", Code: IncidentWaitRecordGone, Detail: "the record waited for is not there"}
	}
	t, err := ops.Until(w.Until, w.Resource, target, req.At)
	if err != nil {
		return err
	}
	switch {
	case t == model.TriTrue:
		rec["status"] = WaitMatched
	case !end.After(req.At): // a deadline already past, and the record does not meet `until`: the wait is made ended, and no end is asked for
		rec["status"] = WaitTimedOut
	}
	return nil
}

// endOf is the instant a wait registered at `at` ends and the kind of that instant. A timeout (or the setting, when the step names none) is a
// duration from `at`; a deadline is an instant, read once now (a literal, a field of the run's input, a field of the latest completed row of a
// step) and never again, so a later edit of the record it came from moves nothing. Either way it is at most MaxWait after `at`. A deadline that is
// no instant is the refused create wait_deadline_invalid.
func endOf(ctx context.Context, at time.Time, run map[string]any, w *WaitFor, timeout func(context.Context) time.Duration) (time.Time, string, error) {
	if w.Deadline == nil && w.Timeout == 0 {
		return deadlineOf(at, timeout(ctx)), DeadlineDuration, nil
	}
	return w.endAt(at, func(ref any) (time.Time, error) {
		return deadlineValue(ctx, run, ref)
	})
}

// endAt resolves an explicit timeout or deadline at the same instant in a run and a preview.
func (w *WaitFor) endAt(at time.Time, resolve func(any) (time.Time, error)) (time.Time, string, error) {
	if w.Deadline == nil {
		return deadlineOf(at, w.Timeout), DeadlineDuration, nil
	}
	t, err := resolve(w.Deadline)
	if err != nil {
		return time.Time{}, "", err
	}
	if t.IsZero() {
		return time.Time{}, "", model.FieldError{Field: "/deadline", Code: IncidentWaitDeadlineInvalid, Detail: "the deadline of the wait is no instant"}
	}
	return deadlineOf(at, t.Sub(at)), DeadlineInstant, nil
}

// deadlineValue reads the deadline a definition names: the zero time for a NULL or a value that is no instant.
func deadlineValue(ctx context.Context, run map[string]any, ref any) (time.Time, error) {
	s, _ := ref.(string)
	m := reference.FindStringSubmatch(s)
	if m == nil {
		return instant(s), nil // a literal
	}
	if m[1] == "input" {
		in, _ := run["input"].(map[string]any)
		return instant(in[m[3]]), nil
	}
	rows, err := model.ReaderFrom(ctx).List(model.ResFlowStep, model.MaxLimit, model.CondEq("flow_run_id", versionlife.Str(run, "id")), model.CondEq("node", m[2]), model.CondEq("status", StepCompleted))
	if err != nil {
		return time.Time{}, err
	}
	var latest map[string]any
	for _, r := range rows {
		if latest == nil || intOf(r["try"]) > intOf(latest["try"]) {
			latest = r
		}
	}
	out, _ := latest["outcome"].(map[string]any)
	ok, _ := out["ok"].(map[string]any)
	return instant(ok[m[3]]), nil
}

// deadlineOf is the instant a wait registered at `at` ends: after timeout, never more than MaxWait later.
func deadlineOf(at time.Time, timeout time.Duration) time.Time { return at.Add(min(timeout, MaxWait)) }

// instant reads a stored time, which the Record form gives as text.
func instant(v any) time.Time {
	switch x := v.(type) {
	case time.Time:
		return x
	case string:
		t, _ := time.Parse(time.RFC3339Nano, x)
		return t
	}
	return time.Time{}
}

// waitFixed are the members of a wait that no write changes.
var waitFixed = []string{"flow_run_id", "node", "try", "resource", "record_id", "until", "deadline", "deadline_kind"}

// endWait ends a wait that is waiting, on what the record and the database's clock say now, and nothing else: `until` TRUE is matched, whatever
// the clock says (a late poll never turns a matched wait into one that timed out, and the first exit is the only one); else past the deadline is
// timed_out; else the write is refused (not_due) and leaves the row as it is. A record that is gone, or that the run may not read, ends it as gone, and
// ended_code says which of the two (wait_record_gone, wait_read_refused).
// Law: FlowWait.settle_sound
func endWait(ctx context.Context, req model.Request, rec map[string]any, ops Ops, read ReadAs) error {
	if req.Old["status"] != WaitWaiting {
		return model.FieldError{Field: "/status", Code: FaultNotWaiting, Detail: "a wait is ended from waiting only"}
	}
	for _, k := range waitFixed {
		if !versionlife.SameJSON(req.Old[k], rec[k]) {
			return errors.New(k + ": a wait keeps it; only its end is written")
		}
	}
	if rec["status"] != WaitWaiting {
		return model.FieldError{Field: "/status", Code: model.CodeGenerated, Detail: "the engine's hook ends a wait, a write does not"}
	}
	run, err := runOf(ctx, versionlife.Str(req.Old, "flow_run_id"))
	if err != nil {
		return err
	}
	resource := versionlife.Str(req.Old, "resource")
	target, gone, refused, err := readTarget(ctx, run, resource, versionlife.Str(req.Old, "record_id"), read)
	if err != nil {
		return err
	}
	if gone {
		rec["status"], rec["ended_code"] = WaitGone, IncidentWaitRecordGone
		if refused {
			rec["ended_code"] = IncidentWaitReadRefused
		}
		return nil
	}
	w, err := waitStep(ctx, run, versionlife.Str(req.Old, "node"))
	if err != nil {
		return err
	}
	t, err := ops.Until(w.Until, resource, target, req.At)
	if err != nil {
		return err
	}
	deadline := instant(req.Old["deadline"])
	switch {
	case t == model.TriTrue:
		rec["status"] = WaitMatched
	case !req.At.Before(deadline):
		rec["status"] = WaitTimedOut
	default:
		return model.FieldError{Field: "/status", Code: FaultNotDue, Detail: "the record does not meet the condition and the deadline has not come"}
	}
	return nil
}
