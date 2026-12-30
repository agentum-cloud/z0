// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package driver

import (
	"fmt"
	"net/http"
	"slices"
	"strings"

	fl "github.com/agentum-cloud/z0/internal/flow"
)

// The compensation of a run (docs/flow.md, "Compensate"): the calls that undo the steps it completed, last first, one under the key
// run:step:undo:try. It is driven from the rows, as the run is: a runner that dies is replaced by one that reads the same rows.

// keyOf is the kind of key a call of the step s is under, and the stepId its token names: the call of a step is forward; the undo of step x (the row
// of the node undo:x) is an undo call for x, which the plan of the run lists.
func keyOf(s fl.Step) (key, node string) {
	if x, ok := strings.CutPrefix(s.ID, fl.UndoPrefix); ok {
		return fl.KeyKindUndo, x
	}
	return fl.KeyKindForward, s.ID
}

// callKey is the Idempotency-Key of the call of s at try: run:step:try for a step, run:step:undo:try for its undo.
func callKey(run string, s fl.Step, try int) string {
	if key, node := keyOf(s); key == fl.KeyKindUndo {
		return fmt.Sprintf("%s:%s:undo:%d", run, node, try)
	}
	return fmt.Sprintf("%s:%s:%d", run, s.ID, try)
}

// undo goes on with the compensation of a run, one write at a time. While it has no plan, the step that was sent and has no answer is sent again
// under its own key (its stored answer is replayed, or it lands, or it is refused: the call is taken while the run compensates and has no plan),
// and then the plan is asked for (the Hook refuses it while such a step is left and makes it from the rows). With the plan, the undos go in its
// order, each under its own key; a refused undo is an incident, and `compensate` again goes on from the plan with the next try. When every step is
// undone the run is `compensated`. A plan that is empty (the step in flight was refused) is an incident, `nothing_to_undo`. An undo is decided
// at the instant its row keeps, as a step is: every send of it carries the values bound at that instant.
func (r *Runner) undo(run map[string]any, tag string, def any, steps []fl.Step, rows map[string]map[string]any) (bool, error) {
	in, _ := run["input"].(map[string]any)
	rd := fl.Reading{Input: in, Done: map[string]map[string]any{}}
	steps = fl.Flatten(steps, func(node string) map[string]any { return rows[node] }) // the steps of the items of an each are steps of the run
	for _, s := range steps {
		if valid, err := r.restored(tag, def, s, rows[s.ID]); !valid {
			return false, err
		}
		if out, ok := fl.Kept(s, rows[s.ID]); ok {
			rd.Done[s.ID] = out
		}
	}
	if run["planned"] != true {
		for _, s := range steps {
			if row := rows[s.ID]; s.Operation != "" && Str(row, "status") == fl.StepActive {
				return r.call(run, tag, def, steps, s, row, fl.ItemReading(s, steps, rows, rd), fl.DecidedAt(row))
			}
		}
		code, m, _ := r.Do(r.Ctx, "PATCH", "/flow_runs/"+r.ID, map[string]any{"planned": true}, "If-Match", tag)
		if code == http.StatusUnprocessableEntity && slices.Contains(faultCodes(m), fl.FaultStepUnknown) { // a step was sent since the rows were read: read them again
			return true, nil
		}
		return r.bookkeeping(code)
	}
	if len(fl.PlanOf(run)) == 0 { // a plan of nothing is never `compensated`
		return false, r.incident(tag, fl.IncidentNothingToUndo, "")
	}
	for _, id := range fl.PlanOf(run) {
		forward := rows[id]
		if Str(forward, "status") == fl.StepCompensated {
			continue
		}
		i := slices.IndexFunc(steps, func(s fl.Step) bool { return s.ID == id })
		if i < 0 || steps[i].Undo == nil {
			return false, r.incident(tag, fl.IncidentUndo, id)
		}
		u := steps[i].Undo
		us := fl.Step{ID: fl.UndoPrefix + id, Operation: u.Operation, Parameters: u.Parameters, Body: u.Body, Signature: u.Signature}
		urow := rows[us.ID]
		switch Str(urow, "status") {
		case fl.StepCompleted:
			return r.undone(forward)
		case fl.StepFailed:
			switch code := Str(outcomeOf(urow, "no"), "code"); {
			case code == fl.IncidentOutcomeUnknown: // the undo may have landed: a person settles it, and a new try is never made over it
				return false, r.incident(tag, fl.IncidentOutcomeUnknown, us.ID)
			case !remade(urow, tryOf(run)): // refused under this try: the run is an incident (a try that compensate made since is another)
				return false, r.incident(tag, fl.IncidentUndo, id)
			}
			urow = nil
		}
		return r.call(run, tag, def, steps, us, urow, fl.ItemReading(steps[i], steps, rows, rd), StepInstant())
	}
	return false, r.SetStatus(tag, fl.RunCompensated, "", "")
}

// undone marks the row of a step whose undo is completed: compensated.
func (r *Runner) undone(row map[string]any) (bool, error) {
	cur, tag, ok := r.Get("/flow_steps/" + Str(row, "id"))
	if !ok {
		return false, r.later()
	}
	if Str(cur, "status") == fl.StepCompensated {
		return true, nil
	}
	return r.makeRowWrite(r.Do(r.Ctx, "PATCH", "/flow_steps/"+Str(row, "id"), map[string]any{"status": fl.StepCompensated}, "If-Match", tag))
}

// makeRowWrite is the answer of a write of a row as makeRow says it: the run does not run any longer (run_not_running, run_not_compensating), or what
// bookkeeping says.
func (r *Runner) makeRowWrite(code int, m map[string]any, _ string) (bool, error) {
	if code == http.StatusUnprocessableEntity {
		if codes := faultCodes(m); slices.Contains(codes, fl.FaultRunNotRunning) || slices.Contains(codes, fl.FaultRunNotCompensating) {
			return false, nil
		}
	}
	return r.bookkeeping(code)
}
