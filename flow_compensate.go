// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"fmt"
	"maps"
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
		return fl.KeyUndo, x
	}
	return fl.KeyForward, s.ID
}

// callKey is the Idempotency-Key of the call of s at try: run:step:try for a step, run:step:undo:try for its undo.
func callKey(run string, s fl.Step, try int) string {
	if key, node := keyOf(s); key == fl.KeyUndo {
		return fmt.Sprintf("%s:%s:undo:%d", run, node, try)
	}
	return fmt.Sprintf("%s:%s:%d", run, s.ID, try)
}

// undo goes on with the compensation of a run, one write at a time. While it has no plan, the step that was sent and has no answer is sent again
// under its own key (its stored answer is replayed, or it lands, or it is refused: the call is taken while the run compensates and has no plan),
// and then the plan is asked for (the Hook refuses it while such a step is left and makes it from the rows). With the plan, the undos go in its
// order, each under its own key; a refused undo is an incident, and `compensate` again goes on from the plan with the next try. When every step is
// undone the run is `compensated`. A plan that is empty (the step in flight was refused) is an incident, `nothing_to_undo`.
func (r *flowRunner) undo(run map[string]any, tag string, steps []fl.Step, rows map[string]map[string]any) (bool, error) {
	in, _ := run["input"].(map[string]any)
	rd := fl.Reading{Input: in, Done: map[string]map[string]any{}}
	steps = fl.Flatten(steps, func(node string) map[string]any { return rows[node] }) // the steps of the items of an each are steps of the run
	for _, s := range steps {
		if out, ok := stepKept(s, rows[s.ID]); ok {
			rd.Done[s.ID] = out
		}
	}
	if run["planned"] != true {
		for _, s := range steps {
			if row := rows[s.ID]; s.Operation != "" && flowStr(row, "status") == fl.StepActive {
				return r.call(run, tag, s, row, itemReading(s, steps, rows, rd))
			}
		}
		code, m, _ := r.do(r.ctx, "PATCH", "/flow_runs/"+r.id, map[string]any{"planned": true}, "If-Match", tag)
		if code == http.StatusUnprocessableEntity && slices.Contains(faultCodes(m), "step_unknown") { // a step was sent since the rows were read: read them again
			return true, nil
		}
		return bookkeeping(code)
	}
	if len(fl.PlanOf(run)) == 0 { // Lean `empty_plan_is_incident`: a plan of nothing is never `compensated`
		return false, r.incident(tag, fl.WhyNothing, "")
	}
	for _, id := range fl.PlanOf(run) {
		forward := rows[id]
		if flowStr(forward, "status") == fl.StepCompensated {
			continue
		}
		i := slices.IndexFunc(steps, func(s fl.Step) bool { return s.ID == id })
		if i < 0 || steps[i].Undo == nil {
			return false, r.incident(tag, fl.WhyUndo, id)
		}
		u := steps[i].Undo
		us := fl.Step{ID: fl.UndoPrefix + id, Operation: u.Operation, Parameters: u.Parameters, Body: u.Body}
		urow := rows[us.ID]
		switch flowStr(urow, "status") {
		case fl.StepCompleted:
			return r.undone(forward)
		case fl.StepFailed:
			if tryOf(urow) >= tryOf(run) { // refused under this try: the run is an incident (a try that compensate made since is another)
				return false, r.incident(tag, fl.WhyUndo, id)
			}
			urow = nil
		}
		return r.call(run, tag, us, urow, itemReading(steps[i], steps, rows, rd))
	}
	return false, r.settle(tag, fl.RunCompensated, "", "")
}

// itemReading is rd as the step s reads it: for a step of an item of an each, the item as $item and the outputs of the steps of the same item under
// their own ids ($steps.<sub>.x); any other step reads rd.
func itemReading(s fl.Step, steps []fl.Step, rows map[string]map[string]any, rd fl.Reading) fl.Reading {
	if s.Of == "" {
		return rd
	}
	group := strings.TrimSuffix(s.ID, s.Sub) // "<each>:<i>:"
	done := maps.Clone(rd.Done)
	for _, b := range steps {
		if out, ok := stepKept(b, rows[b.ID]); ok && b.Of == s.Of && strings.HasPrefix(b.ID, group) {
			done[b.Sub] = out
		}
	}
	rd.Done, rd.Item, rd.Each = done, s.Item, s.Of
	return rd
}

// undone marks the row of a step whose undo is completed: compensated.
func (r *flowRunner) undone(row map[string]any) (bool, error) {
	cur, tag, ok := r.get("/flow_steps/" + flowStr(row, "id"))
	if !ok {
		return false, later()
	}
	if flowStr(cur, "status") == fl.StepCompensated {
		return true, nil
	}
	return r.makeRowWrite(r.do(r.ctx, "PATCH", "/flow_steps/"+flowStr(row, "id"), map[string]any{"status": fl.StepCompensated}, "If-Match", tag))
}

// makeRowWrite is the answer of a write of a row as makeRow says it: the run does not run any longer (not_running), or what bookkeeping says.
func (r *flowRunner) makeRowWrite(code int, m map[string]any, _ string) (bool, error) {
	if code == http.StatusUnprocessableEntity && slices.Contains(faultCodes(m), "not_running") {
		return false, nil
	}
	return bookkeeping(code)
}
