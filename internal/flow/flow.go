// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package flow is the flow engine of core: the seven resources a flow is kept in (docs/flow.md, "The seven resources"), their hooks, and the
// definition a version is saved with. The resources are declared in the root package, closed until a permission table opens them.
package flow

import (
	"strconv"
	"strings"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
)

// The seven resources of the flow engine.
const (
	ResFlow    = "flow"
	ResVersion = "flow_version"
	ResRun     = "flow_run"
	ResStep    = "flow_step"
	ResWait    = "flow_wait"
	ResScan    = "flow_scan"
	ResTask    = "flow_task"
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
// outbox row it leaves), and no client writes it. A date (`at`) at or before it never makes a run of the version in force, and the row of an earlier
// activation, delivered late, ends. A schedule is bound by ScheduleStartKey instead.
const ActivatedKey = "activated_at"

// ScheduleStartKey is the field of a flow that holds the start of its schedule: the instant of the activation that put a version carrying a `schedule`
// in force while none was. A handover to another version that carries one keeps it, an activation of a version that carries none clears it (the
// schedule ends), and only the engine writes it. A schedule is the flow's, not a version's: a due instant after the start runs once, under the
// version in force when it fires, so a window missed before a handover runs after it; one at or before the start never runs (before_start).
const ScheduleStartKey = "schedule_started_at"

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
// left as it is); it is named for the time it writes. Settle says what became of a step whose outcome is unknown, and leaves the run an incident.
const (
	ActionRetry      = "retry"
	ActionCompensate = "compensate"
	ActionResume     = "resume"
	ActionPause      = "pause"
	ActionSettle     = "settle"
)

// SettledKey is the field of a run that is the Input of settle: the claim of a person who looked at the target, {"node", "landed", "outputs"}.
// The step row of the node keeps what it says and who said it; the run keeps the last claim.
const SettledKey = "settled"

// The fields of a step row that a send and a settle write: the count of sends the engine asks for, the first and the last instant of a send of
// the try (the database's clock, committed before the request leaves), and who settled an unknown outcome, and when.
const (
	SendsKey       = "sends"
	SentAtKey      = "sent_at"
	LastSentAtKey  = "last_sent_at"
	SettledByKey   = "settled_by"
	SettledKindKey = "settled_kind"
	SettledViaKey  = "settled_via"
	SettledAtKey   = "settled_at"
)

// Sending is the clock of the send of a call, read on the database's clock alone. A step is sent again under its key only while now + Landing <
// sent_at + Window, and an unknown outcome is settled only from last_sent_at + Landing on: no request of the step lands after it.
// Law: FlowTry.resend_near_window_end_pays_twice
type Sending struct {
	Window   time.Duration // how long after its first send the app it calls remembers the step's key, less a margin: 23 of the 24 hours
	Deadline time.Duration // how long one send may take, from the committed instant of that send: 30 seconds
}

// Landing is L: the deadline of a send, and as long again for a request that left to be accepted.
func (s Sending) Landing() time.Duration { return 2 * s.Deadline }

// Drives says a move of a run is one the driver goes on from: retry, compensate and resume, and a settle whose claim (run, the record the move
// left) says the step landed, after which the driver itself moves the run on by retry. A settle that did not land leaves the run to a person.
// Law: FlowSettle.settle_landed_continues
func Drives(move string, run map[string]any) bool {
	if move == ActionSettle {
		c, _ := run[SettledKey].(map[string]any)
		return c["landed"] == true
	}
	return move == ActionRetry || move == ActionCompensate || move == ActionResume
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
func OneLiveRun() model.Index {
	return model.Index{
		Name:    "flow_runs_one_live_key",
		Columns: []string{"flow_id", "record_id"},
		Unique:  true,
		Where:   "((" + model.LiveSQL + ") AND one_per_record AND (status = ANY (ARRAY['running'::text, 'paused'::text, 'incident'::text, 'compensating'::text])))",
	}
}

// WaitingOn is the index that answers "which runs wait for this record": the rows still waiting, by resource and target.
func WaitingOn() model.Index {
	return model.Index{
		Name:    "flow_waits_waiting_idx",
		Columns: []string{"resource", "target_id"},
		Where:   "(status = 'waiting'::text)",
	}
}
