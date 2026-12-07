// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"time"

	fl "github.com/agentum-cloud/z0/internal/flow"
	"github.com/agentum-cloud/z0/internal/model"
)

// The schedule of a flow (docs/flow.md, "Schedules"): the activation of a version whose trigger has `schedule` leaves one row of the outbox for the
// handler z0_flow, tagged flowScheduleTag. Its delivery is `fire`: it makes the run of the latest due instant that has come, then answers RetryAt the
// next due instant, so the row is delivered again then and its attempts never grow. The row ends, answering nothing more, when its version is no longer
// in force. The run is the record of the instant: it keeps it (flow_runs.due_at), and the flow's latest due is read from the runs, never from a cursor.
// So a new version, a second row and a second runner never make a run of an instant again (the key schedule:<flow>:<instant> is unique), and the Hook
// of the create, in its own transaction, refuses an instant before the latest one that has its run (due_passed), so a delivery that computed its
// instant before another committed a later one makes none. Nothing is written after the create.

// flowScheduleTag marks the tag of the activation of a version that has a schedule.
const flowScheduleTag = "schedule"

// fire is the delivery of the row of the schedule of the version of the event.
func (r *flowRunner) fire(ev Event) error {
	code, ver, _ := r.do(r.ctx, "GET", "/flow_versions/"+ev.RecordID, nil)
	switch code {
	case http.StatusOK:
	case http.StatusNotFound:
		slog.Info("flow: a schedule ended, its version is gone", "version", ev.RecordID)
		return nil
	default:
		return later()
	}
	if flowStr(ver, "status") != "active" { // retired by another activation or by an operator: the schedule of this version ends
		slog.Info("flow: a schedule ended, its version is no longer in force", "version", ev.RecordID)
		return nil
	}
	if a, isAt := fl.AtOf(ver["definition"]); isAt {
		return r.scan(ev, ver, a)
	}
	sched, ok := fl.ScheduleOf(ver["definition"])
	if !ok {
		slog.Warn("flow: a schedule ended, its definition has none", "version", ev.RecordID)
		return nil
	}
	fid := flowStr(ver, "flow_id")
	cursor, ok := r.lastDue(fid, ev.At)
	if !ok {
		return later()
	}
	now := r.e.now()
	if due, found := sched.Latest(cursor, now); found { // the last due instant of the window: a missed window runs once
		body := map[string]any{"flow_id": fid, "flow_version_id": ev.RecordID, "trigger_key": fl.KeySchedule + fid + ":" + due.UTC().Format(time.RFC3339Nano)}
		switch code, m, _ := r.do(r.ctx, "POST", "/flow_runs", body); {
		case code == http.StatusCreated, code == http.StatusConflict: // 409: the run of this instant exists, another runner or row made it
		case code == http.StatusUnprocessableEntity && slices.Contains(faultCodes(m), "due_passed"): // a later instant has its run: this one was computed before it
		case code == http.StatusUnprocessableEntity && slices.Contains(faultCodes(m), "not_active"): // retired between the read above and the create
			slog.Info("flow: a schedule ended, its version is no longer in force", "version", ev.RecordID)
			return nil
		case code >= 400 && code < 500 && code != 408 && code != 429: // a refusal the next instant meets again: never an error while the version is in force
			slog.Warn("flow: a schedule's run was refused", "flow", fid, "version", ev.RecordID, "status", code)
			return RetryAt(r.next(sched, cursor, now))
		default:
			return later()
		}
		cursor = due
	}
	return RetryAt(r.next(sched, cursor, now))
}

// lastDue is the later of the activation `from` and the due instant of the latest schedule run of the flow fid (flow_runs.due_at, the record of what
// fired): no instant before either is due. ok is false when the runs could not be read, to be tried again. A required field only can be sorted, so
// the page is the 200 runs of the flow with a due after `from` made last, and the answer the latest due of them: the create refuses a due before one
// that has its run, so the runs made last hold the latest ones.
func (r *flowRunner) lastDue(fid string, from time.Time) (time.Time, bool) {
	q := url.Values{"flow_id": {fid}, fl.DueKey + "_gt": {model.TimeText(from)}, "sort": {"-created_at"}, "limit": {"200"}}
	code, page, _ := r.do(r.ctx, "GET", "/flow_runs?"+q.Encode(), nil)
	if code != http.StatusOK {
		return time.Time{}, false
	}
	items, _ := page["items"].([]any)
	for _, x := range items {
		m, _ := x.(map[string]any)
		if t, err := time.Parse(time.RFC3339Nano, flowStr(m, fl.DueKey)); err == nil && t.After(from) {
			from = t
		}
	}
	return from, true
}

// next is the first due instant after the cursor and after now: a delivery that comes early (a clock a little behind) waits for the next one.
func (r *flowRunner) next(s fl.Schedule, cursor, now time.Time) time.Time {
	if cursor.After(now) {
		now = cursor
	}
	if d, ok := s.Next(now); ok {
		return d
	}
	return now.Add(24 * time.Hour)
}

// cursor is the cursor of the flow fid, moved to `to` when `to` is after it (never back); with init only a cursor that is empty is set. ok is false when
// the flow could not be read or written, to be tried again.
func (r *flowRunner) cursor(fid string, to time.Time, init bool) (cur time.Time, ok bool) {
	for range 5 {
		flow, tag, ok := r.get("/flows/" + fid)
		if !ok {
			return time.Time{}, false
		}
		cur, _ = time.Parse(time.RFC3339Nano, flowStr(flow, fl.CursorKey))
		if !cur.IsZero() && (init || !to.After(cur)) {
			return cur, true
		}
		code, _, _ := r.do(r.ctx, "PATCH", "/flows/"+fid, map[string]any{fl.CursorKey: to.UTC().Format(time.RFC3339Nano)}, "If-Match", tag)
		switch {
		case code == http.StatusOK:
			return to, true
		case code != http.StatusPreconditionFailed: // another runner moved it first: read it again
			slog.Warn("flow: the cursor of a schedule could not be written", "flow", fid, "status", code)
			return time.Time{}, false
		}
	}
	return time.Time{}, false
}
