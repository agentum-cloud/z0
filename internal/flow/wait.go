// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package flow

import (
	"context"
	"errors"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/versionlife"
)

// waitHook is the Hook of flow_waits, written by the engine alone. A create registers the wait and judges `until` in the same transaction,
// so a record approved before the run got there is seen at once, and one written meanwhile makes the database abort one side. A write that
// follows is a settle: the Hook reads the record and the database's clock and ends the wait, or refuses (not_due) and nothing is written.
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
			return settle(ctx, req, rec, ops, read)
		}
		return nil
	}
}

// cancelOf accepts the write a stop of a run makes of a wait that is waiting: waiting to cancelled, of the wait of that run, and no other member.
func cancelOf(req model.Request, rec map[string]any) error {
	run := versionlife.Str(req.Outer.Old, "id")
	switch {
	case req.Op != model.OpPatch && req.Op != model.OpUpdate, req.Old["status"] != WaitWaiting, rec["status"] != WaitCancelled, versionlife.Str(req.Old, "flow_run_id") != run:
		return model.FieldError{Field: "/status", Code: "not_cancel", Detail: "a stop of a run cancels the waits of that run that are waiting, and changes nothing else"}
	}
	for _, k := range append([]string{"woken_by", "ended_code"}, settled...) {
		if !versionlife.SameJSON(req.Old[k], rec[k]) {
			return errors.New(k + ": a stop cancels a wait and changes nothing else")
		}
	}
	return nil
}

// runOf is the run of a wait, which must be running: a wait is made and ended only for a run that goes on (a paused run settles nothing).
func runOf(ctx context.Context, id string) (map[string]any, error) {
	run, found, err := model.ReaderFrom(ctx).Get(ResRun, id)
	switch {
	case err != nil:
		return nil, err
	case !found:
		return nil, model.FieldError{Field: "/flow_run_id", Code: "not_found", Detail: "no such run"}
	case versionlife.Str(run, "status") != RunRunning:
		return nil, model.FieldError{Field: "/flow_run_id", Code: "not_running", Detail: "a wait is made and ended for a run that is running"}
	}
	return run, nil
}

// waitStep is the wait member of the step node of the version the run is of.
func waitStep(ctx context.Context, run map[string]any, node string) (*WaitFor, error) {
	rd := model.ReaderFrom(ctx)
	ver, found, err := rd.Get(ResVersion, versionlife.Str(run, "flow_version_id"))
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, model.FieldError{Field: "/flow_run_id", Code: "not_found", Detail: "the version of the run is not there"}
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
// run's account, and ends in matched when `until` is TRUE now, else in timeout when its deadline is past already, else waiting with the deadline
// the database's clock and the timeout or the instant give. A record
// that is gone, or that the run may not read, is a refused create: the wait has no row and the driver ends the step in an incident.
func register(ctx context.Context, req model.Request, rec map[string]any, ops Ops, read ReadAs, timeout func(context.Context) time.Duration) error {
	if s := rec["status"]; s != nil && s != WaitWaiting || rec["woken_by"] != nil || rec["ended_code"] != nil {
		return model.FieldError{Field: "/status", Code: "server_field", Detail: "a wait starts waiting"}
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
	id := versionlife.Str(rec, "target_id")
	target, gone, refused, err := readTarget(ctx, run, w.Resource, id, read)
	switch {
	case err != nil:
		return err
	case refused:
		return model.FieldError{Field: "/target_id", Code: IncidentWaitReadRefused, Detail: "the run may not read the record it waits for"}
	case gone:
		return model.FieldError{Field: "/target_id", Code: IncidentWaitRecordGone, Detail: "the record waited for is not there"}
	}
	t, err := ops.Until(w.Until, w.Resource, target, req.At)
	if err != nil {
		return err
	}
	switch {
	case t == model.TriTrue:
		rec["status"] = WaitMatched
	case !end.After(req.At): // a deadline already past, and the record does not meet `until`: the wait is made ended, and no settle is asked
		rec["status"] = WaitTimeout
	}
	return nil
}

// endOf is the instant a wait registered at `at` ends and the kind of that instant. A timeout (or the setting, when the step names none) is a
// duration from `at`; a deadline is an instant, read once now (a literal, a field of the run's input, a field of the latest completed row of a
// step) and never again, so a later edit of the record it came from moves nothing. Either way it is at most MaxWait after `at`. A deadline that is
// no instant is the refused create wait_deadline_invalid.
func endOf(ctx context.Context, at time.Time, run map[string]any, w *WaitFor, timeout func(context.Context) time.Duration) (time.Time, string, error) {
	if w.Deadline == nil {
		d := w.Timeout
		if d == 0 {
			d = timeout(ctx)
		}
		return deadlineOf(at, d), DeadlineDuration, nil
	}
	t, err := deadlineValue(ctx, run, w.Deadline)
	if err != nil {
		return time.Time{}, "", err
	}
	if t.IsZero() {
		return time.Time{}, "", model.FieldError{Field: "/deadline", Code: IncidentWaitDeadlineInvalid, Detail: "the deadline of the wait is no instant"}
	}
	return deadlineOf(at, min(t.Sub(at), MaxWait)), DeadlineInstant, nil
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
	rows, err := model.ReaderFrom(ctx).List(ResStep, model.MaxLimit, model.CondEq("flow_run_id", versionlife.Str(run, "id")), model.CondEq("node", m[2]), model.CondEq("status", StepCompleted))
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

// settled are the members of a wait that no write changes.
var settled = []string{"flow_run_id", "node", "try", "resource", "target_id", "until", "deadline", "deadline_kind"}

// settle ends a wait that is waiting, on what the record and the database's clock say now, and nothing else: `until` TRUE is matched, whatever
// the clock says (a late poll never turns a matched wait into a timeout, and the first exit is the only one); else past the deadline is timeout;
// else the write is refused (not_due) and leaves the row as it is. A record that is gone, or that the run may not read, ends it as gone, and
// ended_code says which of the two (wait_record_gone, wait_read_refused).
// Law: FlowWait.settle_sound
func settle(ctx context.Context, req model.Request, rec map[string]any, ops Ops, read ReadAs) error {
	if req.Old["status"] != WaitWaiting {
		return model.FieldError{Field: "/status", Code: "not_waiting", Detail: "a wait is settled from waiting only"}
	}
	for _, k := range settled {
		if !versionlife.SameJSON(req.Old[k], rec[k]) {
			return errors.New(k + ": a wait keeps it; only its end is written")
		}
	}
	if rec["status"] != WaitWaiting {
		return model.FieldError{Field: "/status", Code: "server_field", Detail: "the engine's hook ends a wait, a write does not"}
	}
	run, err := runOf(ctx, versionlife.Str(req.Old, "flow_run_id"))
	if err != nil {
		return err
	}
	resource := versionlife.Str(req.Old, "resource")
	target, gone, refused, err := readTarget(ctx, run, resource, versionlife.Str(req.Old, "target_id"), read)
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
		rec["status"] = WaitTimeout
	default:
		return model.FieldError{Field: "/status", Code: WaitNotDue, Detail: "the record does not meet the condition and the deadline has not come"}
	}
	return nil
}
