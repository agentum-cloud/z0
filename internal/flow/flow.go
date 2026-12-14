// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package flow is the flow engine of core: the six resources a flow is kept in (docs/flow.md, "The six resources"), their hooks, and the
// definition a version is saved with. The resources are declared in the root package, closed until a permission table opens them.
package flow

import (
	"strconv"
	"strings"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
)

// The six resources of the flow engine.
const (
	ResFlow    = "flow"
	ResVersion = "flow_version"
	ResRun     = "flow_run"
	ResStep    = "flow_step"
	ResWait    = "flow_wait"
	ResScan    = "flow_scan"
)

// HandlerName is the Name of the outbox handler of the engine: the one writer of the runs, the steps and the waits. A write is the engine's own
// bookkeeping when it comes through the api of that handler (Request.Handler is this name).
const HandlerName = "z0_flow"

// OneRunKey is the field of a flow that says one live run of it for a record; each run copies it (one_per_record) when it is made.
const OneRunKey = "one_run_per_record"

// CursorKey is the field of the scan row (ResScan) of an `at` version that holds the instant its last scan reached (the cursor, one for each version: the
// pass of a version that was retired moves nothing of the version that replaced it). Only the engine writes it. A schedule keeps none: its runs are its
// record (DueKey).
const CursorKey = "scanned_until"

// ReachKey is the field of the scan row of an `at` version that holds the end of the latest scan of the version that began (written before the scan lists,
// never back). Only the engine writes it; the delivery of a write's `due:` row makes a run only for a due up to it. No Match reads the scan row: a pass
// writes nothing that a write of a watched record has read, so it aborts none.
const ReachKey = "scan_reach"

// DueKey is the field of a run that holds the due instant of a schedule run, the one its trigger_key names: the Hook of the create sets it, and
// refuses a due before the latest of the flow's schedule runs, so the run is the record of the instant that fired.
const DueKey = "due_at"

// The prefixes of the trigger_key of a run a due instant makes: schedule:<flow>:<instant>. A run with one is made only for a version in force.
const KeySchedule = "schedule:"

// ScheduleDue is the due instant a schedule key names (schedule:<flow>:<instant>; an id has no colon, an instant has).
func ScheduleDue(key string) (time.Time, bool) {
	_, inst, ok := strings.Cut(strings.TrimPrefix(key, KeySchedule), ":")
	if !ok {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339Nano, inst)
	return t, err == nil
}

// ActivatedKey is the field of a flow that holds the instant of its latest activation: every activation stamps it (the instant of the move, the At of the
// outbox row it leaves), and no client writes it. A due instant before it never makes a run of the version in force: a version put in force again
// does not fire what fell due while another was, nor does the row of its earlier activation.
const ActivatedKey = "activated_at"

// KeyDue is the due instant a schedule key or an `at` key names.
func KeyDue(key string) (time.Time, bool) {
	if !strings.HasPrefix(key, KeyAt) {
		return ScheduleDue(key)
	}
	parts := strings.SplitN(strings.TrimPrefix(key, KeyAt), ":", 3) // <flow>:<record>:<instant>
	if len(parts) != 3 {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339Nano, parts[2])
	return t, err == nil
}

// The statuses of a run. A run is live while it is running, paused, incident or compensating.
const (
	RunRunning      = "running"
	RunPaused       = "paused"
	RunIncident     = "incident"
	RunCompensating = "compensating"
	RunDone         = "done"
	RunCompensated  = "compensated"
	RunTerminated   = "terminated"
)

// The moves of a run an operator makes that the driver goes on from: it drives the run again after them. Pause is no such move (a paused run is
// left as it is); it is named for the time it writes.
const (
	MoveRetry      = "retry"
	MoveCompensate = "compensate"
	MoveResume     = "resume"
	MovePause      = "pause"
)

// Drives says a move of a run is one the driver goes on from.
func Drives(move string) bool {
	return move == MoveRetry || move == MoveCompensate || move == MoveResume
}

// The kinds of key a run's token carries (claim key): a forward call (the key run:step:try) and, for compensation, an undo.
const (
	KeyForward = "forward"
	KeyUndo    = "undo"
)

// LiveRun are the statuses of a run that still counts against the one live run of a flow and a record.
var LiveRun = model.LiveRun // the one list: the engine's erase reads it too (it cannot import this package)

// The statuses of a step.
const (
	StepActive      = "active"
	StepCompleted   = "completed"
	StepSkipped     = "skipped"
	StepFailed      = "failed"
	StepCompensated = "compensated"
)

// OutcomeUnknown is the code of a step that was sent and has no answer past the window its key is remembered in: it may have an effect.
const OutcomeUnknown = "outcome_unknown"

// The statuses of a wait, and the two kinds of its deadline.
const (
	WaitWaiting   = "waiting"
	WaitMatched   = "matched"
	WaitTimeout   = "timeout"
	WaitCancelled = "cancelled"
	WaitGone      = "gone"

	DeadlineDuration = "duration"
	DeadlineInstant  = "instant"
)

// The codes of a wait that ends a run in an incident: the `failed` row of the wait's node keeps one as outcome.no.code (a registration the Hook
// refuses carries it as the code of the fault).
const (
	IncidentWaitTimeout     = "wait_timeout"
	IncidentWaitReadRefused = "wait_read_refused"
	IncidentWaitRecordGone  = "wait_record_gone"
	// IncidentWaitDeadlineInvalid is a wait whose deadline reads a NULL, or a value that is no instant.
	IncidentWaitDeadlineInvalid = "wait_deadline_invalid"
)

// The codes of an each that ends a run in an incident, as outcome.no.code of the failed row of its snapshot: the list has more records than
// z0.flow.each_max, or more bytes than a JSON value may hold. Never a prefix: no item runs.
const (
	IncidentEachTooMany  = "each_too_many"
	IncidentEachTooLarge = "each_too_large"
)

// EachIncidents are the codes of an each's snapshot above.
var EachIncidents = []string{IncidentEachTooMany, IncidentEachTooLarge}

// SnapshotNode is the node of the row that keeps the list an each runs over.
func SnapshotNode(each string) string { return each + ":items" }

// ItemNode is the node of the row of body step sub of item i (the position in the snapshot) of an each.
func ItemNode(each string, i int, sub string) string { return each + ":" + strconv.Itoa(i) + ":" + sub }

// WaitIncidents are the codes above.
var WaitIncidents = []string{IncidentWaitTimeout, IncidentWaitReadRefused, IncidentWaitRecordGone, IncidentWaitDeadlineInvalid}

// WaitNotDue is the code of the refusal of a settle that has nothing to settle yet: the record does not meet `until` and the deadline has not come.
const WaitNotDue = "not_due"

// OneLiveRun is the unique index of the runs: one live run of a flow for a record, among the runs that ask for it (one_per_record).
func OneLiveRun() model.Partial {
	return model.Partial{
		Name:    "flow_runs_one_live_key",
		Columns: []string{"flow_id", "record_id"},
		Unique:  true,
		Where:   "((" + model.LiveSQL + ") AND one_per_record AND (status = ANY (ARRAY['running'::text, 'paused'::text, 'incident'::text, 'compensating'::text])))",
	}
}

// WaitingOn is the index that answers "which runs wait for this record": the rows still waiting, by resource and target.
func WaitingOn() model.Partial {
	return model.Partial{
		Name:    "flow_waits_waiting_idx",
		Columns: []string{"resource", "target_id"},
		Where:   "(status = 'waiting'::text)",
	}
}
