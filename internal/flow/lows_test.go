// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package flow

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
)

// W5-F F2 (606 M2): the node of an undo is "undo:<id>", so a step named `undo` is refused with bad_name, as any other id the rows cannot hold.
func TestAStepIdUndoIsRefused(t *testing.T) {
	t.Parallel()
	c := newCatalogue([]model.Resource{{Name: "other", Plural: "others", Fields: []model.Field{{Name: "name", Type: model.String}}}}, nil)
	for id, want := range map[string]bool{"undo": true, "undone": false, "undo_1": false} {
		def := `{"steps":[{"stepId":"` + id + `","operationId":"create_other","requestBody":{"name":"a"}}]}`
		_, _, errs := validate([]byte(def), c, time.Now(), none)
		refused := len(errs) == 1 && errs[0].Code == faultBadName && strings.HasSuffix(errs[0].Field, "/stepId")
		if refused != want || !want && len(errs) > 0 {
			t.Errorf("stepId %q: faults %+v, want refused=%v", id, errs, want)
		}
	}
}

// W5-F F1 (606 M1): the plan a list would make is bounded before the items run: 16 compensating body steps of 40-character ids over 800 items of
// an each of 40 characters do not fit a JSON value, and the same body over a short list does; a body with no compensate adds nothing.
func TestEachPlanBytes(t *testing.T) {
	t.Parallel()
	id := strings.Repeat("x", 40)
	body := make([]Step, 16)
	for i := range body {
		body[i] = Step{ID: id, Undo: &Undo{Operation: "delete_other"}}
	}
	each := Step{ID: id, Each: &EachOf{Body: body}}
	if got := EachPlanBytes(each, 800); got <= model.MaxJSONBytes {
		t.Errorf("800 items: %d bytes, want more than %d", got, model.MaxJSONBytes)
	}
	if got := EachPlanBytes(each, 10); got > model.MaxJSONBytes {
		t.Errorf("10 items: %d bytes, want a plan that fits", got)
	}
	plain := Step{ID: id, Each: &EachOf{Body: []Step{{ID: id}}}}
	if got := EachPlanBytes(plain, 100000); got != 0 {
		t.Errorf("a body with no compensate: %d bytes, want 0", got)
	}
	if got := EachPlanBytes(Step{ID: id}, 5); got != 0 {
		t.Errorf("no each: %d", got)
	}
}

// rwf-2: the plan is ONE list for the run, so the bound is on its sum: two each steps whose plans each fit make a plan that does not, the top-level
// steps with a compensate add their nodes, and an each with no snapshot yet adds nothing.
func TestPlanBytesIsTheSumOfTheRun(t *testing.T) {
	t.Parallel()
	id := func(c string) string { return c + strings.Repeat("x", 39) }
	body := make([]Step, 16)
	for i := range body {
		body[i] = Step{ID: id("b") + string(rune('a'+i)), Undo: &Undo{Operation: "delete_other"}}
	}
	e1, e2 := Step{ID: id("e"), Each: &EachOf{Body: body}}, Step{ID: id("f"), Each: &EachOf{Body: body}}
	items := func(each string) int { return map[string]int{e1.ID: 400, e2.ID: 400}[each] }
	one := PlanBytes([]Step{e1}, items)
	if one > model.MaxJSONBytes {
		t.Fatalf("one each of 400 items: %d bytes, want a plan that fits %d", one, model.MaxJSONBytes)
	}
	if two := PlanBytes([]Step{e1, e2}, items); two != 2*one || two <= model.MaxJSONBytes {
		t.Errorf("two each steps of 400 items: %d bytes, want %d, more than %d", two, 2*one, model.MaxJSONBytes)
	}
	if got := PlanBytes([]Step{e1, e2}, func(each string) int { return map[string]int{e1.ID: 400}[each] }); got != one {
		t.Errorf("the second each has no snapshot yet: %d bytes, want %d", got, one)
	}
	top := Step{ID: "pay", Undo: &Undo{Operation: "delete_other"}}
	if got := PlanBytes([]Step{top, {ID: "plain"}}, items); got != len("pay")+3 {
		t.Errorf("a step with a compensate and one with none: %d bytes, want %d", got, len("pay")+3)
	}
}

// rwf-1: a flow with no trigger resource (started by hand) or with a schedule folds with the fold of the app, which every resource of it holds, as a
// flow with a trigger resource does; an app with none folds with core's default.
func TestAFlowWithNoTriggerResourceFoldsWithTheFoldOfTheApp(t *testing.T) {
	t.Parallel()
	own := func(string) string { return "OWN" }
	rs := []model.Resource{{Name: "other", Plural: "others", Fields: []model.Field{{Name: "name", Type: model.String}}, Fold: own}}
	o := NewOps(rs)
	for name, def := range map[string]any{
		"none":     map[string]any{"steps": []any{}},
		"schedule": map[string]any{"trigger": map[string]any{"schedule": map[string]any{"every": "24h"}}, "steps": []any{}},
	} {
		if got := o.FoldOf(def)("x"); got != "OWN" {
			t.Errorf("%s: a flow folds %q, want the app's fold", name, got)
		}
	}
	if got, want := NewOps(nil).FoldOf(map[string]any{})("ĐX"), model.DefaultFold("ĐX"); got != want {
		t.Errorf("an app with no fold: %q, want core's default %q", got, want)
	}
	plain := NewOps([]model.Resource{{Name: "other", Plural: "others", Fields: []model.Field{{Name: "name", Type: model.String}}}})
	if got, want := plain.FoldOf(map[string]any{})("ĐX"), model.DefaultFold("ĐX"); got != want {
		t.Errorf("an app that gives no fold: %q, want core's default %q", got, want)
	}
}

// Who may make a run is asked first: its refusal is the answer, before the record or the version is read (there is no reader here).
func TestAStartByHandAsksWhoMayMakeARunFirst(t *testing.T) {
	t.Parallel()
	refuse := func(context.Context, model.Request, map[string]any) error { return model.ErrForbidden }
	if err := startByHand(t.Context(), model.Request{}, map[string]any{}, refuse, Ops{}, nil); !errors.Is(err, model.ErrForbidden) {
		t.Errorf("a start the create row refuses: %v, want %v", err, model.ErrForbidden)
	}
}
