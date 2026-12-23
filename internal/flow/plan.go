// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package flow

import (
	"context"
	"slices"
	"strings"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/versionlife"
)

// PlanOf is the stepIds a run's compensation undoes, in the order it undoes them.
func PlanOf(run map[string]any) []string {
	var out []string
	l, _ := run["plan"].([]any)
	for _, x := range l {
		if s, ok := x.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// planning is the write of the undo plan: the run is compensating and `planned` goes from false to true. The Hook makes the plan itself, in the
// transaction of this write, from the rows of the steps as they are in it, and refuses (step_unknown) while a step has been sent and has no answer:
// an effect that may be there is never left out of the plan, and an unknown step is never undone, it is sent again under its own key first (a forward
// key is taken while the run compensates and has no plan). The plan is the completed call steps that have a `compensate` call, last first; a wait is
// never in it, and a step that was refused or skipped has nothing to undo. The plan is a subset of undoTargets.
// Law: FlowMoves.plan_has_target
func planning(ctx context.Context, req model.Request, rec map[string]any) error {
	if versionlife.Str(req.Old, "status") != RunCompensating || versionlife.Str(rec, "status") != RunCompensating {
		return model.FieldError{Field: "/planned", Code: FaultRunNotCompensating, Detail: "a plan is made for a run that compensates"}
	}
	_, steps, rows, err := stepsAndRows(ctx, req.Old)
	if err != nil {
		return err
	}
	calls := map[string]bool{} // the steps that send: the row of a delay is active while it counts and sent nothing
	for _, s := range steps {
		calls[s.ID] = s.Operation != ""
	}
	done := map[string]bool{}
	for _, r := range rows {
		node, status := versionlife.Str(r, "node"), versionlife.Str(r, "status")
		switch {
		case strings.HasPrefix(node, UndoPrefix):
		case status == StepActive && calls[node]:
			return model.FieldError{Field: "/planned", Code: FaultStepUnknown, Detail: "a step was sent and has no answer: it is resolved under its own key before the plan"}
		case status == StepFailed && unknownOutcome(r):
			return model.FieldError{Field: "/planned", Code: IncidentOutcomeUnknown, Detail: "a step may have an effect that no read can find: a person looks at the target and settles the step (settle), or ends the run (terminate)"}
		case status == StepCompleted:
			done[node] = true
		}
	}
	plan := []any{}
	for _, s := range slices.Backward(steps) {
		if done[s.ID] && s.Undo != nil {
			plan = append(plan, s.ID)
		}
	}
	rec["plan"] = plan
	return nil
}

// stepsAndRows are the definition of the run's version, its steps and every row of the steps of the run, as this transaction reads them. A version
// that is not there is a fault, never no steps: the effects would be left in place and the run called compensated.
func stepsAndRows(ctx context.Context, run map[string]any) (any, []Step, []map[string]any, error) {
	rd := model.ReaderFrom(ctx)
	ver, found, err := rd.Get(model.ResFlowVersion, versionlife.Str(run, "flow_version_id"))
	switch {
	case err != nil:
		return nil, nil, nil, err
	case !found:
		return nil, nil, nil, model.FieldError{Field: "/flow_version_id", Code: model.CodeUnknownReference, Detail: "the version of the run is not there: no plan can be made"}
	}
	steps, err := StepsOf(ver["definition"])
	if err != nil {
		return nil, nil, nil, err
	}
	rows, err := allSteps(rd, versionlife.Str(run, "id"))
	snaps := map[string]map[string]any{} // the rows of the lists of the eaches: the steps of their items are steps of the run (Flatten)
	for _, r := range rows {
		if n := versionlife.Str(r, "node"); strings.HasSuffix(n, ":items") && versionlife.Str(r, "status") == StepCompleted {
			snaps[n] = r
		}
	}
	return ver["definition"], Flatten(steps, func(node string) map[string]any { return snaps[node] }), rows, err
}

// allSteps are every row of the steps of a run that meets more, a page at a time: oldest first, the next page from the time of the last row (an id
// has no order). A full page that holds no row not seen yet is an error, never a list that is cut short and acted on.
func allSteps(rd model.Reader, run string, more ...model.Cond) ([]map[string]any, error) {
	var out []map[string]any
	seen := map[string]bool{}
	base := append([]model.Cond{model.CondEq("flow_run_id", run)}, more...)
	conds := base
	for {
		page, err := rd.List(model.ResFlowStep, model.MaxLimit, conds...)
		if err != nil {
			return nil, err
		}
		fresh := 0
		for _, r := range page {
			if id := versionlife.Str(r, "id"); !seen[id] {
				seen[id], fresh = true, fresh+1
				out = append(out, r)
			}
		}
		if len(page) < model.MaxLimit {
			return out, nil
		}
		if fresh == 0 {
			return nil, model.FieldError{Field: "/planned", Code: "too_many_steps", Detail: "a page of rows made in one instant: the steps of the run cannot be read in full"}
		}
		conds = append(slices.Clone(base), model.CondCmp("created_at", model.Gte, page[len(page)-1]["created_at"]))
	}
}

// latestRows are the rows with the highest try of each node among rows: the row each node is at.
func latestRows(rows []map[string]any) map[string]map[string]any {
	out := map[string]map[string]any{}
	for _, r := range rows {
		if n := versionlife.Str(r, "node"); out[n] == nil || intOf(r["try"]) > intOf(out[n]["try"]) {
			out[n] = r
		}
	}
	return out
}

// unknownOutcome says a step row was failed with the code of a send whose answer never came (past the window of its key).
func unknownOutcome(row map[string]any) bool {
	o, _ := row["outcome"].(map[string]any)
	no, _ := o["no"].(map[string]any)
	return no["code"] == IncidentOutcomeUnknown
}

// openRow says a step row was sent and has no stored outcome, whatever its status: active with a send (its request may be in flight, or may have
// landed and lost its answer), or failed outcome_unknown. Its call may have landed: no next try of its node opens over it, and a person settles it.
// Law: FlowSettle.move_needs_nothing_landed
func openRow(row map[string]any) bool {
	switch versionlife.Str(row, "status") {
	case StepActive:
		return !instant(row[FieldSentAt]).IsZero()
	case StepFailed:
		return unknownOutcome(row)
	}
	return false
}

// openTry is the refusal of an action or a row that would open a node's next try while the node's latest row is open (openRow).
func openTry(field string) error {
	return model.FieldError{Field: field, Code: IncidentOutcomeUnknown, Detail: "a step was sent and has no stored outcome: a new try is sent under a new key and could make it twice; " +
		"wait for its answer, or, once the run is an incident, look at the target and settle the step (settle), or end the run (terminate)"}
}

// undoTargets are the ids of the steps that declare an undo and were sent or applied: a row `active` (sent, no answer: the plan resolves it first),
// `completed`, `compensated` (so `compensate` again is open when only the last settle failed), or `failed` with an unknown outcome. A step that was
// skipped or refused with a known code, a delay, a wait, an undo row (node `undo:*`), and a step with no undo are not targets.
func undoTargets(steps []Step, rows []map[string]any) []string {
	var out []string
	for _, s := range steps {
		if s.Undo == nil || s.Operation == "" {
			continue
		}
		if slices.ContainsFunc(rows, func(r map[string]any) bool { return versionlife.Str(r, "node") == s.ID && sentRow(r) }) {
			out = append(out, s.ID)
		}
	}
	return out
}

// sentRow says a step row is one whose call was sent or applied (see undoTargets).
func sentRow(r map[string]any) bool {
	switch versionlife.Str(r, "status") {
	case StepActive, StepCompleted, StepCompensated:
		return true
	case StepFailed:
		return unknownOutcome(r)
	}
	return false
}

// nothingToUndo refuses `compensate` of a run with no target: the run stays as it was.
// Law: FlowMoves.compensate_needs_a_target
func nothingToUndo(ctx context.Context, run map[string]any) error {
	_, steps, rows, err := stepsAndRows(ctx, run)
	if err != nil || len(undoTargets(steps, rows)) > 0 {
		return err
	}
	return model.FieldError{Field: "/status", Code: IncidentNothingToUndo, Detail: "no step of this run that was sent declares compensate: nothing to undo; terminate ends the run"}
}

// undoneStep says the step row may become compensated: its run compensates and has its plan, the step is in it, and the row of its undo is completed.
func undoneStep(ctx context.Context, step map[string]any) error {
	rd := model.ReaderFrom(ctx)
	runID, node := versionlife.Str(step, "flow_run_id"), versionlife.Str(step, "node")
	run, found, err := rd.Get(model.ResFlowRun, runID)
	switch {
	case err != nil:
		return err
	case !found || versionlife.Str(run, "status") != RunCompensating:
		return model.FieldError{Field: "/status", Code: FaultRunNotCompensating, Detail: "a step is undone by a run that compensates"}
	case run["planned"] != true || !slices.Contains(PlanOf(run), node):
		return model.FieldError{Field: "/status", Code: FaultNotUndone, Detail: "a step is compensated when it is in the plan of its run"}
	}
	undone, err := rd.List(model.ResFlowStep, 1, model.CondEq("flow_run_id", runID), model.CondEq("node", UndoPrefix+node), model.CondEq("status", StepCompleted))
	if err != nil {
		return err
	}
	if len(undone) == 0 {
		return model.FieldError{Field: "/status", Code: FaultNotUndone, Detail: "the undo of the step has no completed row"}
	}
	return nil
}

// undoStep says the row of the undo of step may be made: its run compensates, has its plan, and the step is in it.
func undoStep(ctx context.Context, runID, step string) error {
	run, found, err := model.ReaderFrom(ctx).Get(model.ResFlowRun, runID)
	switch {
	case err != nil:
		return err
	case !found:
		return model.FieldError{Field: "/flow_run_id", Code: model.CodeUnknownReference, Detail: "no such run"}
	case versionlife.Str(run, "status") != RunCompensating:
		return model.FieldError{Field: "/flow_run_id", Code: FaultRunNotCompensating, Detail: "an undo is made for a run that compensates"}
	case run["planned"] != true || !slices.Contains(PlanOf(run), step):
		return model.FieldError{Field: "/flow_run_id", Code: FaultNotUndone, Detail: "an undo is made for a step of the plan of its run"}
	}
	return nil
}
