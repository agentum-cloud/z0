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
// never in it, and a step that was refused or skipped has nothing to undo.
func planning(ctx context.Context, req model.Request, rec map[string]any) error {
	if versionlife.Str(req.Old, "status") != RunCompensating || versionlife.Str(rec, "status") != RunCompensating {
		return model.FieldError{Field: "/planned", Code: "not_compensating", Detail: "a plan is made for a run that compensates"}
	}
	rd := model.ReaderFrom(ctx)
	ver, found, err := rd.Get(ResVersion, versionlife.Str(req.Old, "flow_version_id"))
	switch {
	case err != nil:
		return err
	case !found: // never a plan of no steps: the effects would be left in place and the run called compensated
		return model.FieldError{Field: "/flow_version_id", Code: "not_found", Detail: "the version of the run is not there: no plan can be made"}
	}
	steps, err := StepsOf(ver["definition"])
	if err != nil {
		return err
	}
	calls := map[string]bool{} // the steps that send: the row of a delay is active while it counts and sent nothing
	for _, s := range steps {
		calls[s.ID] = s.Operation != ""
	}
	rows, err := allSteps(rd, versionlife.Str(req.Old, "id"))
	if err != nil {
		return err
	}
	done := map[string]bool{}
	for _, r := range rows {
		node, status := versionlife.Str(r, "node"), versionlife.Str(r, "status")
		switch {
		case strings.HasPrefix(node, UndoPrefix):
		case status == StepActive && calls[node]:
			return model.FieldError{Field: "/planned", Code: "step_unknown", Detail: "a step was sent and has no answer: it is resolved under its own key before the plan"}
		case status == StepFailed && unknownOutcome(r):
			return model.FieldError{Field: "/planned", Code: OutcomeUnknown, Detail: "a step may have an effect that no read can find: a person looks at the target and ends the run (terminate)"}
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

// allSteps are every row of the steps of a run, a page at a time: oldest first, the next page from the time of the last row (an id has no order).
// A full page that holds no row not seen yet is an error, never a list that is cut short and acted on.
func allSteps(rd model.Reader, run string) ([]map[string]any, error) {
	var out []map[string]any
	seen := map[string]bool{}
	conds := []model.Cond{model.CondEq("flow_run_id", run)}
	for {
		page, err := rd.List(ResStep, model.MaxLimit, conds...)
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
		conds = []model.Cond{model.CondEq("flow_run_id", run), model.CondCmp("created_at", model.Gte, page[len(page)-1]["created_at"])}
	}
}

// unknownOutcome says a step row was failed with the code of a send whose answer never came (past the window of its key).
func unknownOutcome(row map[string]any) bool {
	o, _ := row["outcome"].(map[string]any)
	no, _ := o["no"].(map[string]any)
	return no["code"] == OutcomeUnknown
}

// undoneStep says the step row may become compensated: its run compensates and has its plan, the step is in it, and the row of its undo is completed.
func undoneStep(ctx context.Context, step map[string]any) error {
	rd := model.ReaderFrom(ctx)
	runID, node := versionlife.Str(step, "flow_run_id"), versionlife.Str(step, "node")
	run, found, err := rd.Get(ResRun, runID)
	switch {
	case err != nil:
		return err
	case !found || versionlife.Str(run, "status") != RunCompensating:
		return model.FieldError{Field: "/status", Code: "not_running", Detail: "a step is undone by a run that compensates"}
	case run["planned"] != true || !slices.Contains(PlanOf(run), node):
		return model.FieldError{Field: "/status", Code: "not_undone", Detail: "a step is compensated when it is in the plan of its run"}
	}
	undone, err := rd.List(ResStep, 1, model.CondEq("flow_run_id", runID), model.CondEq("node", UndoPrefix+node), model.CondEq("status", StepCompleted))
	if err != nil {
		return err
	}
	if len(undone) == 0 {
		return model.FieldError{Field: "/status", Code: "not_undone", Detail: "the undo of the step has no completed row"}
	}
	return nil
}

// undoStep says the row of the undo of step may be made: its run compensates, has its plan, and the step is in it.
func undoStep(ctx context.Context, runID, step string) error {
	run, found, err := model.ReaderFrom(ctx).Get(ResRun, runID)
	switch {
	case err != nil:
		return err
	case !found:
		return model.FieldError{Field: "/flow_run_id", Code: "not_found", Detail: "no such run"}
	case versionlife.Str(run, "status") != RunCompensating || run["planned"] != true || !slices.Contains(PlanOf(run), step):
		return model.FieldError{Field: "/flow_run_id", Code: "not_running", Detail: "an undo is made for a step of the plan of a run that compensates"}
	}
	return nil
}
