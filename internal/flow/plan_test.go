// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package flow

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
)

// pageReader answers a list with the next of its pages, and a get with its version (nil: not there).
type pageReader struct {
	version map[string]any
	pages   [][]map[string]any
	lists   int
}

func (p *pageReader) Get(string, string) (map[string]any, bool, error) {
	return p.version, p.version != nil, nil
}

func (p *pageReader) List(string, int, ...model.Cond) ([]map[string]any, error) {
	if p.lists >= len(p.pages) {
		return nil, errors.New("a page more than the test has")
	}
	p.lists++
	return p.pages[p.lists-1], nil
}

func rowsFrom(from, to int) (out []map[string]any) {
	for i := from; i < to; i++ {
		out = append(out, map[string]any{"id": strconv.Itoa(i), "created_at": time.Unix(int64(i), 0)})
	}
	return out
}

// TestPlanRefusedWithNoVersion: the plan is made from the definition of the run's version; a version that is not there is no definition, and the write is
// refused (not_found) instead of leaving `planned` true with no plan, which a run would end `compensated` on with its effects in place.
func TestPlanRefusedWithNoVersion(t *testing.T) {
	t.Parallel()
	ctx := model.WithHooked(context.Background(), &model.Hooked{Reader: &pageReader{}})
	req := model.Request{Old: map[string]any{"id": "r", "status": RunCompensating, "flow_version_id": "v"}}
	rec := map[string]any{"status": RunCompensating, "planned": true}
	var fault model.FieldError
	if err := planning(ctx, req, rec); !errors.As(err, &fault) || fault.Code != "unknown_reference" || rec["plan"] != nil {
		t.Errorf("the plan of a run with no version: %v, plan %v", err, rec["plan"])
	}
}

// TestNothingToUndo (18.42, here as its own package reads it): compensate is refused (nothing_to_undo) for a run with no row of a step that declares
// an undo, and taken once such a step completed.
func TestNothingToUndo(t *testing.T) {
	t.Parallel()
	def := map[string]any{"steps": []any{map[string]any{"stepId": "a", "operationId": "op", "compensate": map[string]any{"operationId": "u"}}}}
	for _, c := range []struct {
		rows []map[string]any
		code string
	}{{nil, "nothing_to_undo"}, {[]map[string]any{row("a", StepCompleted)}, ""}} {
		ctx := model.WithHooked(context.Background(), &model.Hooked{Reader: &pageReader{version: map[string]any{"definition": def}, pages: [][]map[string]any{c.rows}}})
		var fault model.FieldError
		if err := nothingToUndo(ctx, map[string]any{"id": "r", "flow_version_id": "v"}); c.code == "" && err != nil || c.code != "" && (!errors.As(err, &fault) || fault.Code != c.code) {
			t.Errorf("rows %v: %v, want %q", c.rows, err, c.code)
		}
	}
}

func row(node, status string, code ...string) map[string]any {
	r := map[string]any{"id": node + status, "node": node, "status": status} // allSteps tells rows apart by id
	if len(code) > 0 {
		r["outcome"] = map[string]any{"no": map[string]any{"code": code[0]}}
	}
	return r
}

// TestUndoTargets: a step is a target when it declares an undo, sends, and has a row that was sent or applied (Lean `mayUndo`); each other case is none.
func TestUndoTargets(t *testing.T) {
	t.Parallel()
	steps := []Step{
		{ID: "a", Operation: "op", Undo: &Undo{Operation: "u"}},
		{ID: "plain", Operation: "op"},
		{ID: "hold", Delay: time.Hour, Undo: &Undo{Operation: "u"}},
	}
	for _, c := range []struct {
		name string
		rows []map[string]any
		want bool
	}{
		{"active", []map[string]any{row("a", StepActive)}, true},
		{"completed", []map[string]any{row("a", StepCompleted)}, true},
		{"compensated", []map[string]any{row("a", StepCompensated)}, true},
		{"failed unknown", []map[string]any{row("a", StepFailed, IncidentOutcomeUnknown)}, true},
		{"failed known", []map[string]any{row("a", StepFailed, IncidentNotAllowed)}, false},
		{"skipped", []map[string]any{row("a", StepSkipped)}, false},
		{"no row", nil, false},
		{"row of the undo only", []map[string]any{row(UndoPrefix+"a", StepCompleted)}, false},
		{"step with no undo", []map[string]any{row("plain", StepCompleted)}, false},
		{"delay", []map[string]any{row("hold", StepActive), row("hold", StepCompleted)}, false},
	} {
		if got := len(undoTargets(steps, c.rows)) > 0; got != c.want {
			t.Errorf("%s: targets %v, want some: %v", c.name, undoTargets(steps, c.rows), c.want)
		}
	}
}

// TestPlanIsASubsetOfTheTargets (Lean `plan_has_target`): every step the plan undoes is a target, so a run with no target has an empty plan.
func TestPlanIsASubsetOfTheTargets(t *testing.T) {
	t.Parallel()
	call := func(id string, undo bool) any {
		s := map[string]any{"stepId": id, "operationId": "op"}
		if undo {
			s["compensate"] = map[string]any{"operationId": "u"}
		}
		return s
	}
	def := map[string]any{"steps": []any{call("a", true), call("b", true), call("c", true), call("d", false)}}
	rows := []map[string]any{row("a", StepCompleted), row("b", StepSkipped), row("c", StepFailed, IncidentNotAllowed), row("d", StepCompleted), row(UndoPrefix+"a", StepFailed, IncidentNotAllowed)}
	ctx := model.WithHooked(context.Background(), &model.Hooked{Reader: &pageReader{version: map[string]any{"definition": def}, pages: [][]map[string]any{rows}}})
	req := model.Request{Old: map[string]any{"id": "r", "status": RunCompensating, "flow_version_id": "v"}}
	rec := map[string]any{"status": RunCompensating, "planned": true}
	if err := planning(ctx, req, rec); err != nil {
		t.Fatal(err)
	}
	steps, _ := StepsOf(def)
	targets := undoTargets(steps, rows)
	for _, id := range PlanOf(rec) {
		if !slices.Contains(targets, id) {
			t.Errorf("the plan %v undoes %s, which is no target of %v", PlanOf(rec), id, targets)
		}
	}
	if len(PlanOf(rec)) != 1 {
		t.Errorf("plan %v, want [a]", PlanOf(rec))
	}
}

// TestAllStepsReadsEveryPage: a page that is full is followed by the next, which starts at the time of the last row (so repeats the rows made in that
// instant), and every row is there once. A full page with nothing new in it is an error, not a list that is cut short.
func TestAllStepsReadsEveryPage(t *testing.T) {
	t.Parallel()
	p := &pageReader{pages: [][]map[string]any{rowsFrom(0, 200), rowsFrom(199, 399), rowsFrom(398, 420)}}
	got, err := allSteps(p, "r")
	if err != nil || len(got) != 420 || p.lists != 3 {
		t.Fatalf("%d rows, %d lists: %v", len(got), p.lists, err)
	}
	if _, err := allSteps(&pageReader{pages: [][]map[string]any{rowsFrom(0, 200), rowsFrom(0, 200)}}, "r"); err == nil {
		t.Error("a full page of rows seen already was taken as the end")
	}
}
