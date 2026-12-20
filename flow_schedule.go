// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"log/slog"
	"net/http"
	"slices"
	"time"

	fl "github.com/agentum-cloud/z0/internal/flow"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/outbox"
)

// The schedule of a flow (docs/flow.md, "Schedules"): the activation of a version whose trigger has `schedule` leaves one row of the outbox for the
// handler z0_flow, tagged flowScheduleTag. Its delivery is `fire`: it makes the run of the latest due instant that has come, then answers RetryAt the
// next due instant, so the row is delivered again then and its attempts never grow. The row ends, answering nothing more, when its version is no longer
// in force; the row of the version in force goes on from the start of the flow's schedule (flows.schedule_started_at), which a handover to a version
// that carries a schedule keeps, so a window the old row missed is run by the new one. The run is the record of the instant: it keeps it (flow_runs.due_at), and no cursor is read or written. So a new version, a second row and a
// second runner never make a run of an instant again (the key schedule:<flow>:<instant> is unique), and the Hook of the create, in its own transaction,
// refuses an instant at or before the latest one that has its run (due_passed), so a delivery that computed its instant before another committed a later
// one makes none. Nothing is written after the create.

// flowScheduleTag marks the tag of the activation of a version that has a schedule.
const flowScheduleTag = "schedule"

// Fire is the delivery of the row of the schedule of the version vid (the tag), made by an activation of the flow of the event (ev.RecordID).
func (r *flowRunner) Fire(ev model.Event, vid string) error {
	code, flow, _ := r.Do(r.Ctx, "GET", "/flows/"+ev.RecordID, nil)
	switch code {
	case http.StatusOK:
	case http.StatusNotFound:
		slog.Info("flow: a schedule ended, its flow is gone", "flow", ev.RecordID)
		return nil
	default:
		return r.later()
	}
	if flowStr(flow, "active_version_id") != vid { // another version was activated, or this one was put in force again later: the schedule of this row ends
		slog.Info("flow: a schedule ended, its version is no longer in force", "version", vid)
		return nil
	}
	code, ver, _ := r.Do(r.Ctx, "GET", "/flow_versions/"+vid, nil)
	switch code {
	case http.StatusOK:
	case http.StatusNotFound:
		slog.Info("flow: a schedule ended, its version is gone", "version", vid)
		return nil
	default:
		return r.later()
	}
	ev.RecordID = vid // from here the code reads the event as the version's: its id is the record
	// The row is the one of the flow's latest activation, or it ends: a version put in force again has a newer row, and the old one (still alive,
	// delivered late) would fire what fell due in the gap. The flow's own activated_at is the lower bound of every instant.
	if act, err := time.Parse(time.RFC3339Nano, flowStr(flow, fl.ActivatedKey)); err == nil {
		if act.After(ev.At) {
			slog.Info("flow: a schedule row ended, its version was activated again", "version", ev.RecordID)
			return nil
		}
		ev.At = act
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
	// the schedule is the flow's: no instant at or before its start is due, whichever version took force since (a window missed before a handover runs
	// after it); one that has its run is refused by the create (due_passed), so no read of the runs is needed here
	cursor, err := time.Parse(time.RFC3339Nano, flowStr(flow, fl.ScheduleStartKey))
	if err != nil {
		slog.Info("flow: a schedule ended, no version in force carries one", "flow", fid)
		return nil
	}
	now := r.Engine.now()
	if due, found := sched.Latest(cursor, now); found { // the last due instant of the window: a missed window runs once
		body := map[string]any{"flow_id": fid, "flow_version_id": ev.RecordID, "trigger_key": fl.KeySchedule + fid + ":" + due.UTC().Format(time.RFC3339Nano)}
		switch code, m, _ := r.Do(r.Ctx, "POST", "/flow_runs", body); {
		case contended(code, m): // the create could not be serialized in its budget: made again, the instant is not lost
			return r.later()
		case code == http.StatusCreated, code == http.StatusConflict: // 409: the run of this instant exists, another runner or row made it
		case code == http.StatusUnprocessableEntity && slices.Contains(faultCodes(m), "due_passed"): // this instant or a later one has its run: this one was computed before it
		case code == http.StatusUnprocessableEntity && slices.Contains(faultCodes(m), "not_active"): // retired between the read above and the create
			slog.Info("flow: a schedule ended, its version is no longer in force", "version", ev.RecordID)
			return nil
		case code >= 400 && code < 500 && code != 408 && code != 429: // a refusal the next instant meets again: never an error while the version is in force
			slog.Warn("flow: a schedule's run was refused", "flow", fid, "version", ev.RecordID, "status", code)
			return &outbox.WaitError{At: r.next(sched, cursor, now)}
		default:
			return r.later()
		}
		cursor = due
	}
	return &outbox.WaitError{At: r.next(sched, cursor, now)}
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
